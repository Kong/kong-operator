package converter

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/builder"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/namegen"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/refs"
	"github.com/kong/kong-operator/v2/controller/hybridgateway/utils"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/controller/pkg/secrets"
	secretref "github.com/kong/kong-operator/v2/controller/pkg/secrets/ref"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/pkg/metadata"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

var _ APIConverter[gwtypes.Gateway] = &gatewayConverter{}
var _ OrphanedResourceHandler = &gatewayConverter{}

// gatewayConverter is a concrete implementation of the APIConverter interface for Gateway.
type gatewayConverter struct {
	client.Client

	gateway         *gwtypes.Gateway
	controlPlaneRef *commonv1alpha1.ControlPlaneRef
	outputStore     []client.Object
	expectedGVKs    []schema.GroupVersionKind

	// referenceGrantVersion is the ReferenceGrant API GroupVersion (v1 or v1beta1)
	// served by the cluster, resolved when the converter is constructed.
	referenceGrantVersion schema.GroupVersion
}

// newGatewayConverter returns a new instance of gatewayConverter.
// referenceGrantVersion selects which ReferenceGrant API version is listed when
// evaluating cross-namespace listener certificateRefs.
func newGatewayConverter(
	gateway *gwtypes.Gateway,
	cl client.Client,
	referenceGrantVersion schema.GroupVersion,
) APIConverter[gwtypes.Gateway] {
	return &gatewayConverter{
		Client:                cl,
		gateway:               gateway,
		referenceGrantVersion: referenceGrantVersion,
		outputStore:           []client.Object{},
		expectedGVKs: []schema.GroupVersionKind{
			{Group: configurationv1alpha1.GroupVersion.Group, Version: configurationv1alpha1.GroupVersion.Version, Kind: "KongSNI"},
			{Group: configurationv1alpha1.GroupVersion.Group, Version: configurationv1alpha1.GroupVersion.Version, Kind: "KongCertificate"},
		},
	}
}

// GetRootObject implements APIConverter.
//
// Returns the Gateway resource that this converter is managing.
func (c *gatewayConverter) GetRootObject() gwtypes.Gateway {
	return *c.gateway
}

// Translate implements APIConverter.
//
// Performs the translation of a Gateway resource into Kong-specific resources.
// This is the main entry point for the conversion process.
//
// For each TLS listener in the Gateway:
//   - Creates a KongCertificate from a Secret, or references an existing KongCertificate
//   - Creates a KongSNI resource for the listener's hostname
//
// If errors occur while processing individual listeners, they are accumulated and
// returned as a joined error. Successfully processed listeners will still have their
// Kong resources created in the output store.
//
// Parameters:
//   - ctx: The context for API calls and cancellation
//   - logger: Logger for structured logging
//
// Returns:
//   - int: Number of Kong resources created during translation
//   - error: Accumulated errors from listener processing, or nil if all successful
func (c *gatewayConverter) Translate(ctx context.Context, logger logr.Logger) (int, error) {
	logger = logger.WithValues("phase", "gateway-translate")
	log.Debug(logger, "Starting Gateway translation")

	ctx = utils.WithTagCache(ctx)

	// Check if the gateway is handled by this controller.
	// It could happen when the GatewayClass is changed to an unsupported one.
	// This check prevents the translation from proceeding in such cases and allows
	// the reconciler to clean up any previously created resources.
	isInKonnect, err := refs.IsGatewayInKonnect(ctx, c.Client, c.gateway)
	if err != nil {
		return 0, fmt.Errorf("failed to check if Gateway is supported: %w", err)
	}

	if !isInKonnect {
		log.Debug(logger, "Gateway is not supported by this controller, skipping translation", "gateway", client.ObjectKeyFromObject(c.gateway))
		return 0, nil
	}

	// Get the ControlPlaneRef for this Gateway from its KonnectExtension.
	controlPlaneRef, err := refs.GetControlPlaneRefByGateway(ctx, c.Client, c.gateway)
	if err != nil {
		return 0, fmt.Errorf("failed to get ControlPlaneRef for Gateway: %w", err)
	}
	c.controlPlaneRef = controlPlaneRef
	// Clear namespace to indicate same namespace as Gateway. Currently, cross-namespace references are not supported.
	c.controlPlaneRef.KonnectNamespacedRef.Namespace = ""

	var listenerErrors []error

	for i := range c.gateway.Spec.Listeners {
		listener := &c.gateway.Spec.Listeners[i]

		// Passthrough listeners ignore certificateRefs.
		if listener.TLS == nil || refs.IsTLSPassthroughListener(*listener) {
			log.Debug(logger, "Skipping listener without TLS termination", "listener", listener)
			continue
		}
		if len(listener.TLS.CertificateRefs) > 1 && slices.ContainsFunc(listener.TLS.CertificateRefs, refs.IsKongCertificateRef) {
			log.Info(logger, "Only one certificate per listener is supported", "listener", listener.Name)
			continue
		}

		// Process each certificate reference in the listener
		for _, certRef := range listener.TLS.CertificateRefs {
			if err := c.processListenerCertificate(ctx, logger, listener, certRef); err != nil {
				listenerErr := fmt.Errorf("failed to process certificate for listener %s (port %d): %w", listener.Name, listener.Port, err)
				listenerErrors = append(listenerErrors, listenerErr)
				log.Error(logger, err, "Failed to process listener certificate",
					"listener", listener.Name,
					"port", listener.Port,
					"certificateRef", certRef.Name)
			}
		}
	}

	// Return accumulated errors if any occurred
	if len(listenerErrors) > 0 {
		return len(c.outputStore), fmt.Errorf("failed to process %d listener(s): %w", len(listenerErrors), errors.Join(listenerErrors...))
	}

	return len(c.outputStore), nil
}

