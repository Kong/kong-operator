package dataplane

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	apiwatch "k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	operatorv1beta1 "github.com/kong/kong-operator/v2/api/gateway-operator/v1beta1"
	konnect2 "github.com/kong/kong-operator/v2/api/konnect"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/dataplane"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/controller/pkg/extensions"
	extensionskonnect "github.com/kong/kong-operator/v2/controller/pkg/extensions/konnect"
	secretcert "github.com/kong/kong-operator/v2/controller/secret_cert"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/pkg/consts"
	"github.com/kong/kong-operator/v2/pkg/ipfamily"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
	k8sresources "github.com/kong/kong-operator/v2/pkg/utils/kubernetes/resources"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/update"
	"github.com/kong/kong-operator/v2/test/helpers"
	"github.com/kong/kong-operator/v2/test/helpers/certificate"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

func TestKonnectExtensionManualSnapshotDeletion(t *testing.T) {
	t.Parallel()
	cfg, ns := envtest.Setup(t, t.Context(), scheme.Get())
	apiClient, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)
	cl := client.NewNamespacedClient(apiClient, ns.Name)
	auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, t.Context(), cl)
	cp := deploy.KonnectGatewayControlPlaneWithID(t, t.Context(), cl, auth)
	cert, key := certificate.MustGenerateCertPEMFormat(certificate.WithCommonName("manual-snapshot"))
	source := &corev1.Secret{
		Name: "manual-source", Namespace: ns.Name, Type: corev1.SecretTypeTLS,
		Labels: map[string]string{konnect.SecretKonnectDataPlaneCertificateLabel: "true"},
		Data:   map[string][]byte{corev1.TLSCertKey: cert, corev1.TLSPrivateKeyKey: key},
	}
	require.NoError(t, cl.Create(t.Context(), source))
	ext := &konnectv1alpha2.KonnectExtension{
		Name: "manual-snapshot", Namespace: ns.Name,
		Spec: konnectv1alpha2.KonnectExtensionSpec{
			ClientAuth: &konnectv1alpha2.KonnectExtensionClientAuth{
				CertificateSecret: konnectv1alpha2.CertificateSecret{
					Provisioning:         new(konnectv1alpha2.ManualSecretProvisioning),
					CertificateSecretRef: &konnectv1alpha2.SecretRef{Name: source.Name},
				},
			},
			Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
				ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
					Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
						Type:                 commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
						KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{Name: cp.Name},
					},
				},
			},
		},
	}
	require.NoError(t, cl.Create(t.Context(), ext))
	r := &konnect.KonnectExtensionReconciler{Client: cl, SyncPeriod: time.Hour}
	reconcile := func(program bool) {
		t.Helper()
		for range 16 {
			require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(ext), ext))
			_, err := r.Reconcile(t.Context(), ext)
			require.NoError(t, err)
			if program {
				var registrations configurationv1alpha1.KongDataPlaneClientCertificateList
				require.NoError(t, cl.List(t.Context(), &registrations))
				for _, registration := range registrations.Items {
					if registration.GetKonnectID() == "" {
						registration.Status.Konnect = &konnectv1alpha2.KonnectEntityStatusWithControlPlaneRef{
							ID: "certificate-id", ControlPlaneID: cp.Status.ID,
						}
						k8sutils.SetCondition(metav1.Condition{
							Type: konnectv1alpha1.KonnectEntityProgrammedConditionType, Status: metav1.ConditionTrue,
							Reason:             konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed,
							ObservedGeneration: registration.Generation,
							LastTransitionTime: metav1.Now(),
						}, &registration)
						require.NoError(t, cl.Status().Update(t.Context(), &registration))
					}
				}
			}
		}
	}
	reconcile(true)
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(ext), ext))
	require.True(t, k8sutils.HasConditionTrue(konnectv1alpha2.KonnectExtensionReadyConditionType, ext))
	var original corev1.Secret
	require.NoError(t, cl.Get(t.Context(), client.ObjectKey{
		Namespace: ns.Name, Name: ext.Status.DataPlaneClientAuth.CertificateSecretRef.Name,
	}, &original))
	oldPod := &corev1.Pod{
		Name: "old-pod", Namespace: ns.Name, Finalizers: []string{"test.konghq.com/hold"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "proxy", Image: consts.DefaultDataPlaneImage}},
			Volumes: []corev1.Volume{{Name: consts.KongClusterCertVolume,
				Secret: &corev1.SecretVolumeSource{SecretName: original.Name}}},
		},
	}
	require.NoError(t, cl.Create(t.Context(), oldPod))
	require.NoError(t, cl.Delete(t.Context(), &original))
	reconcile(false)
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(ext), ext))
	replacementName := ext.Status.DataPlaneClientAuth.CertificateSecretRef.Name
	require.NotEqual(t, original.Name, replacementName)
	var replacement corev1.Secret
	require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Namespace: ns.Name, Name: replacementName}, &replacement))
	assert.NotEqual(t, original.UID, replacement.UID)
	assert.Equal(t, new(true), replacement.Immutable)
	assert.Equal(t, source.Data, replacement.Data)
	var retained corev1.Secret
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(&original), &retained))
	assert.False(t, retained.DeletionTimestamp.IsZero())
	assert.Equal(t, original.Finalizers, retained.Finalizers)
	require.NoError(t, cl.Delete(t.Context(), oldPod, client.GracePeriodSeconds(0)))
	reconcile(false)
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(&original), &retained))
	assert.Equal(t, original.Finalizers, retained.Finalizers, "terminating Pods must retain their mount")
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(oldPod), oldPod))
	oldPod.Finalizers = nil
	require.NoError(t, cl.Update(t.Context(), oldPod))
	reconcile(false)
	assert.True(t, apierrors.IsNotFound(cl.Get(t.Context(), client.ObjectKeyFromObject(&original), &retained)))
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(ext), ext))
	assert.Equal(t, replacementName, ext.Status.DataPlaneClientAuth.CertificateSecretRef.Name)
	assert.True(t, k8sutils.HasConditionTrue(konnectv1alpha2.KonnectExtensionReadyConditionType, ext))
	var registrations configurationv1alpha1.KongDataPlaneClientCertificateList
	require.NoError(t, cl.List(t.Context(), &registrations))
	require.Len(t, registrations.Items, 1)
	assert.Equal(t, "certificate-id", registrations.Items[0].GetKonnectID())
	assert.True(t, registrations.Items[0].DeletionTimestamp.IsZero())
	require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(source), source))
	assert.Empty(t, source.Finalizers)
}

