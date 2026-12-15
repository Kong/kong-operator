package konnecteventgateway

import (
	"reflect"
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	apiwatch "k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/helpers/eventually"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

func TestEventGatewayVirtualClusterProducePolicy(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	t.Log("Setting up the manager with reconcilers")
	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())
	factory := sdkmocks.NewMockSDKFactory(t)
	sdk := factory.SDK
	envtest.StartReconcilers(ctx, t, mgr, logs,
		konnect.NewKonnectEntityReconciler(factory, logging.DevelopmentMode, mgr.GetClient(),
			konnect.WithKonnectEntitySyncPeriod[configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](consts.KonnectInfiniteSyncTime),
			konnect.WithMetricRecorder[configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](&metricsmocks.MockRecorder{}),
		),
	)

	t.Log("Setting up clients")
	cl, err := client.NewWithWatch(mgr.GetConfig(), client.Options{
		Scheme: scheme.Get(),
	})
	require.NoError(t, err)
	clientNamespaced := client.NewNamespacedClient(mgr.GetClient(), ns.Name)

	t.Log("Creating KonnectAPIAuthConfiguration and programmed KonnectEventGateway")
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, clientNamespaced)
	eventGateway := deploy.KonnectEventGateway(t, ctx, clientNamespaced, apiAuth)

	const gatewayID = "gateway-12345"
	envtest.UpdateKonnectEventGatewayStatusWithProgrammed(t, ctx, clientNamespaced, eventGateway, gatewayID)

	t.Run("should create, update and delete EventGatewayVirtualClusterProducePolicy successfully", func(t *testing.T) {
		const (
			backendClusterID   = "backend-cluster-12345"
			virtualClusterID   = "virtual-cluster-12345"
			producePolicyID    = "produce-policy-12345"
			initialName        = "add-header-1"
			initialDescription = "produce policy created from envtest"
			initialHeaderValue = "added-value"
			updatedDescription = "produce policy updated from envtest"
			updatedHeaderValue = "updated-value"
		)

		w := envtest.SetupWatch[configurationv1alpha1.EventGatewayVirtualClusterProducePolicyList](t, ctx, cl, client.InNamespace(ns.Name))

		t.Log("Creating EventGatewayBackendCluster and setting its status to programmed")
		backendCluster := deploy.EventGatewayBackendCluster(t, ctx, clientNamespaced, eventGateway, deploy.WithName("backend-cluster-a"))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if !assert.NoError(ct, clientNamespaced.Get(ctx, client.ObjectKeyFromObject(backendCluster), backendCluster)) {
				return
			}
			backendCluster.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(backendCluster.GetGeneration())}
			backendCluster.Status.KonnectEntityStatus = konnectv1alpha2.KonnectEntityStatus{
				ID:        backendClusterID,
				ServerURL: sdkmocks.SDKServerURL,
				OrgID:     "org-id",
			}
			backendCluster.Status.GatewayID = &configurationv1alpha1.KonnectEntityRef{ID: gatewayID}
			require.NoError(ct, clientNamespaced.Status().Update(ctx, backendCluster))
		}, consts.WaitTime, consts.TickTime)

		t.Log("Creating EventGatewayVirtualCluster and setting its status to programmed")
		virtualCluster := deploy.EventGatewayVirtualCluster(t, ctx, clientNamespaced, backendCluster, deploy.WithName("virtual-cluster-a"))
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			if !assert.NoError(ct, clientNamespaced.Get(ctx, client.ObjectKeyFromObject(virtualCluster), virtualCluster)) {
				return
			}
			virtualCluster.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(virtualCluster.GetGeneration())}
			virtualCluster.Status.KonnectEntityStatus = konnectv1alpha2.KonnectEntityStatus{
				ID:        virtualClusterID,
				ServerURL: sdkmocks.SDKServerURL,
				OrgID:     "org-id",
			}
			virtualCluster.Status.GatewayID = &configurationv1alpha1.KonnectEntityRef{ID: gatewayID}
			require.NoError(ct, clientNamespaced.Status().Update(ctx, virtualCluster))
		}, consts.WaitTime, consts.TickTime)

		policy := testEnvtestEventGatewayVirtualClusterProducePolicy(
			ns.Name,
			virtualCluster.GetName(),
			initialName,
			initialDescription,
			initialHeaderValue,
		)
		expectedCreateRequest, err := policy.ToCreateEventGatewayVirtualClusterProducePolicyRequest(ctx, clientNamespaced)
		require.NoError(t, err)
		expectedCreateRequest.GatewayID = gatewayID
		expectedCreateRequest.VirtualClusterID = virtualClusterID

		sdk.EventGatewayVirtualClusterProducePoliciesSDK.EXPECT().
			CreateEventGatewayVirtualClusterProducePolicy(
				mock.Anything,
				mock.MatchedBy(func(req sdkkonnectops.CreateEventGatewayVirtualClusterProducePolicyRequest) bool {
					// The operator adds its metadata labels (k8s-uid etc.), which
					// depend on the created object, so check and strip them first.
					if req.EventGatewayProducePolicyCreate == nil || req.EventGatewayProducePolicyCreate.EventGatewayModifyHeadersPolicyCreate == nil {
						return false
					}
					union := *req.EventGatewayProducePolicyCreate
					variant := *union.EventGatewayModifyHeadersPolicyCreate
					labels, ok := withoutOperatorLabels(variant.Labels, policy.GetUID())
					if !ok {
						return false
					}
					variant.Labels = labels
					union.EventGatewayModifyHeadersPolicyCreate = &variant
					req.EventGatewayProducePolicyCreate = &union
					return reflect.DeepEqual(req, *expectedCreateRequest)
				}),
			).
			Return(&sdkkonnectops.CreateEventGatewayVirtualClusterProducePolicyResponse{
				EventGatewayPolicy: &sdkkonnectcomp.EventGatewayPolicy{
					ID: producePolicyID,
				},
			}, nil)

		t.Log("Creating EventGatewayVirtualClusterProducePolicy")
		require.NoError(t, clientNamespaced.Create(ctx, policy))

		t.Log("Waiting for EventGatewayVirtualClusterProducePolicy to be programmed")
		envtest.WatchFor(t, ctx, w, apiwatch.Modified,
			envtest.AssertsAnd(
				envtest.ObjectMatchesName(policy),
				envtest.ObjectMatchesKonnectID[*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](producePolicyID),
				envtest.ObjectHasConditionProgrammedSetToTrue[*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](),
				func(p *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy) bool {
					cfg := p.Spec.APISpec.EventGatewayVirtualClusterProducePolicyConfig
					return p.GetGatewayID() == gatewayID &&
						p.GetVirtualClusterID() == virtualClusterID &&
						cfg != nil &&
						cfg.ModifyHeadersPolicyCreate != nil &&
						cfg.ModifyHeadersPolicyCreate.Name == initialName &&
						cfg.ModifyHeadersPolicyCreate.Description == initialDescription &&
						cfg.ModifyHeadersPolicyCreate.Config.Actions[0].Set != nil &&
						cfg.ModifyHeadersPolicyCreate.Config.Actions[0].Set.Value == initialHeaderValue &&
						controllerutil.ContainsFinalizer(p, konnect.KonnectCleanupFinalizer)
				},
			),
			"EventGatewayVirtualClusterProducePolicy didn't get Programmed status condition, parent IDs, Konnect ID, or cleanup finalizer",
		)
		envtest.EventuallyAssertSDKExpectations(t, sdk.EventGatewayVirtualClusterProducePoliciesSDK, consts.WaitTime, consts.TickTime)

		t.Log("Setting up SDK expectations on EventGatewayVirtualClusterProducePolicy update")
		policyToPatch := policy.DeepCopy()
		policyToPatch.Spec.APISpec.ModifyHeadersPolicyCreate.Description = updatedDescription
		policyToPatch.Spec.APISpec.ModifyHeadersPolicyCreate.Config.Actions[0].Set.Value = updatedHeaderValue
		expectedUpdateRequest, err := policyToPatch.ToUpdateEventGatewayVirtualClusterProducePolicyRequest(ctx, clientNamespaced)
		require.NoError(t, err)
		expectedUpdateRequest.GatewayID = gatewayID
		expectedUpdateRequest.VirtualClusterID = virtualClusterID
		expectedUpdateRequest.PolicyID = producePolicyID

		sdk.EventGatewayVirtualClusterProducePoliciesSDK.EXPECT().
			UpdateEventGatewayVirtualClusterProducePolicy(
				mock.Anything,
				mock.MatchedBy(func(req sdkkonnectops.UpdateEventGatewayVirtualClusterProducePolicyRequest) bool {
					// The operator adds its metadata labels (k8s-uid etc.), which
					// depend on the created object, so check and strip them first.
					if req.EventGatewayProducePolicyUpdate == nil || req.EventGatewayProducePolicyUpdate.EventGatewayModifyHeadersPolicy == nil {
						return false
					}
					union := *req.EventGatewayProducePolicyUpdate
					variant := *union.EventGatewayModifyHeadersPolicy
					labels, ok := withoutOperatorLabels(variant.Labels, policy.GetUID())
					if !ok {
						return false
					}
					variant.Labels = labels
					union.EventGatewayModifyHeadersPolicy = &variant
					req.EventGatewayProducePolicyUpdate = &union
					return reflect.DeepEqual(req, *expectedUpdateRequest)
				}),
			).
			Return(&sdkkonnectops.UpdateEventGatewayVirtualClusterProducePolicyResponse{}, nil)

		t.Log("Patching EventGatewayVirtualClusterProducePolicy")
		require.NoError(t, clientNamespaced.Patch(ctx, policyToPatch, client.MergeFrom(policy)))
		policy = policyToPatch

		t.Log("Waiting for EventGatewayVirtualClusterProducePolicy to be patched")
		envtest.WatchFor(t, ctx, w, apiwatch.Modified,
			envtest.AssertsAnd(
				envtest.ObjectMatchesName(policy),
				envtest.ObjectMatchesKonnectID[*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](producePolicyID),
				envtest.ObjectHasConditionProgrammedSetToTrue[*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy](),
				func(p *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy) bool {
					cfg := p.Spec.APISpec.EventGatewayVirtualClusterProducePolicyConfig
					return p.GetGatewayID() == gatewayID &&
						p.GetVirtualClusterID() == virtualClusterID &&
						cfg != nil &&
						cfg.ModifyHeadersPolicyCreate != nil &&
						cfg.ModifyHeadersPolicyCreate.Description == updatedDescription &&
						cfg.ModifyHeadersPolicyCreate.Config.Actions[0].Set != nil &&
						cfg.ModifyHeadersPolicyCreate.Config.Actions[0].Set.Value == updatedHeaderValue
				},
			),
			"EventGatewayVirtualClusterProducePolicy didn't get patched",
		)
		envtest.EventuallyAssertSDKExpectations(t, sdk.EventGatewayVirtualClusterProducePoliciesSDK, consts.WaitTime, consts.TickTime)

		t.Log("Setting up SDK expectations on EventGatewayVirtualClusterProducePolicy deletion")
		sdk.EventGatewayVirtualClusterProducePoliciesSDK.EXPECT().
			DeleteEventGatewayVirtualClusterProducePolicy(
				mock.Anything,
				sdkkonnectops.DeleteEventGatewayVirtualClusterProducePolicyRequest{
					GatewayID:        gatewayID,
					VirtualClusterID: virtualClusterID,
					PolicyID:         producePolicyID,
				},
			).
			Return(&sdkkonnectops.DeleteEventGatewayVirtualClusterProducePolicyResponse{}, nil)

		t.Log("Deleting EventGatewayVirtualClusterProducePolicy")
		require.NoError(t, clientNamespaced.Delete(ctx, policy))
		eventually.WaitForObjectToNotExist(t, ctx, clientNamespaced, policy, consts.WaitTime, consts.TickTime)
		envtest.EventuallyAssertSDKExpectations(t, sdk.EventGatewayVirtualClusterProducePoliciesSDK, consts.WaitTime, consts.TickTime)
	})
}

