package consts

import "time"

// ServiceType is a re-typing of string to be used to distinguish between proxy and admin service.
type ServiceType string

// -----------------------------------------------------------------------------
// Consts - Standard Kubernetes Object Labels
// -----------------------------------------------------------------------------

const (
	// OperatorLabelPrefix is the common label prefix used by the operator.
	OperatorLabelPrefix = "gateway-operator.konghq.com/"

	// OperatorAnnotationPrefix is the common annotation prefix used by the operator.
	OperatorAnnotationPrefix = OperatorLabelPrefix

	// GatewayOperatorManagedByLabel is the label that is used for objects which
	// were created by this operator.
	// The value associated with this label indicated what component is controlling
	// the resource that has this label set, e.g. controlplane.
	GatewayOperatorManagedByLabel = OperatorLabelPrefix + "managed-by"

	// GatewayOperatorManagedByNameLabel is the label that is used for objects which
	// were created by this operator.
	// The value set for this label is the name of the object that is controlling
	// the resource that has this label set.
	// This can be used e.g. as a link between a managing object and the managed object
	// specifying when there's a cross namespace reference which is disallowed by the
	// Kubernetes API.
	GatewayOperatorManagedByNameLabel = OperatorLabelPrefix + "managed-by-name"

	// GatewayOperatorManagedByNamespaceLabel is the label that is used for objects which
	// were created by this operator.
	// The value set for this label is the namespace of the object that is controlling
	// the resource that has this label set.
	// This can be used e.g. as a link between a managing object and the managed object
	// specifying when there's a cross namespace reference which is disallowed by the
	// Kubernetes API.
	GatewayOperatorManagedByNamespaceLabel = OperatorLabelPrefix + "managed-by-namespace"

	// GatewayOperatorKongPluginTypeLabel is the label set on KongPlugin instances
	// to indicate the type of the plugin.
	// It is used to filter KongPlugin instances that are managed by the ControlPlane.
	GatewayOperatorKongPluginTypeLabel = OperatorLabelPrefix + "kong-plugin-type"

	// GatewayOperatorOwnerUIDControlPlane is the label that is used for objects
	// to indicate a ControlPlane resource is the owner of the object.
	// The value set for this label is the UID of the ControlPlane resource that
	// owns the object.
	GatewayOperatorOwnerUIDControlPlane = OperatorLabelPrefix + "controlplane-owner-uid"

	// GatewayManagedLabelValue indicates that the object's lifecycle is managed by
	// the gateway controller.
	GatewayManagedLabelValue = "gateway"

	// GatewayNameLabel is the label key defined by GEP-1762 that must be present
	// on all resources generated in response to a Gateway. The value is set to
	// the Gateway's name.
	GatewayNameLabel = "gateway.networking.k8s.io/gateway-name"

	// ServiceSecretLabel is a label that is added to operator related Service
	// Secrets to designate which Service this particular Secret it used by.
	ServiceSecretLabel = OperatorLabelPrefix + "service-secret"

	// OperatorLabelSelector is a label name that is used for operator resources
	// as a label selector key.
	// Used with e.g. DataPlane's status.selector field.
	OperatorLabelSelector = OperatorLabelPrefix + "selector"

	// ControlPlaneServiceLabel is a Service's label that is used to indicate which kind of Service it is.
	ControlPlaneServiceLabel = OperatorLabelPrefix + "service"

	// SecretUsedByServiceLabel is a Secret's label that is used to indicate which Service kind is using the Secret.
	SecretUsedByServiceLabel = OperatorLabelPrefix + "secret-used-by-service"

	// ControlPlaneServiceKindAdmin is the value for SecretUsedByServiceLabel or ControlPlaneServiceLabel that
	// is used to indicate that a Service is an admin service.
	ControlPlaneServiceKindAdmin = "admin"

	// ControlPlaneServiceKindWebhook is the value for the SecretUsedByServiceLabel or ControlPlaneServiceLabel
	// that is used to indicate that a Service is a webhook service.
	ControlPlaneServiceKindWebhook = "webhook"

	// CertPurposeLabel indicates the purpose of a certificate.
	CertPurposeLabel = OperatorLabelPrefix + "cert-purpose"

	// GatewayStaticNamingAnnotation indicates that the gateway uses static naming for its resources.
	// This means that the DataPlane, ControlPlane and KonnectGatewayControlPlane resources
	// are named as the Gateway resource.
	//
	// NOTE: Kubernetes names only. The Control Plane in Konnect is named
	// "<namespace>_<gateway-name>", as Konnect names are unique per org.
	GatewayStaticNamingAnnotation = OperatorAnnotationPrefix + "static-naming"

	// CertExpiresAtAnnotation is the annotation used to store the certificate expiration time
	// in RFC3339 format as an annotation on the Secret containing the certificate.
	CertExpiresAtAnnotation = "konghq.com/cert-expires-at"
)

// -----------------------------------------------------------------------------
// Consts - Names and Paths for Shared Resources
// -----------------------------------------------------------------------------