// TestKonnectExtensionRefusesAnEndpointWithAPath asserts that a KIC control plane whose endpoint
// carries a path is held on InvalidEndpoint, and that the DataPlane attached to it is never told
// the extension was applied.
func TestKonnectExtensionRefusesAnEndpointWithAPath(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	apiClient, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)
	cl := client.NewNamespacedClient(apiClient, ns.Name)

	const endpoint = "https://us.svc.konghq.tech/cp/2cf352e764"
	auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
	auth.Status.ServerURL = "https://us.api.konghq.tech"
	require.NoError(t, cl.Status().Update(ctx, auth))
	cp := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, auth, func(obj client.Object) {
		cp := obj.(*konnectv1alpha2.KonnectGatewayControlPlane)
		cp.Status.ClusterType = sdkkonnectcomp.ControlPlaneClusterTypeClusterTypeK8SIngressController
		cp.Status.Endpoints = &konnectv1alpha2.KonnectEndpoints{
			ControlPlaneEndpoint: endpoint,
			TelemetryEndpoint:    "https://2cf352e764.us.tp.konghq.tech:443",
		}
	})
	ext, reconcile := konnectExtensionWithManualCertificate(t, ctx, cl, "kic-endpoint-with-path", cp)

	dp := &operatorv1beta1.DataPlane{
		Name: "dataplane", Namespace: ns.Name,
		Spec: operatorv1beta1.DataPlaneSpec{
			DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
				Extensions: []commonv1alpha1.ExtensionRef{{
					Group: konnectv1alpha1.GroupVersion.Group,
					Kind:  konnectv1alpha2.KonnectExtensionKind,
					Name:  ext.Name,
				}},
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{{
									Name:  consts.DataPlaneProxyContainerName,
									Image: consts.DefaultDataPlaneImage,
								}},
							},
						},
					},
				},
			},
		},
	}
	require.NoError(t, cl.Create(ctx, dp))

	// assert, not require: a regression here must not hide the DataPlane consequence asserted below.
	assert.EventuallyWithT(t, func(t *assert.CollectT) {
		reconcile()
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ext), ext))
		cond, found := k8sutils.GetCondition(konnectv1alpha2.KonnectExtensionReadyConditionType, ext)
		require.True(t, found, "expected a Ready condition, got: %+v", ext.Status.Conditions)
		require.Equal(t, metav1.ConditionFalse, cond.Status)
		require.Equal(t, string(konnect2.InvalidEndpointReason), cond.Reason)
		require.Contains(t, cond.Message, endpoint)
	}, waitTime, tickTime)

	// The extension step the DataPlane controller runs at the top of its reconcile. The KIC template
	// renders no control plane endpoint, so only the verdict keeps this DataPlane from being told
	// the extension was applied.
	_, _, err = extensions.ApplyExtensions(ctx, cl, dp, true, &extensionskonnect.DataPlaneKonnectExtensionProcessor{})
	require.NoError(t, err)
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(dp), dp))
	applied, found := k8sutils.GetCondition(konnect2.KonnectExtensionAppliedType, dp)
	require.True(t, found, "expected a KonnectExtensionApplied condition, got: %+v", dp.Status.Conditions)
	assert.Equal(t, metav1.ConditionFalse, applied.Status)
	assert.Equal(t, string(konnect2.KonnectExtensionNotReadyReason), applied.Reason)
}

// TestKonnectExtensionRefusesAPublicEndpointWhenTheServerURLIsPrivate asserts that a data plane
// reaching Konnect through a private server URL is held on EndpointMismatch when its endpoint is
// the public one, with both values in the message. The endpoints carry no path, so nothing but the
// verdict can keep the DataPlane from being told the extension was applied.
func TestKonnectExtensionRefusesAPublicEndpointWhenTheServerURLIsPrivate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	apiClient, err := client.New(cfg, client.Options{Scheme: scheme.Get()})
	require.NoError(t, err)
	cl := client.NewNamespacedClient(apiClient, ns.Name)

	const (
		serverURL = "https://us.svc.konghq.tech/api"
		endpoint  = "https://2cf352e764.us.cp.konghq.tech"
	)
	auth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
	auth.Status.ServerURL = serverURL
	require.NoError(t, cl.Status().Update(ctx, auth))
	cp := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, auth, func(obj client.Object) {
		obj.(*konnectv1alpha2.KonnectGatewayControlPlane).Status.Endpoints = &konnectv1alpha2.KonnectEndpoints{
			ControlPlaneEndpoint: endpoint,
			TelemetryEndpoint:    "https://2cf352e764.us.tp.konghq.tech:443",
		}
	})
	ext, reconcile := konnectExtensionWithManualCertificate(t, ctx, cl, "private-server-url", cp)

	dp := &operatorv1beta1.DataPlane{
		Name: "dataplane", Namespace: ns.Name,
		Spec: operatorv1beta1.DataPlaneSpec{
			DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
				Extensions: []commonv1alpha1.ExtensionRef{{
					Group: konnectv1alpha1.GroupVersion.Group,
					Kind:  konnectv1alpha2.KonnectExtensionKind,
					Name:  ext.Name,
				}},
				Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
					DeploymentOptions: operatorv1beta1.DeploymentOptions{
						PodTemplateSpec: &corev1.PodTemplateSpec{
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{{
									Name:  consts.DataPlaneProxyContainerName,
									Image: consts.DefaultDataPlaneImage,
								}},
							},
						},
					},
				},
			},
		},
	}
	require.NoError(t, cl.Create(ctx, dp))

	// assert, not require: a regression here must not hide the DataPlane consequence asserted below.
	assert.EventuallyWithT(t, func(t *assert.CollectT) {
		reconcile()
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ext), ext))
		cond, found := k8sutils.GetCondition(konnectv1alpha2.KonnectExtensionReadyConditionType, ext)
		require.True(t, found, "expected a Ready condition, got: %+v", ext.Status.Conditions)
		require.Equal(t, metav1.ConditionFalse, cond.Status)
		require.Equal(t, konnectv1alpha2.KonnectExtensionReadyReasonEndpointMismatch, cond.Reason)
		require.Contains(t, cond.Message, endpoint)
		require.Contains(t, cond.Message, serverURL)
	}, waitTime, tickTime)

	// The extension step the DataPlane controller runs at the top of its reconcile. Nothing else
	// refuses these endpoints, so a DataPlane told the extension was applied would roll out against
	// the wrong Konnect.
	_, _, err = extensions.ApplyExtensions(ctx, cl, dp, true, &extensionskonnect.DataPlaneKonnectExtensionProcessor{})
	require.NoError(t, err)
	require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(dp), dp))
	applied, found := k8sutils.GetCondition(konnect2.KonnectExtensionAppliedType, dp)
	require.True(t, found, "expected a KonnectExtensionApplied condition, got: %+v", dp.Status.Conditions)
	assert.Equal(t, metav1.ConditionFalse, applied.Status)
	assert.Equal(t, string(konnect2.KonnectExtensionNotReadyReason), applied.Reason)
}

