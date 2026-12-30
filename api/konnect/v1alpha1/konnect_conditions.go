package v1alpha1

const (
	// KonnectEntityProgrammedConditionType is the condition that
	// indicates whether the entity has been programmed in Konnect.
	KonnectEntityProgrammedConditionType = "Programmed"

	// KonnectEntityProgrammedReasonProgrammed is the reason for the Programmed condition.
	// It is set when the entity has been programmed in Konnect.
	KonnectEntityProgrammedReasonProgrammed = "Programmed"
	// KonnectEntityProgrammedReasonKonnectAPIOpFailed is the reason for the Programmed condition.
	// It is set when the entity has failed to be programmed in Konnect.
	KonnectEntityProgrammedReasonKonnectAPIOpFailed = "KonnectAPIOpFailed"
	// KonnectEntityProgrammedReasonFailedToResolveConsumerGroupRefs is the reason for the Programmed condition.
	// It is set when one or more KongConsumerGroup references could not be resolved.
	KonnectEntityProgrammedReasonFailedToResolveConsumerGroupRefs = "FailedToResolveConsumerGroupRefs"
	// KonnectEntityProgrammedReasonFailedToReconcileConsumerGroupsWithKonnect is the reason for the Programmed condition.
	// It is set when one or more KongConsumerGroup references could not be reconciled with Konnect.
	KonnectEntityProgrammedReasonFailedToReconcileConsumerGroupsWithKonnect = "FailedToReconcileConsumerGroupsWithKonnect"
	// KonnectEntityProgrammedReasonConditionWithStatusFalseExists is the reason for the Programmed condition.
	// It is set when there's at least one status condition (not Programmed) with status false.
	KonnectEntityProgrammedReasonConditionWithStatusFalseExists = "ConditionWithStatusFalseExists"
	// KonnectEntityProgrammedReasonDeletionBlocked is the reason for the Programmed condition.
	// It is set when the entity's deletion is blocked by Konnect, e.g. when a
	// KonnectConfigStore still holds secret entries that must be removed first.
	KonnectEntityProgrammedReasonDeletionBlocked = "DeletionBlocked"
	// KonnectEntityProgrammedReasonInvalidTags is the reason for the Programmed condition.
	// It is set when the entity's tags (from spec or the konghq.com/tags annotation) contain
	// tags with prefixes reserved for the Kubernetes metadata of the source object (e.g. "k8s-uid:").
	KonnectEntityProgrammedReasonInvalidTags = "InvalidTags"
	// KonnectEntityProgrammedReasonInvalid is the reason for the Programmed condition.
	// It is set when the entity isn't sent to Konnect because the gateway can't run
	// it, e.g. an Event Gateway listener on a port another listener of its gateway
	// has. The message tells why.
	KonnectEntityProgrammedReasonInvalid = "Invalid"

	// KonnectGatewayControlPlaneProgrammedReasonFailedToSetControlPlaneGroupMembers is the reason for the Programmed
	// condition. It is set when the control plane
	// group members could not be set.
	KonnectGatewayControlPlaneProgrammedReasonFailedToSetControlPlaneGroupMembers = "FailedToSetControlPlaneGroupMembers"
)

const (
	// KonnectEntityAPIAuthConfigurationResolvedRefConditionType is the type of the
	// condition that indicates whether the APIAuth configuration reference is
	// valid and points to an existing APIAuth configuration.
	KonnectEntityAPIAuthConfigurationResolvedRefConditionType = "APIAuthResolvedRef"

	// KonnectEntityAPIAuthConfigurationResolvedRefReasonResolvedRef is the reason
	// used with the APIAuthResolvedRef condition type indicating that the APIAuth
	// configuration reference has been resolved.
	KonnectEntityAPIAuthConfigurationResolvedRefReasonResolvedRef = "ResolvedRef"
	// KonnectEntityAPIAuthConfigurationResolvedRefReasonRefNotFound is the reason
	// used with the APIAuthResolvedRef condition type indicating that the APIAuth
	// configuration reference could not be resolved.
	KonnectEntityAPIAuthConfigurationResolvedRefReasonRefNotFound = "RefNotFound"
	// KonnectEntityAPIAuthConfigurationResolvedRefReasonRefNotPermitted is the reason
	// used with the APIAuthResolvedRef condition type indicating that the APIAuth
	// configuration reference is not permitted by a KongReferenceGrant.
	KonnectEntityAPIAuthConfigurationResolvedRefReasonRefNotPermitted = "RefNotPermitted"
	// KonnectEntityAPIAuthConfigurationResolvedRefReasonRefInvalid is the reason
	// used with the APIAuthResolvedRef condition type indicating that the APIAuth
	// configuration reference is invalid and could not be resolved.
	// Condition message can contain more information about the error.
	KonnectEntityAPIAuthConfigurationResolvedRefReasonRefInvalid = "RefInvalid"
)