// GetOutputStore implements APIConverter.
// It converts all objects generated by Translate to unstructured resources.
func (c *gatewayConverter) GetOutputStore(_ context.Context, logger logr.Logger) ([]unstructured.Unstructured, error) {
	return convertOutputStoreToUnstructured(logger, c.Scheme(), c.outputStore)
}

// GetExpectedGVKs returns the list of GroupVersionKinds that this converter expects to manage for Gateway resources.
func (c *gatewayConverter) GetExpectedGVKs() []schema.GroupVersionKind {
	return c.expectedGVKs
}

// UpdateRootObjectStatus updates the status of the Gateway resource.
//
// NOTE: This method is not implemented for Gateway resource as status updates
// are handled by the Gateway controller.
// Implementing this would cause more than 1 controller to update the status of
// the same resource which can lead to conflicts and endless update loops.
func (c *gatewayConverter) UpdateRootObjectStatus(ctx context.Context, logger logr.Logger) (updated bool, stop bool, err error) {
	return false, false, nil
}

// HandleOrphanedResource implements OrphanedResourceHandler.
//
// Determines whether an orphaned resource should be deleted or preserved during cleanup.
// Resources are only deleted if they are owned by this specific Gateway instance.
// This prevents accidental deletion of resources that may be owned by other Gateways.
//
// Parameters:
//   - ctx: The context for the operation
//   - logger: Logger for structured logging
//   - resource: The orphaned resource to evaluate
//
// Returns:
//   - skipDelete: true if the resource should be preserved, false if it should be deleted
//   - err: any error encountered during evaluation
func (c *gatewayConverter) HandleOrphanedResource(ctx context.Context, logger logr.Logger, resource *unstructured.Unstructured) (skipDelete bool, err error) {
	if resource.GetKind() == "KongCertificate" {
		for _, desired := range c.outputStore {
			sni, ok := desired.(*configurationv1alpha1.KongSNI)
			if !ok {
				continue
			}
			namespace := sni.Namespace
			if sni.Spec.CertificateRef.Namespace != nil {
				namespace = *sni.Spec.CertificateRef.Namespace
			}
			if namespace == resource.GetNamespace() && sni.Spec.CertificateRef.Name == resource.GetName() {
				return true, nil
			}
		}
	}
	// Check if the resource is owned by this gateway.
	if k8sutils.IsOwnedByRefUID(resource, c.gateway.UID) {
		// Resource is owned by this gateway, allow deletion.
		log.Debug(logger, "Resource is owned by this gateway, allowing deletion",
			"resource", resource.GetName(),
			"kind", resource.GetKind(),
			"gateway", c.gateway.Name)
		return false, nil
	}

	// Resource is not owned by this gateway, skip deletion
	log.Debug(logger, "Resource is not owned by this gateway, skipping deletion",
		"resource", resource.GetName(),
		"kind", resource.GetKind(),
		"gateway", c.gateway.Name)
	return true, nil
}