// konnectExtensionWithManualCertificate creates the labeled source Secret and the KonnectExtension
// provisioning its certificate manually. It returns the extension and a step that runs one
// reconciliation of it, with the client certificate it registers marked as programmed in Konnect.
func konnectExtensionWithManualCertificate(
	t *testing.T,
	ctx context.Context,
	cl client.Client,
	name string,
	cp *konnectv1alpha2.KonnectGatewayControlPlane,
) (*konnectv1alpha2.KonnectExtension, func()) {
	t.Helper()

	cert, key := certificate.MustGenerateCertPEMFormat(certificate.WithCommonName(name))
	source := &corev1.Secret{
		Name: name + "-source", Namespace: cp.Namespace, Type: corev1.SecretTypeTLS,
		Labels: map[string]string{konnect.SecretKonnectDataPlaneCertificateLabel: "true"},
		Data:   map[string][]byte{corev1.TLSCertKey: cert, corev1.TLSPrivateKeyKey: key},
	}
	require.NoError(t, cl.Create(ctx, source))

	ext := &konnectv1alpha2.KonnectExtension{
		Name: name, Namespace: cp.Namespace,
		Spec: konnectv1alpha2.KonnectExtensionSpec{
			ClientAuth: &konnectv1alpha2.KonnectExtensionClientAuth{
				CertificateSecret: konnectv1alpha2.CertificateSecret{
					Provisioning:         new(konnectv1alpha2.ManualSecretProvisioning),
					CertificateSecretRef: &konnectv1alpha2.SecretRef{Name: source.Name},
				},
			},
			Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
				ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
					Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
						Type:                 commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
						KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{Name: cp.Name},
					},
				},
			},
		},
	}
	require.NoError(t, cl.Create(ctx, ext))

	r := &konnect.KonnectExtensionReconciler{Client: cl, SyncPeriod: konnectInfiniteSyncTime}
	return ext, func() {
		require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(ext), ext))
		_, err := r.Reconcile(ctx, ext)
		require.NoError(t, err)

		var dpCertificates configurationv1alpha1.KongDataPlaneClientCertificateList
		require.NoError(t, cl.List(ctx, &dpCertificates))
		for _, dpCertificate := range dpCertificates.Items {
			if dpCertificate.GetKonnectID() != "" {
				continue
			}
			dpCertificate.Status.Konnect = &konnectv1alpha2.KonnectEntityStatusWithControlPlaneRef{
				ID: "certificate-id", ControlPlaneID: cp.Status.ID,
			}
			k8sutils.SetCondition(metav1.Condition{
				Type:               konnectv1alpha1.KonnectEntityProgrammedConditionType,
				Status:             metav1.ConditionTrue,
				Reason:             konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed,
				ObservedGeneration: dpCertificate.Generation,
				LastTransitionTime: metav1.Now(),
			}, &dpCertificate)
			require.NoError(t, cl.Status().Update(ctx, &dpCertificate))
		}
	}
}