const (
	// KonnectEntityAPIAuthConfigurationValidConditionType is the type of the
	// condition that indicates whether the referenced APIAuth configuration is
	// valid.
	KonnectEntityAPIAuthConfigurationValidConditionType = "APIAuthValid"

	// KonnectEntityAPIAuthConfigurationReasonValid is the reason used with the
	// APIAuthRefValid condition type indicating that the APIAuth configuration
	// referenced by the entity is valid.
	KonnectEntityAPIAuthConfigurationReasonValid = "Valid"
	// KonnectEntityAPIAuthConfigurationReasonInvalid is the reason used with the
	// APIAuthRefValid condition type indicating that the APIAuth configuration
	// referenced by the entity is invalid.
	KonnectEntityAPIAuthConfigurationReasonInvalid = "Invalid"
)

const (
	// ControlPlaneRefValidConditionType is the type of the condition that indicates
	// whether the ControlPlane reference is valid and points to an existing
	// ControlPlane.
	ControlPlaneRefValidConditionType = "ControlPlaneRefValid"

	// ControlPlaneRefReasonValid is the reason used with the ControlPlaneRefValid
	// condition type indicating that the ControlPlane reference is valid.
	ControlPlaneRefReasonValid = "Valid"
	// ControlPlaneRefReasonInvalid is the reason used with the ControlPlaneRefValid
	// condition type indicating that the ControlPlane reference is invalid.
	ControlPlaneRefReasonInvalid = "Invalid"
	// ControlPlaneRefReasonNotProgrammed is the reason used with the ControlPlaneRefValid
	// condition type indicating that the referenced ControlPlane exists but is not
	// yet programmed in Konnect. This is typically a transient condition that resolves
	// when the ControlPlane successfully syncs with the Konnect API.
	ControlPlaneRefReasonNotProgrammed = "NotProgrammed"
)

const (
	// KongServiceRefValidConditionType is the type of the condition that indicates
	// whether the KongService reference is valid and points to an existing
	// KongService.
	KongServiceRefValidConditionType = "KongServiceRefValid"

	// KongServiceRefReasonValid is the reason used with the KongServiceRefValid
	// condition type indicating that the KongService reference is valid.
	KongServiceRefReasonValid = "Valid"
	// KongServiceRefReasonInvalid is the reason used with the KongServiceRefValid
	// condition type indicating that the KongService reference is invalid.
	KongServiceRefReasonInvalid = "Invalid"
)

const (
	// KongConsumerRefValidConditionType is the type of the condition that indicates
	// whether the KongConsumer reference is valid and points to an existing
	// KongConsumer.
	KongConsumerRefValidConditionType = "KongConsumerRefValid"

	// KongConsumerRefReasonValid is the reason used with the KongConsumerRefValid
	// condition type indicating that the KongConsumer reference is valid.
	KongConsumerRefReasonValid = "Valid"
	// KongConsumerRefReasonInvalid is the reason used with the KongConsumerRefValid
	// condition type indicating that the KongConsumer reference is invalid.
	KongConsumerRefReasonInvalid = "Invalid"
)

const (
	// KongConsumerGroupRefsValidConditionType is the type of the condition that indicates
	// whether the KongConsumerGroups referenced by the entity are valid and all point to
	// existing KongConsumerGroups.
	//
	// NOTICE: This intentionally keeps the historical "KongConsumerGroupRefsValid" value
	// (distinct from the shared commonv1alpha1.ConsumerGroupRefsValidConditionType) for compatibility,
	//  so that upgrades don't leave a stale duplicate condition on existing KongConsumers.
	KongConsumerGroupRefsValidConditionType = "KongConsumerGroupRefsValid"
)