func testEnvtestEventGatewayVirtualClusterProducePolicy(
	namespace, virtualClusterName, name, description, headerValue string,
) *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy {
	return &configurationv1alpha1.EventGatewayVirtualClusterProducePolicy{
		Name:      "virtual-cluster-produce-policy",
		Namespace: namespace,
		Spec: configurationv1alpha1.EventGatewayVirtualClusterProducePolicySpec{
			EventGatewayVirtualClusterRef: configurationv1alpha1.EventGatewayObjectRef{
				Type: configurationv1alpha1.EventGatewayObjectRefTypeNamespacedRef,
				NamespacedRef: &commonv1alpha1.NamespacedRef{
					Name: virtualClusterName,
				},
			},
			APISpec: configurationv1alpha1.EventGatewayVirtualClusterProducePolicyAPISpec{
				EventGatewayVirtualClusterProducePolicyConfig: &configurationv1alpha1.EventGatewayVirtualClusterProducePolicyConfig{
					Type: configurationv1alpha1.EventGatewayVirtualClusterProducePolicyConfigTypeModifyHeadersPolicyCreate,
					ModifyHeadersPolicyCreate: &configurationv1alpha1.EventGatewayModifyHeadersPolicyCreate{
						Name:        name,
						Description: description,
						Labels: configurationv1alpha1.Labels{
							"team": "platform",
						},
						Config: configurationv1alpha1.EventGatewayModifyHeadersPolicyCreateConfig{
							Actions: []configurationv1alpha1.EventGatewayModifyHeaderAction{
								{
									Op: configurationv1alpha1.EventGatewayModifyHeaderActionTypeSet,
									Set: &configurationv1alpha1.EventGatewayModifyHeaderSetAction{
										Key:   "x-added-header",
										Value: headerValue,
									},
								},
							},
						},
					},
				},
			},
		},
	}
}