func TestDataPlaneKonnectExtension(t *testing.T) {
	t.Parallel()

	for _, keyType := range []certificate.KeyType{certificate.RSA, certificate.ECDSA} {
		t.Run("for CA with key type "+string(keyType), func(t *testing.T) {
			cfg, ns := envtest.Setup(t, t.Context(), scheme.Get(), envtest.WithInstallGatewayCRDs(true))
			ctx := t.Context()

			mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())

			cl := client.NewNamespacedClient(mgr.GetClient(), ns.Name)
			factory := sdkmocks.NewMockSDKFactory(t)
			sdk := factory.SDK.DataPlaneCertificatesSDK

			clusterCASecretNN := types.NamespacedName{
				Name:      fmt.Sprintf("cluster-ca-%s", keyType),
				Namespace: ns.Name,
			}

			t.Logf("Creating cluster CA secret %s (key type: %s)", clusterCASecretNN, keyType)
			cert, key := certificate.MustGenerateCertPEMFormat(
				certificate.WithCommonName("kong-operator-cluster-ca"),
				certificate.WithCATrue(),
				certificate.WithKeyType(keyType),
			)
			caSecret := &corev1.Secret{
				Namespace: clusterCASecretNN.Namespace,
				Name:      clusterCASecretNN.Name,
				Labels: map[string]string{
					"konghq.com/secret": "internal",
				},
				Type: corev1.SecretTypeTLS,
				Data: map[string][]byte{
					"tls.crt": cert,
					"tls.key": key,
				},
			}
			// Uncached client: this Secret is seeded before StartReconcilers starts
			// the manager, and going through the manager's client that early
			// deadlocks under read-your-own-writes consistency.
			require.NoError(t, envtest.NewControllerClient(t, scheme.Get(), cfg).Create(ctx, caSecret))

			dpReconciler := &dataplane.Reconciler{
				DataPlaneIPFamily:        ipfamily.IPv4,
				Client:                   cl,
				ClusterCASecretName:      clusterCASecretNN.Name,
				ClusterCASecretNamespace: clusterCASecretNN.Namespace,
				DefaultImage:             consts.DefaultDataPlaneImage,
				CertTTL:                  consts.DefaultCertTTL,
				ValidateDataPlaneImage:   true,
				KonnectEnabled:           true,
				EnforceConfig:            true,
			}
			konnectExtensionReconciler := &konnect.KonnectExtensionReconciler{
				Client: cl,
				// To ensure we don't resync in test. Reconciler will be called automatically on changes.
				SyncPeriod:               konnectInfiniteSyncTime,
				ClusterCASecretName:      clusterCASecretNN.Name,
				ClusterCASecretNamespace: clusterCASecretNN.Namespace,
				CertTTL:                  consts.DefaultCertTTL,
			}
			secretCertReconciler := &secretcert.Reconciler{
				Client:               mgr.GetClient(),
				CertExpirationMargin: consts.DefaultCertExpirationMargin,
			}

			envtest.StartReconcilers(ctx, t, mgr, logs,
				dpReconciler,
				secretCertReconciler,
				konnectExtensionReconciler,
				konnect.NewKonnectEntityReconciler(factory, logging.DevelopmentMode, mgr.GetClient(),
					konnect.WithKonnectEntitySyncPeriod[configurationv1alpha1.KongDataPlaneClientCertificate](konnectInfiniteSyncTime),
					konnect.WithMetricRecorder[configurationv1alpha1.KongDataPlaneClientCertificate](&metricsmocks.MockRecorder{}),
				),
			)

			t.Run("base", func(t *testing.T) {
				const (
					konnectControlPlaneID = "aee0667a-90c6-45a6-a2d8-575e1e487b86"
					dpCertID              = "111111111111111111111111111111111-2"
				)

				sdk.EXPECT().CreateDataplaneCertificate(mock.Anything, konnectControlPlaneID, mock.Anything).
					Return(&sdkkonnectops.CreateDataplaneCertificateResponse{
						DataPlaneClientCertificateResponse: &sdkkonnectcomp.DataPlaneClientCertificateResponse{
							Item: &sdkkonnectcomp.DataPlaneClientCertificate{
								ID:   new(dpCertID),
								Cert: new(deploy.TestValidCACertPEM),
							},
						},
					}, nil)

				t.Logf("Creating KonnectAPIAuthConfiguration")
				konnectAPIAuthConfiguration := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)

				t.Logf("Creating and setting expecting status for corresponding KonnectControlPlane with Konnect ID: %s", konnectControlPlaneID)
				cp := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, konnectAPIAuthConfiguration, deploy.WithKonnectID(konnectControlPlaneID))

				t.Logf("Creating KonnectExtension")
				konnectExtension := konnectv1alpha2.KonnectExtension{
					GenerateName: "ke-",
					Namespace:    ns.Name,
					Spec: konnectv1alpha2.KonnectExtensionSpec{
						Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
							ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
								Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
									Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
									KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
										Name: cp.Name,
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &konnectExtension))

				t.Logf("Creating DataPlane with KonnectExtension reference")
				dp := operatorv1beta1.DataPlane{
					GenerateName: "dp-",
					Namespace:    ns.Name,
					Spec: operatorv1beta1.DataPlaneSpec{
						DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
							Extensions: []commonv1alpha1.ExtensionRef{
								{
									Group: konnectv1alpha1.GroupVersion.Group,
									Kind:  "KonnectExtension",
									Name:  konnectExtension.Name,
								},
							},
							Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
								DeploymentOptions: operatorv1beta1.DeploymentOptions{
									PodTemplateSpec: &corev1.PodTemplateSpec{
										Spec: corev1.PodSpec{
											Containers: []corev1.Container{
												{
													Name:  consts.DataPlaneProxyContainerName,
													Image: consts.DefaultDataPlaneImage,
												},
											},
										},
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &dp))

				t.Logf("Waiting for KonnectExtension to become ready")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&konnectExtension), &konnectExtension))
					require.True(t,
						k8sutils.HasConditionTrue("Ready", &konnectExtension),
						"expected KonnectExtension to have a ready condition, got: %+v", konnectExtension.Status.Conditions,
					)
				}, waitTime, tickTime)

				t.Logf("Waiting for Deployment to be created and verifying Deployment has KonnectExtension applied")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					var deployments appsv1.DeploymentList
					require.NoError(t, cl.List(ctx, &deployments,
						client.InNamespace(ns.Name),
						client.MatchingLabels{
							"app": dp.Name,
						},
					))

					require.Len(t, deployments.Items, 1)
					createdDeployment := &deployments.Items[0]

					dpContainer := k8sutils.GetPodContainerByName(&createdDeployment.Spec.Template.Spec, consts.DataPlaneProxyContainerName)
					require.NotNil(t, dpContainer)
					volumes := createdDeployment.Spec.Template.Spec.Volumes
					volumeMounts := dpContainer.VolumeMounts

					// Hybrid DataPlanes don't get the admin API cluster certificate.
					assertNoAdminAPIInDeployment(t, createdDeployment)

					hasKongClusterCertVolume := lo.ContainsBy(createdDeployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
						return v.Name == consts.KongClusterCertVolume
					})
					require.True(t, hasKongClusterCertVolume, "expected deployment spec to have Kong cluster certificate volume, got: %+v", volumes)

					hasKongClusterCertVolumeMount := lo.ContainsBy(dpContainer.VolumeMounts, func(vm corev1.VolumeMount) bool {
						return vm.Name == consts.KongClusterCertVolume &&
							vm.MountPath == consts.KongClusterCertVolumeMountPath
					})
					require.True(t, hasKongClusterCertVolumeMount, "expected deployment spec to have Kong cluster certificate volume mount, got: %+v", volumeMounts)

					expectedEnvVars := []corev1.EnvVar{
						{
							Name:  "KONG_CLUSTER_CERT",
							Value: consts.KongClusterCertVolumeMountPath + "/tls.crt",
						},
						{
							Name:  "KONG_CLUSTER_CERT_KEY",
							Value: consts.KongClusterCertVolumeMountPath + "/tls.key",
						},
						{
							Name:  "KONG_CLUSTER_CONTROL_PLANE",
							Value: "cp.endpoint:443",
						},
						{
							Name:  "KONG_CLUSTER_MTLS",
							Value: "pki",
						},
						{
							Name:  "KONG_CLUSTER_SERVER_NAME",
							Value: "cp.endpoint",
						},
						{
							Name:  "KONG_CLUSTER_TELEMETRY_ENDPOINT",
							Value: "tp.endpoint:443",
						},
						{
							Name:  "KONG_CLUSTER_TELEMETRY_SERVER_NAME",
							Value: "tp.endpoint",
						},
						{
							Name:  "KONG_KONNECT_MODE",
							Value: "on",
						},
						{
							Name:  "KONG_LUA_SSL_TRUSTED_CERTIFICATE",
							Value: "system",
						},
						{
							Name:  "KONG_ROLE",
							Value: "data_plane",
						},
						{
							Name:  "KONG_VITALS",
							Value: "off",
						},
					}
					for _, expectedEnvVar := range expectedEnvVars {
						assert.Contains(t, dpContainer.Env, expectedEnvVar)
					}
				}, waitTime, tickTime)

				t.Logf("Verifying no admin API Service nor admin certificate Secret is created for the hybrid DataPlane")
				require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&dp), &dp))
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					assertNoAdminAPIResources(t, ctx, cl, &dp)
				}, waitTime, tickTime)

				t.Logf("Waiting for DataPlane to have KonnectExtensionApplied condition")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&dp), &dp))
					require.True(t, lo.ContainsBy(dp.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == string(konnect2.KonnectExtensionAppliedType) && c.Status == metav1.ConditionTrue
					}), "expected DataPlane to have KonnectExtensionApplied condition, got: %+v", dp.Status.Conditions)
				}, waitTime, tickTime)

				t.Logf("Updating the DataPlane pod template and verifying the Deployment is never updated without the KonnectExtension applied")
				wcl, err := client.NewWithWatch(cfg, client.Options{Scheme: scheme.Get()})
				require.NoError(t, err)
				deploymentWatch, err := wcl.Watch(ctx, &appsv1.DeploymentList{},
					client.InNamespace(ns.Name),
					client.MatchingLabels{"app": dp.Name},
				)
				require.NoError(t, err)
				t.Cleanup(deploymentWatch.Stop)
				const (
					annotationKey   = "konghq.com/test-rollout"
					annotationValue = "1"
				)
				require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&dp), &dp))
				oldDP := dp.DeepCopy()
				if dp.Spec.Deployment.PodTemplateSpec.Annotations == nil {
					dp.Spec.Deployment.PodTemplateSpec.Annotations = map[string]string{}
				}
				dp.Spec.Deployment.PodTemplateSpec.Annotations[annotationKey] = annotationValue
				require.NoError(t, cl.Patch(ctx, &dp, client.MergeFrom(oldDP)))

				// The first Deployment revision with the new annotation must already
				// have the KonnectExtension configuration applied.
				updatedDeployment := helpers.WatchFor(t, ctx, deploymentWatch, apiwatch.Modified, waitTime,
					func(d *appsv1.Deployment) bool {
						return d.Spec.Template.Annotations[annotationKey] == annotationValue
					},
					"Deployment did not get the updated pod template annotation",
				)
				assert.True(t,
					lo.ContainsBy(updatedDeployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
						return v.Name == consts.KongClusterCertVolume
					}),
					"expected the updated Deployment to have the Kong cluster certificate volume, got: %+v", updatedDeployment.Spec.Template.Spec.Volumes,
				)
				updatedContainer := k8sutils.GetPodContainerByName(&updatedDeployment.Spec.Template.Spec, consts.DataPlaneProxyContainerName)
				require.NotNil(t, updatedContainer)
				assert.Contains(t, updatedContainer.Env, corev1.EnvVar{Name: "KONG_ROLE", Value: "data_plane"})
			})

			t.Run("DataPlane with custom volumes", func(t *testing.T) {
				const (
					konnectControlPlaneID = "aee0667a-90c6-45a6-a2d8-575e1e487b88"
					dpCertID              = "111111111111111111111111111111111-1"
				)

				sdk.EXPECT().CreateDataplaneCertificate(mock.Anything, konnectControlPlaneID, mock.Anything).
					Return(&sdkkonnectops.CreateDataplaneCertificateResponse{
						DataPlaneClientCertificateResponse: &sdkkonnectcomp.DataPlaneClientCertificateResponse{
							Item: &sdkkonnectcomp.DataPlaneClientCertificate{
								ID:   new(dpCertID),
								Cert: new(deploy.TestValidCACertPEM),
							},
						},
					}, nil)

				t.Log("Check if user provided volumes and volume mounts are preserved when KonnectExtension is applied to DataPlane")

				t.Logf("Creating KonnectAPIAuthConfiguration")
				konnectAPIAuthConfiguration := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)

				t.Logf("Creating and setting expecting status for corresponding KonnectControlPlane with Konnect ID: %s", konnectControlPlaneID)
				cp := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, konnectAPIAuthConfiguration, deploy.WithKonnectID(konnectControlPlaneID))

				t.Logf("Creating KonnectExtension")
				konnectExtension := konnectv1alpha2.KonnectExtension{
					GenerateName: "ke-",
					Namespace:    ns.Name,
					Spec: konnectv1alpha2.KonnectExtensionSpec{
						Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
							ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
								Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
									Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
									KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
										Name: cp.Name,
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &konnectExtension))

				t.Logf("Creating DataPlane with KonnectExtension reference")
				dp := operatorv1beta1.DataPlane{
					GenerateName: "dp-",
					Namespace:    ns.Name,
					Spec: operatorv1beta1.DataPlaneSpec{
						DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
							Extensions: []commonv1alpha1.ExtensionRef{
								{
									Group: konnectv1alpha1.GroupVersion.Group,
									Kind:  "KonnectExtension",
									Name:  konnectExtension.Name,
								},
							},
							Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
								DeploymentOptions: operatorv1beta1.DeploymentOptions{
									PodTemplateSpec: &corev1.PodTemplateSpec{
										Spec: corev1.PodSpec{
											Volumes: []corev1.Volume{
												{
													Name: "custom-volume",
													EmptyDir: &corev1.EmptyDirVolumeSource{
														SizeLimit: resource.NewQuantity(100, resource.Format("Gi")),
													},
												},
											},
											Containers: []corev1.Container{
												{
													Name:  consts.DataPlaneProxyContainerName,
													Image: consts.DefaultDataPlaneImage,
													VolumeMounts: []corev1.VolumeMount{
														{
															Name:      "custom-volume",
															MountPath: "/var/custom-volume",
														},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &dp))

				t.Logf("Waiting for KonnectExtension to become ready")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&konnectExtension), &konnectExtension))
					require.True(t,
						k8sutils.HasConditionTrue("Ready", &konnectExtension),
						"expected KonnectExtension to have a ready condition, got: %+v", konnectExtension.Status.Conditions,
					)
				}, waitTime, tickTime)

				t.Logf("Waiting for Deployment to be created and verifying Deployment has KonnectExtension applied")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					var deployments appsv1.DeploymentList
					require.NoError(t, cl.List(ctx, &deployments,
						client.InNamespace(ns.Name),
						client.MatchingLabels{
							"app": dp.Name,
						},
					))

					require.Len(t, deployments.Items, 1)
					createdDeployment := &deployments.Items[0]

					dpContainer := k8sutils.GetPodContainerByName(&createdDeployment.Spec.Template.Spec, consts.DataPlaneProxyContainerName)
					require.NotNil(t, dpContainer)
					volumes := createdDeployment.Spec.Template.Spec.Volumes
					volumeMounts := dpContainer.VolumeMounts

					assertNoAdminAPIInDeployment(t, createdDeployment)

					hasCustomVolume := lo.ContainsBy(createdDeployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
						return v.Name == "custom-volume"
					})
					require.Truef(t, hasCustomVolume, "expected deployment spec to have custom-volume volume, got: %+v", volumes)

					hasCustomVolumeMount := lo.ContainsBy(dpContainer.VolumeMounts, func(vm corev1.VolumeMount) bool {
						return vm.Name == "custom-volume" &&
							vm.MountPath == "/var/custom-volume"
					})
					require.True(t, hasCustomVolumeMount, "expected deployment spec to have custom volume mount, got: %+v", volumeMounts)

					hasKongClusterCertVolume := lo.ContainsBy(createdDeployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
						return v.Name == consts.KongClusterCertVolume
					})
					require.True(t, hasKongClusterCertVolume, "expected deployment spec to have Kong cluster certificate volume, got: %+v", volumes)

					hasKongClusterCertVolumeMount := lo.ContainsBy(dpContainer.VolumeMounts, func(vm corev1.VolumeMount) bool {
						return vm.Name == consts.KongClusterCertVolume &&
							vm.MountPath == consts.KongClusterCertVolumeMountPath
					})
					require.True(t, hasKongClusterCertVolumeMount, "expected deployment spec to have Kong cluster certificate volume mount, got: %+v", volumeMounts)
				}, waitTime, tickTime)

				t.Logf("Waiting for DataPlane to have KonnectExtensionApplied condition")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&dp), &dp))
					require.True(t, lo.ContainsBy(dp.Status.Conditions, func(c metav1.Condition) bool {
						return c.Type == string(konnect2.KonnectExtensionAppliedType) && c.Status == metav1.ConditionTrue
					}), "expected DataPlane to have KonnectExtensionApplied condition, got: %+v", dp.Status.Conditions)
				}, waitTime, tickTime)
			})

			t.Run("switching from K8sIngressController to hybrid removes admin API resources", func(t *testing.T) {
				const (
					konnectControlPlaneID = "aee0667a-90c6-45a6-a2d8-575e1e487b89"
					dpCertID              = "111111111111111111111111111111111-3"
				)

				sdk.EXPECT().CreateDataplaneCertificate(mock.Anything, konnectControlPlaneID, mock.Anything).
					Return(&sdkkonnectops.CreateDataplaneCertificateResponse{
						DataPlaneClientCertificateResponse: &sdkkonnectcomp.DataPlaneClientCertificateResponse{
							Item: &sdkkonnectcomp.DataPlaneClientCertificate{
								ID:   new(dpCertID),
								Cert: new(deploy.TestValidCACertPEM),
							},
						},
					}, nil)

				t.Logf("Creating KonnectAPIAuthConfiguration")
				konnectAPIAuthConfiguration := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)

				t.Logf("Creating KonnectControlPlane with K8sIngressController cluster type")
				cp := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, konnectAPIAuthConfiguration,
					deploy.WithKonnectID(konnectControlPlaneID),
					func(obj client.Object) {
						obj.(*konnectv1alpha2.KonnectGatewayControlPlane).Status.ClusterType = sdkkonnectcomp.ControlPlaneClusterTypeClusterTypeK8SIngressController
					},
				)

				t.Logf("Creating KonnectExtension")
				konnectExtension := konnectv1alpha2.KonnectExtension{
					GenerateName: "ke-",
					Namespace:    ns.Name,
					Spec: konnectv1alpha2.KonnectExtensionSpec{
						Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
							ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
								Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
									Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
									KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
										Name: cp.Name,
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &konnectExtension))

				t.Logf("Creating DataPlane with KonnectExtension reference")
				dp := operatorv1beta1.DataPlane{
					GenerateName: "dp-",
					Namespace:    ns.Name,
					Spec: operatorv1beta1.DataPlaneSpec{
						DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
							Extensions: []commonv1alpha1.ExtensionRef{
								{
									Group: konnectv1alpha1.GroupVersion.Group,
									Kind:  "KonnectExtension",
									Name:  konnectExtension.Name,
								},
							},
							Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
								DeploymentOptions: operatorv1beta1.DeploymentOptions{
									PodTemplateSpec: &corev1.PodTemplateSpec{
										Spec: corev1.PodSpec{
											Containers: []corev1.Container{
												{
													Name:  consts.DataPlaneProxyContainerName,
													Image: consts.DefaultDataPlaneImage,
												},
											},
										},
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &dp))

				t.Logf("Waiting for the K8sIngressController DataPlane to get admin API resources")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&konnectExtension), &konnectExtension))
					require.NotNil(t, konnectExtension.Status.Konnect)
					require.Equal(t, konnectv1alpha2.ClusterTypeK8sIngressController, konnectExtension.Status.Konnect.ClusterType)

					adminSvcs, adminSecrets := listAdminAPIResources(t, ctx, cl, &dp)
					require.Len(t, adminSvcs, 1)
					require.Contains(t, adminSvcs[0].Finalizers, consts.DataPlaneOwnedWaitForOwnerFinalizer)
					require.NotEmpty(t, adminSecrets)

					deployment := getDataPlaneDeployment(t, ctx, cl, &dp)
					require.True(t, lo.ContainsBy(deployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
						return v.Name == consts.ClusterCertificateVolume
					}))
					dpContainer := k8sutils.GetPodContainerByName(&deployment.Spec.Template.Spec, consts.DataPlaneProxyContainerName)
					require.NotNil(t, dpContainer)
					require.True(t, lo.ContainsBy(dpContainer.Ports, func(p corev1.ContainerPort) bool {
						return p.Name == k8sresources.DataPlaneAdminAPIContainerPortName
					}))
				}, waitTime, tickTime)

				t.Logf("Switching KonnectControlPlane cluster type to ControlPlane (hybrid)")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(cp), cp))
					cp.Status.ClusterType = sdkkonnectcomp.ControlPlaneClusterTypeClusterTypeControlPlane
					require.NoError(t, cl.Status().Update(ctx, cp))
				}, waitTime, tickTime)

				t.Logf("Waiting for the Deployment to drop the admin API")
				var deploymentName string
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					deployment := getDataPlaneDeployment(t, ctx, cl, &dp)
					assertNoAdminAPIInDeployment(t, deployment)
					deploymentName = deployment.Name
				}, waitTime, tickTime)

				// No Deployment controller in envtest: mark the rollout as complete
				// so the leftover admin certificate can be removed.
				update.DeploymentRolloutStatus(t, ctx, cl, dp.Namespace, deploymentName)

				t.Logf("Waiting for admin API resources to be removed")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					assertNoAdminAPIResources(t, ctx, cl, &dp)
				}, waitTime, tickTime)
			})

			t.Run("hybrid with user KONG_ADMIN_LISTEN keeps admin API resources", func(t *testing.T) {
				const (
					konnectControlPlaneID = "aee0667a-90c6-45a6-a2d8-575e1e487b8a"
					dpCertID              = "111111111111111111111111111111111-4"
				)

				sdk.EXPECT().CreateDataplaneCertificate(mock.Anything, konnectControlPlaneID, mock.Anything).
					Return(&sdkkonnectops.CreateDataplaneCertificateResponse{
						DataPlaneClientCertificateResponse: &sdkkonnectcomp.DataPlaneClientCertificateResponse{
							Item: &sdkkonnectcomp.DataPlaneClientCertificate{
								ID:   new(dpCertID),
								Cert: new(deploy.TestValidCACertPEM),
							},
						},
					}, nil)

				const userAdminListen = "0.0.0.0:8444 ssl"

				t.Logf("Creating KonnectAPIAuthConfiguration")
				konnectAPIAuthConfiguration := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)

				t.Logf("Creating KonnectControlPlane with hybrid cluster type")
				cp := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, konnectAPIAuthConfiguration, deploy.WithKonnectID(konnectControlPlaneID))

				t.Logf("Creating KonnectExtension")
				konnectExtension := konnectv1alpha2.KonnectExtension{
					GenerateName: "ke-",
					Namespace:    ns.Name,
					Spec: konnectv1alpha2.KonnectExtensionSpec{
						Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
							ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
								Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
									Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
									KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
										Name: cp.Name,
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &konnectExtension))

				t.Logf("Creating DataPlane with KonnectExtension reference")
				dp := operatorv1beta1.DataPlane{
					GenerateName: "dp-",
					Namespace:    ns.Name,
					Spec: operatorv1beta1.DataPlaneSpec{
						DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
							Extensions: []commonv1alpha1.ExtensionRef{
								{
									Group: konnectv1alpha1.GroupVersion.Group,
									Kind:  "KonnectExtension",
									Name:  konnectExtension.Name,
								},
							},
							Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
								DeploymentOptions: operatorv1beta1.DeploymentOptions{
									PodTemplateSpec: &corev1.PodTemplateSpec{
										Spec: corev1.PodSpec{
											Containers: []corev1.Container{
												{
													Name:  consts.DataPlaneProxyContainerName,
													Image: consts.DefaultDataPlaneImage,
													Env: []corev1.EnvVar{
														{Name: "KONG_ADMIN_LISTEN", Value: userAdminListen},
													},
												},
											},
										},
									},
								},
							},
						},
					},
				}
				require.NoError(t, cl.Create(ctx, &dp))

				t.Logf("Waiting for the hybrid KonnectExtension and admin API resources")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					require.NoError(t, cl.Get(ctx, client.ObjectKeyFromObject(&konnectExtension), &konnectExtension))
					require.NotNil(t, konnectExtension.Status.Konnect)
					require.Equal(t, konnectv1alpha2.ClusterTypeControlPlane, konnectExtension.Status.Konnect.ClusterType)

					adminSvcs, adminSecrets := listAdminAPIResources(t, ctx, cl, &dp)
					require.Len(t, adminSvcs, 1)
					require.NotEmpty(t, adminSecrets)

					deployment := getDataPlaneDeployment(t, ctx, cl, &dp)
					dpContainer := k8sutils.GetPodContainerByName(&deployment.Spec.Template.Spec, consts.DataPlaneProxyContainerName)
					require.NotNil(t, dpContainer)
					require.Equal(t, userAdminListen, k8sutils.EnvValueByName(dpContainer.Env, "KONG_ADMIN_LISTEN"))
					require.True(t, lo.ContainsBy(deployment.Spec.Template.Spec.Volumes, func(v corev1.Volume) bool {
						return v.Name == consts.ClusterCertificateVolume
					}))
				}, waitTime, tickTime)
			})

			// Regression test for https://github.com/Kong/kong-operator/issues/3940.
			// Two KonnectExtensions sharing a single client-certificate Secret must each
			// produce their own KongDataPlaneClientCertificate CR (named after the
			// KonnectExtension, not after the Secret). Before the fix, both extensions
			// tried to create a CR named after the Secret, the loser kept hitting
			// AlreadyExists and repeatedly called Konnect's dp-client-certificates List API.
			t.Run("two extensions sharing the same Secret each get their own CR (issue #3940)", func(t *testing.T) {
				const (
					konnectControlPlaneIDA = "aee0667a-90c6-45a6-a2d8-575e1e48aaaa"
					konnectControlPlaneIDB = "aee0667a-90c6-45a6-a2d8-575e1e48bbbb"
					dpCertIDA              = "33333333-3333-3333-3333-33333333333a"
					dpCertIDB              = "33333333-3333-3333-3333-33333333333b"
				)

				sdk.EXPECT().ListDpClientCertificates(mock.Anything, konnectControlPlaneIDA).
					Return(&sdkkonnectops.ListDpClientCertificatesResponse{StatusCode: http.StatusOK}, nil).Maybe()
				sdk.EXPECT().ListDpClientCertificates(mock.Anything, konnectControlPlaneIDB).
					Return(&sdkkonnectops.ListDpClientCertificatesResponse{StatusCode: http.StatusOK}, nil).Maybe()
				sdk.EXPECT().CreateDataplaneCertificate(mock.Anything, konnectControlPlaneIDA, mock.Anything).
					Return(&sdkkonnectops.CreateDataplaneCertificateResponse{
						DataPlaneClientCertificateResponse: &sdkkonnectcomp.DataPlaneClientCertificateResponse{
							Item: &sdkkonnectcomp.DataPlaneClientCertificate{
								ID:   new(dpCertIDA),
								Cert: new(deploy.TestValidCACertPEM),
							},
						},
					}, nil).Maybe()
				sdk.EXPECT().CreateDataplaneCertificate(mock.Anything, konnectControlPlaneIDB, mock.Anything).
					Return(&sdkkonnectops.CreateDataplaneCertificateResponse{
						DataPlaneClientCertificateResponse: &sdkkonnectcomp.DataPlaneClientCertificateResponse{
							Item: &sdkkonnectcomp.DataPlaneClientCertificate{
								ID:   new(dpCertIDB),
								Cert: new(deploy.TestValidCACertPEM),
							},
						},
					}, nil).Maybe()

				t.Logf("Creating KonnectAPIAuthConfiguration")
				konnectAPIAuthConfiguration := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)

				t.Logf("Creating two KonnectGatewayControlPlanes with distinct Konnect IDs")
				cpA := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, konnectAPIAuthConfiguration, deploy.WithKonnectID(konnectControlPlaneIDA))
				cpB := deploy.KonnectGatewayControlPlaneWithID(t, ctx, cl, konnectAPIAuthConfiguration, deploy.WithKonnectID(konnectControlPlaneIDB))

				t.Logf("Creating shared client-certificate Secret (used by both KonnectExtensions)")
				certPEM, keyPEM := certificate.MustGenerateCertPEMFormat(
					certificate.WithCommonName("kong-client"),
					certificate.WithKeyType(keyType),
				)
				sharedSecret := &corev1.Secret{
					GenerateName: "shared-dp-cert-",
					Namespace:    ns.Name,
					Labels: map[string]string{
						konnect.SecretKonnectDataPlaneCertificateLabel: "true",
					},
					Type: corev1.SecretTypeTLS,
					Data: map[string][]byte{
						"tls.crt": certPEM,
						"tls.key": keyPEM,
					},
				}
				require.NoError(t, cl.Create(ctx, sharedSecret))

				mkExtension := func(name, cpName string) *konnectv1alpha2.KonnectExtension {
					provisioning := konnectv1alpha2.ManualSecretProvisioning
					return &konnectv1alpha2.KonnectExtension{
						Name:      name,
						Namespace: ns.Name,
						Spec: konnectv1alpha2.KonnectExtensionSpec{
							ClientAuth: &konnectv1alpha2.KonnectExtensionClientAuth{
								CertificateSecret: konnectv1alpha2.CertificateSecret{
									Provisioning: &provisioning,
									CertificateSecretRef: &konnectv1alpha2.SecretRef{
										Name: sharedSecret.Name,
									},
								},
							},
							Konnect: konnectv1alpha2.KonnectExtensionKonnectSpec{
								ControlPlane: konnectv1alpha2.KonnectExtensionControlPlane{
									Ref: commonv1alpha1.KonnectExtensionControlPlaneRef{
										Type: commonv1alpha1.ControlPlaneRefKonnectNamespacedRef,
										KonnectNamespacedRef: &commonv1alpha1.KonnectNamespacedRef{
											Name: cpName,
										},
									},
								},
							},
						},
					}
				}

				t.Logf("Creating two KonnectExtensions sharing the same Secret, each targeting a different Konnect CP")
				extA := mkExtension("ke-shared-a", cpA.Name)
				extB := mkExtension("ke-shared-b", cpB.Name)
				require.NoError(t, cl.Create(ctx, extA))
				require.NoError(t, cl.Create(ctx, extB))

				mkDP := func(name, extName string) *operatorv1beta1.DataPlane {
					return &operatorv1beta1.DataPlane{
						Name: name, Namespace: ns.Name,
						Spec: operatorv1beta1.DataPlaneSpec{
							DataPlaneOptions: operatorv1beta1.DataPlaneOptions{
								Extensions: []commonv1alpha1.ExtensionRef{{
									Group: konnectv1alpha1.GroupVersion.Group,
									Kind:  "KonnectExtension",
									Name:  extName,
								}},
								Deployment: operatorv1beta1.DataPlaneDeploymentOptions{
									DeploymentOptions: operatorv1beta1.DeploymentOptions{
										PodTemplateSpec: &corev1.PodTemplateSpec{
											Spec: corev1.PodSpec{
												Containers: []corev1.Container{{
													Name:  consts.DataPlaneProxyContainerName,
													Image: consts.DefaultDataPlaneImage,
												}},
											},
										},
									},
								},
							},
						},
					}
				}

				t.Logf("Creating one DataPlane per KonnectExtension")
				require.NoError(t, cl.Create(ctx, mkDP("dp-shared-a", extA.Name)))
				require.NoError(t, cl.Create(ctx, mkDP("dp-shared-b", extB.Name)))

				t.Logf("Waiting for both KonnectExtensions to become Ready")
				for _, name := range []string{extA.Name, extB.Name} {
					nameCopy := name
					require.EventuallyWithT(t, func(t *assert.CollectT) {
						var ke konnectv1alpha2.KonnectExtension
						require.NoError(t, cl.Get(ctx, types.NamespacedName{Name: nameCopy, Namespace: ns.Name}, &ke))
						require.True(t, k8sutils.HasConditionTrue("Ready", &ke),
							"expected %s to have Ready=True, got: %+v", nameCopy, ke.Status.Conditions)
					}, waitTime, tickTime)
				}

				t.Logf("Verifying each KonnectExtension owns its own KongDataPlaneClientCertificate named after the extension")
				require.EventuallyWithT(t, func(t *assert.CollectT) {
					for _, e := range []*konnectv1alpha2.KonnectExtension{extA, extB} {
						var dpCert configurationv1alpha1.KongDataPlaneClientCertificate
						require.NoError(t, cl.Get(ctx, types.NamespacedName{Name: e.Name, Namespace: ns.Name}, &dpCert),
							"expected a KongDataPlaneClientCertificate named %q to exist", e.Name)
						owners := lo.Map(dpCert.OwnerReferences, func(or metav1.OwnerReference, _ int) string {
							return or.Name
						})
						require.Equal(t, []string{e.Name}, owners,
							"expected %q to be the sole owner of its CR, got %v", e.Name, owners)
					}
				}, waitTime, tickTime)
			})
		})
	}

}