const (
	// KongUpstreamRefValidConditionType is the type of the condition that indicates
	// whether the KongUpstream reference is valid and points to an existing KongUpstream.
	KongUpstreamRefValidConditionType = "KongUpstreamRefValid"

	// KongUpstreamRefReasonValid is the reason used with the KongUpstreamRefValid
	// condition type indicating that the KongUpstream reference is valid.
	KongUpstreamRefReasonValid = "Valid"
	// KongUpstreamRefReasonInvalid is the reason used with the KongUpstreamRefValid
	// condition type indicating that the KongUpstream reference is invalid.
	KongUpstreamRefReasonInvalid = "Invalid"
	// KongUpstreamRefReasonRefNotPermitted is the reason used with the KongUpstreamRefValid
	// condition type indicating that a KongReferenceGrant is missing or invalid for
	// a cross-namespace upstreamRef.
	KongUpstreamRefReasonRefNotPermitted = "RefNotPermitted"
)

const (
	// CreateInputsAppliedConditionType reports whether current create-only inputs match the recorded fingerprint.
	CreateInputsAppliedConditionType = "CreateInputsApplied"
	// CreateInputsReasonApplied indicates the inputs match a successful create request.
	CreateInputsReasonApplied = "Applied"
	// CreateInputsReasonUnchanged indicates current inputs match the recorded fingerprint.
	CreateInputsReasonUnchanged = "Unchanged"
	// CreateInputsReasonValueChanged indicates changed inputs cannot be applied.
	CreateInputsReasonValueChanged = "ValueChanged"
	// CreateInputsReasonBaselineEstablished indicates inputs match an unverified legacy baseline.
	CreateInputsReasonBaselineEstablished = "BaselineEstablished"
	// CreateInputsReasonInputsUnavailable indicates inputs cannot currently be resolved.
	CreateInputsReasonInputsUnavailable = "InputsUnavailable"
)

const (
	// SecretRefValidConditionType is the type of the condition that indicates
	// whether the Secret reference is valid and points to an existing Secret.
	SecretRefValidConditionType = "SecretRefValid"
	// SecretRefReasonValid is the reason used with the SecretRefValid
	// condition type indicating that the Secret reference is valid.
	SecretRefReasonValid = "Valid"
	// SecretRefReasonInvalid is the reason used with the SecretRefValid
	// condition type indicating that the Secret reference is invalid.
	SecretRefReasonInvalid = "Invalid"
)

const (
	// ConfigMapRefValidConditionType is the type of the condition that
	// indicates whether the ConfigMap references are valid and point to
	// existing ConfigMaps containing the referenced keys.
	ConfigMapRefValidConditionType = "ConfigMapRefValid"
	// ConfigMapRefReasonValid is the reason used with the ConfigMapRefValid
	// condition type indicating that the ConfigMap references are valid.
	ConfigMapRefReasonValid = "Valid"
	// ConfigMapRefReasonInvalid is the reason used with the ConfigMapRefValid
	// condition type indicating that a ConfigMap reference is invalid.
	ConfigMapRefReasonInvalid = "Invalid"
)

const (
	// KeySetRefValidConditionType is the type of the condition that indicates
	// whether the KeySet reference is valid and points to an existing
	// KeySet.
	KeySetRefValidConditionType = "KeySetRefValid"

	// KeySetRefReasonValid is the reason used with the KeySetRefValid
	// condition type indicating that the KeySet reference is valid.
	KeySetRefReasonValid = "Valid"
	// KeySetRefReasonInvalid is the reason used with the KeySetRefValid
	// condition type indicating that the KeySet reference is invalid.
	KeySetRefReasonInvalid = "Invalid"
)

const (
	// KongCertificateRefValidConditionType is the type of the condition that indicates
	// whether the KongCertificate reference is valid and points to an existing KongCertificate.
	KongCertificateRefValidConditionType = "KongCertificateRefValid"

	// KongCertificateRefReasonValid is the reason used with the KongCertificateRefValid
	// condition type indicating that the KongCertificate reference is valid.
	KongCertificateRefReasonValid = "Valid"
	// KongCertificateRefReasonInvalid is the reason used with the KongCertificateRefValid
	// condition type indicating that the KongCertificate reference is invalid.
	KongCertificateRefReasonInvalid = "Invalid"
)