// processListenerCertificate processes a certificate reference from a listener,
// creating a KongCertificate and associated KongSNI resources.
func (c *gatewayConverter) processListenerCertificate(
	ctx context.Context,
	logger logr.Logger,
	listener *gwtypes.Listener,
	certRef gatewayv1.SecretObjectReference,
) error {
	if refs.IsKongCertificateRef(certRef) {
		if listener.TLS != nil && listener.TLS.Mode != nil && *listener.TLS.Mode != gatewayv1.TLSModeTerminate {
			log.Info(logger, "KongCertificate references require TLS termination", "listener", listener.Name)
			return nil
		}
		cert, err := refs.ResolveListenerKongCertificate(ctx, c.Client, c.referenceGrantVersion, c.gateway, c.gateway, certRef)
		if err != nil {
			if invalid, ok := errors.AsType[*refs.ListenerCertificateRefError](err); ok {
				log.Info(logger, "Listener KongCertificate reference is not resolved",
					"listener", listener.Name, "reason", invalid.Reason, "message", invalid.Message)
				// Omit invalid bindings so orphan cleanup also revokes previously programmed SNIs.
				return nil
			}
			return err
		}
		sniTags := utils.MergeTags(logger,
			cert.Spec.Tags,
			metadata.ExtractTags(c.gateway),
			utils.TagsForGatewayClassOf(ctx, logger, c.Client, c.gateway),
		)
		sni, err := c.buildKongSNI(listener, cert, sniTags)
		if err != nil {
			return fmt.Errorf("failed to build KongSNI: %w", err)
		}
		c.outputStore = append(c.outputStore, &sni)
		return nil
	}

	// Validate that the certificate reference is for a core/v1 Secret.
	if certRef.Group != nil && string(*certRef.Group) != corev1.GroupName && string(*certRef.Group) != "" {
		log.Debug(logger, "Skipping certificate reference with unsupported group",
			"listener", listener.Name,
			"group", *certRef.Group)
		return nil
	}

	if certRef.Kind != nil && string(*certRef.Kind) != "Secret" {
		log.Debug(logger, "Skipping certificate reference with unsupported kind",
			"listener", listener.Name,
			"kind", *certRef.Kind)
		return nil
	}

	// Determine the namespace for the secret reference.
	secretNamespace := c.gateway.Namespace
	if certRef.Namespace != nil {
		secretNamespace = string(*certRef.Namespace)
	}

	// Ensure namespace is set in the certRef for validation.
	certRefWithNamespace := certRef
	if certRefWithNamespace.Namespace == nil {
		ns := gatewayv1.Namespace(secretNamespace)
		certRefWithNamespace.Namespace = &ns
	}

	// Check if the Gateway is allowed to reference the Secret via ReferenceGrants.
	whyNotGranted, isGranted, err := secretref.CheckReferenceGrantForSecret(ctx, c.Client, c.referenceGrantVersion, c.gateway, certRefWithNamespace)
	if err != nil {
		return fmt.Errorf("failed to check ReferenceGrant for secret %s/%s: %w", secretNamespace, certRef.Name, err)
	}
	if !isGranted {
		log.Info(logger, "Skipping certificate reference not permitted by ReferenceGrant",
			"listener", listener.Name,
			"secret", fmt.Sprintf("%s/%s", secretNamespace, certRef.Name),
			"reason", whyNotGranted)
		return nil
	}

	// Verify the Secret exists and is a valid TLS secret.
	secret := &corev1.Secret{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: secretNamespace, Name: string(certRef.Name)}, secret); err != nil {
		if apierrors.IsNotFound(err) {
			log.Debug(logger, "Skipping certificate reference to non-existent secret",
				"listener", listener.Name,
				"secret", fmt.Sprintf("%s/%s", secretNamespace, certRef.Name))
			return nil
		}
		return fmt.Errorf("failed to get secret %s/%s: %w", secretNamespace, certRef.Name, err)
	}

	// Validate that the secret contains valid TLS certificate data.
	if !secrets.IsTLSSecretValid(secret) {
		return fmt.Errorf("invalid TLS secret %s/%s for listener %+v", secretNamespace, certRef.Name, listener)
	}

	// KongCertificate/KongSNI tags come from the TLS Secret's konghq.com/tags annotation, plus the
	// tags inherited from the Gateway that owns the listener and from its GatewayClass. Tags on
	// the backend Service must still not leak here.
	certTags := utils.MergeTags(logger,
		metadata.ExtractTags(secret),
		metadata.ExtractTags(c.gateway),
		utils.TagsForGatewayClassOf(ctx, logger, c.Client, c.gateway),
	)

	// Create the KongCertificate resource.
	kongCert, err := c.buildKongCertificate(listener, certRef, secretNamespace, certTags)
	if err != nil {
		return fmt.Errorf("failed to build KongCertificate: %w", err)
	}
	c.outputStore = append(c.outputStore, &kongCert)

	// Create KongSNI resource for the listener's hostname.
	kongSNI, err := c.buildKongSNI(listener, &kongCert, certTags)
	if err != nil {
		return fmt.Errorf("failed to build KongSNI: %w", err)
	}
	c.outputStore = append(c.outputStore, &kongSNI)

	log.Debug(logger, "Successfully processed TLS certificate for listener",
		"listener", listener,
		"secret", fmt.Sprintf("%s/%s", secretNamespace, certRef.Name),
		"certificate", kongCert.Name,
		"sni", kongSNI.Name)

	return nil
}