// getDataPlaneDeployment returns the single Deployment of the DataPlane.
func getDataPlaneDeployment(t require.TestingT, ctx context.Context, cl client.Client, dp *operatorv1beta1.DataPlane) *appsv1.Deployment {
	var deployments appsv1.DeploymentList
	require.NoError(t, cl.List(ctx, &deployments,
		client.InNamespace(dp.Namespace),
		client.MatchingLabels{"app": dp.Name},
	))
	require.Len(t, deployments.Items, 1)
	return &deployments.Items[0]
}

// listAdminAPIResources returns the admin API Services and admin certificate Secrets owned by the DataPlane.
func listAdminAPIResources(t require.TestingT, ctx context.Context, cl client.Client, dp *operatorv1beta1.DataPlane) ([]corev1.Service, []corev1.Secret) {
	services, err := k8sutils.ListServicesForOwner(ctx, cl, dp.Namespace, dp.UID,
		client.MatchingLabels{consts.DataPlaneServiceTypeLabel: string(consts.DataPlaneAdminServiceLabelValue)},
	)
	require.NoError(t, err)
	secrets, err := k8sutils.ListSecretsForOwner(ctx, cl, dp.UID,
		client.InNamespace(dp.Namespace),
		client.HasLabels{consts.ServiceSecretLabel},
	)
	require.NoError(t, err)
	return services, secrets
}