const (
	// DataPlaneCertificateProvisionedConditionType is the type of the condition that indicates
	// whether the DataPlane certificate has been properly provisioned in Konnect.
	DataPlaneCertificateProvisionedConditionType = "DataPlaneCertificateProvisioned"

	// DataPlaneCertificateProvisionedReasonProvisioned is the reason
	// used with the DataPlaneCertificateProvisioned condition type indicating that the
	// referenced DataPlane client certificate has been provisioned in Konnect.
	DataPlaneCertificateProvisionedReasonProvisioned = "Provisioned"
	// DataPlaneCertificateProvisionedReasonRefNotFound is the reason
	// used with the DataPlaneCertificateProvisioned condition type indicating that the
	// referenced DataPlane client certificate is not found.
	DataPlaneCertificateProvisionedReasonRefNotFound = "RefNotFound"
	// DataPlaneCertificateProvisionedReasonInvalidSecret is the reason
	// used with the DataPlaneCertificateProvisioned condition type indicating that the
	// referenced DataPlane client certificate secret is invalid.
	DataPlaneCertificateProvisionedReasonInvalidSecret = "InvalidSecret"
	// DataPlaneCertificateProvisionedReasonKonnectAPIOpFailed is the reason
	// used with the DataPlaneCertificateProvisioned condition type indicating that the
	// DataPlane client certificate creation in Konnect has failed.
	DataPlaneCertificateProvisionedReasonKonnectAPIOpFailed = "KonnectAPIOpFailed"
	// DataPlaneCertificateProvisionedReasonProvisioning is the reason
	// used with the DataPlaneCertificateProvisioned condition type indicating that the
	// DataPlane client certificate creation in Konnect is in progress.
	DataPlaneCertificateProvisionedReasonProvisioning = "Provisioning"
)

const (
	// KonnectNetworkRefsValidConditionType is the type of the condition that indicates
	// whether the Konnect network reference is valid and points to an existing Konnect network.
	KonnectNetworkRefsValidConditionType = "KonnectNetworkRefsValid"

	// KonnectNetworkRefsReasonValid is the reason used with the KonnectNetworkRefsValid
	// condition type indicating that the Konnect network reference is valid.
	KonnectNetworkRefsReasonValid = "Valid"
	// KonnectNetworkRefsReasonInvalid is the reason used with the KonnectNetworkRefsValid
	// condition type indicating that the Konnect network reference is invalid.
	KonnectNetworkRefsReasonInvalid = "Invalid"
)

const (
	// ControlPlaneMirroredConditionType is the type of the condition that indicates
	// the status for the control plane mirroring.
	ControlPlaneMirroredConditionType = "Mirrored"

	// ControlPlaneMirroredReasonMirrored is the reason used with the
	// Mirrored condition type indicating that the control plane
	// mirroring has succeeded.
	ControlPlaneMirroredReasonMirrored = "Mirrored"
	// ControlPlaneMirroredReasonFailed is the reason used with the
	// Mirrored condition type indicating that the control plane
	// mirroring has failed.
	ControlPlaneMirroredReasonFailed = "Failed"
)

const (
	// MCPServerMirroredConditionType is the type of the condition that indicates
	// the status for the MCP server mirroring.
	MCPServerMirroredConditionType = "Mirrored"

	// MCPServerMirroredReasonMirrored is the reason used with the
	// Mirrored condition type indicating that the MCP server
	// mirroring has succeeded.
	MCPServerMirroredReasonMirrored = "Mirrored"
	// MCPServerMirroredReasonFailed is the reason used with the
	// Mirrored condition type indicating that the MCP server
	// mirroring has failed.
	MCPServerMirroredReasonFailed = "Failed"
)