// buildKongCertificate creates a KongCertificate resource from a Gateway listener and certificate reference.
func (c *gatewayConverter) buildKongCertificate(
	listener *gwtypes.Listener,
	certRef gatewayv1.SecretObjectReference,
	secretNamespace string,
	tags []string,
) (configurationv1alpha1.KongCertificate, error) {

	// Generate a name for the KongCertificate resource.
	certName := namegen.NewKongCertificateName(c.gateway.Name, strconv.Itoa(int(listener.Port)), string(listener.Name))
	cert, err := builder.NewKongCertificate().
		WithName(certName).
		WithNamespace(c.gateway.Namespace).
		WithSecretRef(string(certRef.Name), secretNamespace).
		WithControlPlaneRef(*c.controlPlaneRef).
		WithLabels(c.gateway, listener).
		WithAnnotations(c.gateway).
		WithSpecTags(tags).
		WithOwner(c.gateway).
		Build()

	if err != nil {
		return configurationv1alpha1.KongCertificate{}, err
	}

	return cert, nil
}

// buildKongSNI creates a KongSNI resource for a Gateway listener.
// If the listener has a hostname, creates an SNI for that hostname.
// If no hostname is specified, creates an SNI with a wildcard (*).
func (c *gatewayConverter) buildKongSNI(
	listener *gwtypes.Listener,
	kongCert *configurationv1alpha1.KongCertificate,
	tags []string,
) (configurationv1alpha1.KongSNI, error) {
	// Determine hostname to create SNI for.
	hostname := "*" // Default to wildcard if no hostname specified
	if listener.Hostname != nil && *listener.Hostname != "" {
		hostname = string(*listener.Hostname)
	}

	certificateRef := commonv1alpha1.NamespacedRef{Name: kongCert.Name}
	if kongCert.Namespace != c.gateway.Namespace {
		certificateRef.Namespace = new(kongCert.Namespace)
	}
	sni, err := builder.NewKongSNI().
		WithName(namegen.NewKongCertificateName(c.gateway.Name, strconv.Itoa(int(listener.Port)), string(listener.Name))).
		WithNamespace(c.gateway.Namespace).
		WithSNIName(hostname).
		WithCertificateRef(certificateRef).
		WithLabels(c.gateway, listener).
		WithAnnotations(c.gateway).
		WithSpecTags(tags).
		WithOwner(c.gateway).
		Build()

	if err != nil {
		return configurationv1alpha1.KongSNI{}, err
	}

	return sni, nil
}