// assertNoAdminAPIResources asserts the DataPlane owns no admin API Service nor admin certificate Secret.
func assertNoAdminAPIResources(t require.TestingT, ctx context.Context, cl client.Client, dp *operatorv1beta1.DataPlane) {
	services, secrets := listAdminAPIResources(t, ctx, cl, dp)
	require.Empty(t, services, "expected no admin API Service owned by DataPlane")
	require.Empty(t, secrets, "expected no admin certificate Secret owned by DataPlane")
}

// assertNoAdminAPIInDeployment asserts the DataPlane Deployment doesn't expose nor configure the admin API.
func assertNoAdminAPIInDeployment(t require.TestingT, deployment *appsv1.Deployment) {
	podSpec := &deployment.Spec.Template.Spec
	require.False(t, lo.ContainsBy(podSpec.Volumes, func(v corev1.Volume) bool {
		return v.Name == consts.ClusterCertificateVolume
	}), "expected no cluster certificate volume, got: %+v", podSpec.Volumes)

	dpContainer := k8sutils.GetPodContainerByName(podSpec, consts.DataPlaneProxyContainerName)
	require.NotNil(t, dpContainer)
	require.False(t, lo.ContainsBy(dpContainer.VolumeMounts, func(vm corev1.VolumeMount) bool {
		return vm.Name == consts.ClusterCertificateVolume || vm.MountPath == consts.ClusterCertificateVolumeMountPath
	}), "expected no cluster certificate volume mount, got: %+v", dpContainer.VolumeMounts)
	require.False(t, lo.ContainsBy(dpContainer.Ports, func(p corev1.ContainerPort) bool {
		return p.Name == k8sresources.DataPlaneAdminAPIContainerPortName || p.ContainerPort == consts.DataPlaneAdminAPIPort
	}), "expected no admin API container port, got: %+v", dpContainer.Ports)

	require.Contains(t, dpContainer.Env, corev1.EnvVar{Name: "KONG_ADMIN_LISTEN", Value: "off"})
	for _, e := range dpContainer.Env {
		require.Falsef(t,
			strings.HasPrefix(e.Name, "KONG_ADMIN_SSL_") || strings.HasPrefix(e.Name, "KONG_NGINX_ADMIN_SSL_"),
			"unexpected admin TLS env var %s", e.Name,
		)
	}
}