const (
	// KonnectEntityAdoptedConditionType is the type of the condition that indicates
	// the status for adopting existing entity in Konnect.
	KonnectEntityAdoptedConditionType = "Adopted"
	// KonnectEntityAdoptedReasonAdopted is the reason used with the Adopted condition type
	// indicating that the adopting of the entity succeeded.
	KonnectEntityAdoptedReasonAdopted = "Adopted"
	// KonnectEntityAdoptedReasonFetchFailed is the reason used with the Adopted condition type
	// indicating that the fetching of the entity failed.
	KonnectEntityAdoptedReasonFetchFailed = "FetchFailed"
	// KonnectEntityAdoptedReasonUIDConflict is the reason used with the Adopted condition type
	// indicating that the entity is managed by another Kubernetes object with a different UID
	// (checked by the label or tag of the entity).
	KonnectEntityAdoptedReasonUIDConflict = "UIDConflict"
	// KonnectEntityAdoptedReasonNotMatch is the reason used with the Adopted condition type
	// indicating that the spec of the object does not match the entity in Konnect when adopted in match mode.
	KonnectEntityAdoptedReasonNotMatch = "NotMatch"
)

const (
	// KongPluginRefValidConditionType is the type of the condition that indicates
	// whether the KongPlugin reference in KongPluginBinding.spec.pluginRef is valid,
	// i.e. the KongPlugin exists and the cross-namespace access is permitted by a
	// KongReferenceGrant (when applicable).
	KongPluginRefValidConditionType = "PluginRefValid"

	// KongPluginRefReasonValid is the reason used with the PluginRefValid condition type
	// indicating that the pluginRef is valid (same-namespace, or cross-namespace with a grant).
	KongPluginRefReasonValid = "Valid"
	// KongPluginRefReasonRefNotPermitted is the reason used with the PluginRefValid
	// condition type indicating that a KongReferenceGrant is missing or invalid for a
	// cross-namespace pluginRef.
	KongPluginRefReasonRefNotPermitted = "RefNotPermitted"
	// KongPluginRefReasonInvalid is the reason used with the PluginRefValid condition type
	// indicating that the referenced KongPlugin does not exist or cannot be fetched.
	KongPluginRefReasonInvalid = "Invalid"
)

const (
	// KongCACertificateRefsValidConditionType is the type of the condition that indicates
	// whether the KongCACertificate references are valid and point to existing KongCACertificates.
	KongCACertificateRefsValidConditionType = "KongCACertificateRefsValid"

	// KongCACertificateRefsReasonValid is the reason used with the KongCACertificateRefsValid
	// condition type indicating that all KongCACertificate references are valid.
	KongCACertificateRefsReasonValid = "Valid"
	// KongCACertificateRefsReasonInvalid is the reason used with the KongCACertificateRefsValid
	// condition type indicating that one or more KongCACertificate references are invalid.
	KongCACertificateRefsReasonInvalid = "Invalid"
)

const (
	// KonnectConfigStoreSyncPairValidConditionType is the type of the condition that
	// indicates whether the certificate/key pair referenced by a KonnectConfigStoreSync
	// in Combined mode forms a valid x509 pair. In Split mode it reports True with
	// reason NotApplicable.
	KonnectConfigStoreSyncPairValidConditionType = "PairValid"

	// KonnectConfigStoreSyncSyncedConditionType is the type of the condition that
	// indicates whether all Config Store entries owned by a KonnectConfigStoreSync
	// are in sync with the referenced Secret.
	KonnectConfigStoreSyncSyncedConditionType = "Synced"
)

const (
	// KonnectConfigStoreSyncSecretRefReasonNotFound is the reason used with the
	// SecretRefValid condition type indicating that the referenced Secret does
	// not exist.
	KonnectConfigStoreSyncSecretRefReasonNotFound = "NotFound"
	// KonnectConfigStoreSyncSecretRefReasonNotAllowed is the reason used with the
	// SecretRefValid condition type indicating that the cross-namespace Secret
	// reference is not permitted by a KongReferenceGrant.
	KonnectConfigStoreSyncSecretRefReasonNotAllowed = "NotAllowed"
)

const (
	// KonnectConfigStoreSyncPairValidReasonPairMismatch is the reason used with the
	// PairValid condition type indicating that the certificate and private key do
	// not form a valid x509 pair.
	KonnectConfigStoreSyncPairValidReasonPairMismatch = "PairMismatch"
	// KonnectConfigStoreSyncPairValidReasonNotApplicable is the reason used with the
	// PairValid condition type (reported as True) in Split mode, where no pair
	// validation applies.
	KonnectConfigStoreSyncPairValidReasonNotApplicable = "NotApplicable"
)