const (
	// ClusterCertificateVolume is the name of the volume that holds the certificate
	// and keys which are used for serving traffic and  ControlPlane and DataPlane communication.
	ClusterCertificateVolume = "cluster-certificate"

	// ClusterCertificateVolumeMountPath holds the path where cluster certificate
	// volume will be mounted.
	ClusterCertificateVolumeMountPath = "/var/cluster-certificate"

	// TLSCRT is the filename for the tls.crt.
	TLSCRT = "tls.crt"

	// TLSKey is the filename for the tls.key.
	TLSKey = "tls.key"

	// CACRT is the filename for the ca.crt.
	CACRT = "ca.crt"

	// TLSCRTPath is the full path for the tls.crt file.
	TLSCRTPath = ClusterCertificateVolumeMountPath + "/" + TLSCRT

	// TLSKeyPath is the full path for the tls.key file.
	TLSKeyPath = ClusterCertificateVolumeMountPath + "/" + TLSKey

	// TLSCACRTPath is the full path for the ca.crt file.
	TLSCACRTPath = ClusterCertificateVolumeMountPath + "/" + CACRT

	// CertFieldSecret is the field name in Kubernetes secret - WebhookCertificateConfigSecretName.
	CertFieldSecret = "cert"

	// KeyFieldSecret is the field name in Kubernetes secret - WebhookCertificateConfigSecretName.
	KeyFieldSecret = "key"

	// CAFieldSecret is the field name in Kubernetes secret - WebhookCertificateConfigSecretName.
	CAFieldSecret = "ca"

	// KongClusterCertVolume is the name of the volume that holds the certificate the enables
	// communication between Kong and Konnect.
	KongClusterCertVolume = "kong-cluster-cert"

	// KongClusterCertVolumeMountPath holds the path where the Kong Cluster certificate
	// volume will be mounted.
	KongClusterCertVolumeMountPath = "/etc/secrets/kong-cluster-cert"
)

// -----------------------------------------------------------------------------
// Consts - Kong proxy environment variables
// -----------------------------------------------------------------------------

const (
	// ClusterCertEnvKey is the environment variable name for the cluster certificate.
	ClusterCertEnvKey = "KONG_CLUSTER_CERT"
	// ClusterCertKeyEnvKey is the environment variable name for the cluster certificate key.
	ClusterCertKeyEnvKey = "KONG_CLUSTER_CERT_KEY"
	// RouterFlavorEnvKey is the environment variable name for the Kong router flavor.
	RouterFlavorEnvKey = "KONG_ROUTER_FLAVOR"
)

// -----------------------------------------------------------------------------
// Consts - Konnect related consts
// -----------------------------------------------------------------------------

const (
	// DefaultKonnectSyncPeriod is the default sync period for Konnect entities.
	DefaultKonnectSyncPeriod = time.Minute

	// DefaultKonnectDriftCheckPeriod is the maximum time after which a Konnect
	// Kong Gateway entity is verified against Konnect even when no config
	// version change was observed.
	DefaultKonnectDriftCheckPeriod = time.Hour

	// DefaultKonnectSyncHashKeySecretName is the default name of the Secret
	// holding the key used to compute keyed HMAC-SHA256 hashes of
	// secret-bearing Konnect entities persisted in their status.
	DefaultKonnectSyncHashKeySecretName = "kong-operator-konnect-sync-hash-key"

	// DefaultKonnectRequestTimeout is the default timeout for requests to Konnect API.
	DefaultKonnectRequestTimeout = 10 * time.Second

	// DefaultKonnectListPageSize is the default page size requested when listing
	// Konnect entities to find the Konnect entity of an object, e.g. by its
	// Kubernetes UID. It is the largest one accepted (MaxKonnectListPageSize),
	// and also Konnect's default page size: for an endpoint whose next page the
	// SDK cannot see (e.g. config stores, whose cursor is not in
	// meta.page.next as the spec says), the lookup then scans as many entities
	// as without a page size.
	DefaultKonnectListPageSize = 100
	// MaxKonnectListPageSize is the largest page size every Konnect list
	// endpoint the operator lists accepts (e.g. portals reject a larger one).
	MaxKonnectListPageSize = 100

	// DefaultMaxConcurrentReconcilesKonnect is the default max concurrent
	// reconciles for Konnect entities controllers.
	DefaultMaxConcurrentReconcilesKonnect = uint(8)

	// DefaultMaxConcurrentReconcilesDataPlane is the default max concurrent
	// reconciles for the DataPlane controllers.
	DefaultMaxConcurrentReconcilesDataPlane = uint(1)

	// DefaultMaxConcurrentReconcilesControlPlane is the default max concurrent
	// reconciles for the ControlPlane controllers.
	DefaultMaxConcurrentReconcilesControlPlane = uint(1)

	// DefaultMaxConcurrentReconcilesGateway is the default max concurrent
	// reconciles for the Gateway controllers.
	DefaultMaxConcurrentReconcilesGateway = uint(1)

	// DefaultMaxConcurrentReconcilesHybridRoute is the default max concurrent
	// reconciles for each Hybrid Gateway route controller.
	DefaultMaxConcurrentReconcilesHybridRoute = uint(1)
)

const (
	// DefaultCertTTL is the default time-to-live for certificates issued by the operator.
	// Set to 10 years to be as it used to be in the past, but it can be overridden by user.
	DefaultCertTTL = 10 * 365 * 24 * time.Hour
	// DefaultCertExpirationMargin is the default duration before certificate
	// expiration at which the operator will trigger certificate renewal.
	// Set to 7 days to ensure certificates are renewed well before they expire.
	DefaultCertExpirationMargin = 7 * 24 * time.Hour
)

const (
	// KongIngressControllerPluginsAnnotation is the name of the annotation set on Services
	// which indicates to ControlPlane which KongPlugin instances to enable
	// for the Service.
	//
	// Ref: https://docs.konghq.com/kubernetes-ingress-controller/latest/reference/custom-resources/#kongplugin
	KongIngressControllerPluginsAnnotation = "konghq.com/plugins"

	// KongPluginNamePrometheus is the name of the KongPlugin for the Prometheus plugin.
	KongPluginNamePrometheus = "prometheus"
)

// MaxKongServiceTimeout is the largest timeout Kong accepts for Service connect, read, and
// write timeouts. Kong has no "disable" value, so a zero-duration backendRequest timeout
// (which the Gateway API defines as "no timeout") is mapped to this as the closest emulation.
const MaxKongServiceTimeout = 2147483646