const (
	// KonnectConfigStoreSyncSyncedReasonAllEntriesUpToDate is the reason used with the
	// Synced condition type indicating that all entries are in sync with the Secret.
	KonnectConfigStoreSyncSyncedReasonAllEntriesUpToDate = "AllEntriesUpToDate"
	// KonnectConfigStoreSyncSyncedReasonWaitingForConfigStore is the reason used with
	// the Synced condition type indicating that the referenced KonnectConfigStore is
	// missing or not yet programmed, so no push can be attempted.
	KonnectConfigStoreSyncSyncedReasonWaitingForConfigStore = "WaitingForConfigStore"
	// KonnectConfigStoreSyncSyncedReasonSecretRefInvalid is the reason used with the
	// Synced condition type indicating that the referenced Secret is missing or its
	// reference is not permitted.
	KonnectConfigStoreSyncSyncedReasonSecretRefInvalid = "SecretRefInvalid"
	// KonnectConfigStoreSyncSyncedReasonPairMismatch is the reason used with the
	// Synced condition type indicating that the certificate/key pair is invalid and
	// nothing was pushed.
	KonnectConfigStoreSyncSyncedReasonPairMismatch = "PairMismatch"
	// KonnectConfigStoreSyncSyncedReasonValueTooLarge is the reason used with the
	// Synced condition type indicating that the entry value exceeds the 8192-character
	// Config Store cap.
	KonnectConfigStoreSyncSyncedReasonValueTooLarge = "ValueTooLarge"
	// KonnectConfigStoreSyncSyncedReasonKeyTooLong is the reason used with the
	// Synced condition type indicating that a resolved store key exceeds the
	// 512-byte Config Store cap.
	KonnectConfigStoreSyncSyncedReasonKeyTooLong = "KeyTooLong"
	// KonnectConfigStoreSyncSyncedReasonKeyConflict is the reason used with the
	// Synced condition type indicating that another sync owns the resolved
	// (storeID, storeKey) pair.
	KonnectConfigStoreSyncSyncedReasonKeyConflict = "KeyConflict"
	// KonnectConfigStoreSyncSyncedReasonPushFailed is the reason used with the
	// Synced condition type indicating that the Konnect write failed.
	KonnectConfigStoreSyncSyncedReasonPushFailed = "PushFailed"
	// KonnectConfigStoreSyncSyncedReasonEntryInUse is the reason used with the
	// Synced condition type indicating that deletion is blocked because an entry
	// is still referenced by Konnect configuration.
	KonnectConfigStoreSyncSyncedReasonEntryInUse = "EntryInUse"
	// KonnectConfigStoreSyncSyncedReasonConfigStoreDeletionBlocked is the reason used
	// with the Synced condition type indicating that the referenced KonnectConfigStore
	// is being deleted while still holding this sync's entries.
	KonnectConfigStoreSyncSyncedReasonConfigStoreDeletionBlocked = "ConfigStoreDeletionBlocked"
)

const (
	// ConfigStoreRefValidConditionType is the type of the condition that indicates
	// whether the KonnectConfigStore reference is valid and points to an existing,
	// programmed KonnectConfigStore.
	ConfigStoreRefValidConditionType = "ConfigStoreRefValid"

	// ConfigStoreRefReasonValid is the reason used with the ConfigStoreRefValid
	// condition type indicating that the KonnectConfigStore reference is valid.
	ConfigStoreRefReasonValid = "Valid"
	// ConfigStoreRefReasonInvalid is the reason used with the ConfigStoreRefValid
	// condition type indicating that the referenced KonnectConfigStore does not
	// exist, cannot be fetched, or that the reference itself is not allowed.
	ConfigStoreRefReasonInvalid = "Invalid"
	// ConfigStoreRefReasonNotProgrammed is the reason used with the ConfigStoreRefValid
	// condition type indicating that the referenced KonnectConfigStore exists but has
	// not been programmed in Konnect yet, so its Konnect ID is not known.
	ConfigStoreRefReasonNotProgrammed = "NotProgrammed"
	// ConfigStoreRefReasonRefNotPermitted is the reason used with the ConfigStoreRefValid
	// condition type indicating that no KongReferenceGrant in the referenced namespace
	// allows the cross-namespace reference to the KonnectConfigStore.
	ConfigStoreRefReasonRefNotPermitted = "RefNotPermitted"
)
