package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/go-logr/logr"
	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	kcfgkonnect "github.com/kong/kong-operator/v2/api/konnect"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	konnectv1alpha2 "github.com/kong/kong-operator/v2/api/konnect/v1alpha2"
	"github.com/kong/kong-operator/v2/controller/konnect/constraints"
	sdkops "github.com/kong/kong-operator/v2/controller/konnect/ops/sdk"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/internal/metrics"
	"github.com/kong/kong-operator/v2/internal/utils/crossnamespace"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

// Op is the type for the operation type of a Konnect entity.
type Op string

const (
	// CreateOp is the operation type for creating a Konnect entity.
	CreateOp Op = "create"
	// GetOp is the operation type for getting a Konnect entity.
	GetOp Op = "get"
	// UpdateOp is the operation type for updating a Konnect entity.
	UpdateOp Op = "update"
	// DeleteOp is the operation type for deleting a Konnect entity.
	DeleteOp Op = "delete"
	// AdoptOp is the operation type for adopting an existing Konnect entity.
	AdoptOp Op = "adopt"
)

type konnectIDPersister interface {
	PersistsKonnectID() bool
}

// EntityPersistsKonnectID reports whether an entity persists a Konnect ID in status.
// Entities that persist a Konnect ID require it to be present for update and delete
// operations, while non-persisting entities (e.g. singleton sub-resources) are
// reconciled, finalized, and deleted without one.
func EntityPersistsKonnectID(obj konnectIDPersister) bool {
	return obj.PersistsKonnectID()
}

// Create creates a Konnect entity.
func Create[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	ctx context.Context,
	sdk sdkops.SDKWrapper,
	cl client.Client,
	metricRecorder metrics.Recorder,
	e TEnt,
) (*T, error) {
	var (
		err   error
		start = time.Now()

		entityType = e.GetTypeName()
		statusCode int
	)

	switch ent := any(e).(type) {
	case *konnectv1alpha2.KonnectGatewayControlPlane:
		err = ensureControlPlane(ctx, sdk.GetControlPlaneSDK(), sdk.GetControlPlaneGroupSDK(), cl, ent)
	case *konnectv1alpha1.KonnectCloudGatewayNetwork:
		err = createKonnectNetwork(ctx, sdk.GetCloudGatewaysSDK(), ent)
	case *konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration:
		err = createKonnectDataPlaneGroupConfiguration(ctx, sdk.GetCloudGatewaysSDK(), cl, ent, sdk.GetServer().Region())
	case *konnectv1alpha1.KonnectCloudGatewayTransitGateway:
		err = createKonnectTransitGateway(ctx, sdk.GetCloudGatewaysSDK(), ent)
	case *configurationv1alpha1.KongService:
		err = createService(ctx, sdk.GetServicesSDK(), ent)
	case *configurationv1alpha1.KongRoute:
		err = createRoute(ctx, sdk.GetRoutesSDK(), ent)
	case *configurationv1.KongConsumer:
		err = createConsumer(ctx, sdk.GetConsumersSDK(), sdk.GetConsumerGroupsSDK(), cl, ent)
	case *configurationv1beta1.KongConsumerGroup:
		err = createConsumerGroup(ctx, sdk.GetConsumerGroupsSDK(), ent)
	case *configurationv1alpha1.KongPluginBinding:
		err = createPlugin(ctx, cl, sdk.GetPluginSDK(), ent)
	case *configurationv1alpha1.KongUpstream:
		err = createUpstream(ctx, sdk.GetUpstreamsSDK(), ent)
	case *configurationv1alpha1.KongCredentialBasicAuth:
		err = createKongCredentialBasicAuth(ctx, sdk.GetBasicAuthCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialAPIKey:
		err = createKongCredentialAPIKey(ctx, sdk.GetAPIKeyCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialACL:
		err = createKongCredentialACL(ctx, sdk.GetACLCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialJWT:
		err = createKongCredentialJWT(ctx, sdk.GetJWTCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialHMAC:
		err = createKongCredentialHMAC(ctx, sdk.GetHMACCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCACertificate:
		err = createCACertificate(ctx, cl, sdk.GetCACertificatesSDK(), ent)
	case *configurationv1alpha1.KongCertificate:
		err = createCertificate(ctx, cl, sdk.GetCertificatesSDK(), ent)
	case *configurationv1alpha1.KongTarget:
		err = createTarget(ctx, sdk.GetTargetsSDK(), ent)
	case *configurationv1alpha1.KongVault:
		err = createVault(ctx, cl, sdk.GetVaultSDK(), ent)
	case *configurationv1alpha1.KongKey:
		err = createKey(ctx, sdk.GetKeysSDK(), ent)
	case *configurationv1alpha1.KongKeySet:
		err = createKeySet(ctx, sdk.GetKeySetsSDK(), ent)
	case *configurationv1alpha1.KongSNI:
		err = createSNI(ctx, sdk.GetSNIsSDK(), ent)
	case *configurationv1alpha1.KongDataPlaneClientCertificate:
		err = CreateKongDataPlaneClientCertificate(ctx, sdk.GetDataPlaneCertificatesSDK(), ent)
	case *configurationv1alpha1.EventGatewayVirtualClusterPolicyChain:
		_, err = applyEventGatewayVirtualClusterPolicyChain(ctx, cl, sdk.GetEventGatewayVirtualClusterPoliciesSDK(), ent, CreateOp)
	case *configurationv1alpha1.EventGatewayListenerPolicyChain:
		_, err = applyEventGatewayListenerPolicyChain(ctx, cl, sdk.GetEventGatewayListenerPoliciesSDK(), ent, CreateOp)
	case *configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain:
		_, err = applyEventGatewayVirtualClusterProducePolicyChain(ctx, cl, sdk.GetEventGatewayVirtualClusterProducePoliciesSDK(), ent, CreateOp)
	case *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain:
		_, err = applyEventGatewayVirtualClusterConsumePolicyChain(ctx, cl, sdk.GetEventGatewayVirtualClusterConsumePoliciesSDK(), ent, CreateOp)
	case *konnectv1alpha1.MCPServer:
		// MCPServer is mirror-only, so we use Konnect as the source of truth for it.
		err = ensureMCPServer(ctx, sdk.GetMCPServersSDK(), ent)
	case *konnectv1alpha1.KonnectEventGateway:
		err = sendChecked(ctx, cl, ent, checkAll[*konnectv1alpha1.KonnectEventGateway](),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayListener:
		err = sendChecked(ctx, cl, ent, checkAll(checkEventGatewayListener, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewayListener])),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayListenerPolicy:
		err = sendChecked(ctx, cl, ent, checkAll(checkEventGatewayListenerPolicy, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayListenerPolicy])),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayBackendCluster:
		// Not in Konnect yet, Konnect holds no virtual cluster of it: no lock.
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayBackendCluster, checkEventGatewayName[*configurationv1alpha1.EventGatewayBackendCluster]),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayVirtualCluster:
		err = withAnonymousRuleLock(ent.GetEventGatewayBackendClusterID(), func() error {
			return sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayVirtualCluster, checkEventGatewayVirtualClusterDNSLabel, checkEventGatewayName[*configurationv1alpha1.EventGatewayVirtualCluster]),
				func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
		})
	case *configurationv1alpha1.EventGatewayVirtualClusterPolicy:
		err = sendChecked(ctx, cl, ent, checkAll(checkEventGatewayVirtualClusterPolicy, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayVirtualClusterPolicy])),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy]),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayStaticKey:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewayStaticKey]),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayTLSTrustBundle:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewayTLSTrustBundle]),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewaySchemaRegistry:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewaySchemaRegistry]),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })
	case *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy]),
			func() error { return CreateGeneratedOps(ctx, sdk, cl, e) })

	// ---------------------------------------------------------------------
	// TODO: add other manually maintained Konnect types here
	default:
		err = CreateGeneratedOps(ctx, sdk, cl, e)
	}

	// Policy chains reorder existing singleton scopes and have no create-conflict
	// recovery. Do not use ID persistence as a proxy: other singleton resources,
	// such as PortalCustomDomain, can still recover through getKonnectIDForUID.
	var isPolicyChain bool
	switch any(e).(type) {
	case *configurationv1alpha1.EventGatewayVirtualClusterPolicyChain,
		*configurationv1alpha1.EventGatewayListenerPolicyChain,
		*configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain,
		*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain:
		isPolicyChain = true
	}

	var errGet error
	switch {
	case (ErrorIsCreateConflict(err) || isCreateNameConflict(e, err)) && !isPolicyChain:
		// If there was a conflict on the create request, we can assume the entity already exists.
		// We'll get its Konnect ID by listing all entities of its type filtered by the Kubernetes object UID.
		var id string
		id, errGet = getKonnectIDForUID(ctx, sdk, cl, e)

		if errConflict, ok := errors.AsType[ConflictOnCreateButNoConflifctHandlingImplementedError](errGet); ok {
			return e, errConflict
		}

		if errGet == nil && id != "" {
			e.SetKonnectID(id)
			SetKonnectEntityProgrammedConditionTrue(e)
		} else {
			if errGet != nil {
				err = fmt.Errorf("trying to find a matching Konnect entity matching the ID failed: %w, %w", errGet, err)
			}

			SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToCreateReason, err)
		}
	case IsNotSent(err):
		SetKonnectEntityProgrammedConditionFalse(e, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, err)
	case isCheckFailed(err):
		// Nothing was sent, but the check failed, e.g. reading Konnect with
		// an expired token: told as a create sent would tell it, and retried.
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToCreateReason, err)
	case err != nil:
		if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
			statusCode = errSDK.StatusCode
			SetKonnectEntityProgrammedConditionFalse(
				e, kcfgkonnect.KonnectEntitiesFailedToCreateReason, errSDK)
		} else if errRelationsFailed, ok := errors.AsType[KonnectEntityCreatedButRelationsFailedError](err); ok {
			e.SetKonnectID(errRelationsFailed.KonnectID)
			SetKonnectEntityProgrammedConditionFalse(e, errRelationsFailed.Reason, errRelationsFailed.Err)
		} else {
			SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToCreateReason, err)
		}
	default:
		SetKonnectEntityProgrammedConditionTrue(e)
	}

	var isMirror bool
	// For mirrorable entities, we need to check if the source type is mirror
	// and set the mirrored condition accordingly.
	if isMirrorableEntity(e) {
		isMirror = isMirrorEntity(e)
		if isMirror {
			if err == nil {
				SetKonnectEntityMirroredConditionTrue(e)
			} else {
				SetKonnectEntityMirroredConditionFalse(e, err)
			}
		}
	}

	logOpComplete(ctx, start, CreateOp, e, err)

	switch {
	case IsNotSent(err), isCheckFailed(err):
		// Not sent: no create to record.
	case err != nil:
		metricRecorder.RecordKonnectEntityOperationFailure(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationCreate,
			entityType,
			time.Since(start),
			failureStatusCode(statusCode, err),
		)
	case !isMirror:
		metricRecorder.RecordKonnectEntityOperationSuccess(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationCreate,
			entityType,
			time.Since(start),
		)
	}

	// Singleton chain failures must remain errors, including GET failures and
	// conflicts: there is no create/list-for-UID recovery for a policy chain.
	if isPolicyChain {
		return e, policyChainOperationError(err)
	}
	logger := loggerForEntity(ctx, e, CreateOp)
	err = IgnoreUnrecoverableAPIErr(err, logger)
	err = IgnoreAlreadyHandledErr(err, logger)

	return e, err
}

// isCreateNameConflict reports whether a create failed because the entity's
// name is already taken, for entity types whose Konnect API reports that as a
// 400 Bad Request instead of a 409 Conflict. As with a 409, the entity may be
// the object's own (e.g. created before its Konnect ID was persisted), so the
// caller looks it up by the Kubernetes UID label.
func isCreateNameConflict[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](e TEnt, err error) bool {
	switch any(e).(type) {
	case *konnectv1alpha1.KonnectEventGateway,
		*configurationv1alpha1.EventGatewayBackendCluster,
		*configurationv1alpha1.EventGatewayListener,
		*configurationv1alpha1.EventGatewayVirtualCluster,
		*configurationv1alpha1.EventGatewaySchemaRegistry,
		*configurationv1alpha1.EventGatewayTLSTrustBundle,
		*configurationv1alpha1.EventGatewayStaticKey,
		*configurationv1alpha1.EventGatewayDataPlaneCertificate,
		*configurationv1alpha1.EventGatewayListenerPolicy,
		*configurationv1alpha1.EventGatewayVirtualClusterPolicy,
		*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy,
		*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy:
		return errorIsNameMustBeUnique(err)
	default:
		return false
	}
}

// getKonnectIDForUID locates an existing Konnect entity that corresponds to the
// given Kubernetes object and returns its Konnect ID. For most entity types the
// lookup filters by the Kubernetes object UID tag; Cloud Gateway types that do
// not support tags are looked up by spec name where a name-based lookup exists.
//
// It is used both during create-conflict resolution (the entity already exists in
// Konnect) and during deletion to recover a Konnect ID that was never persisted to
// the object status, so the entity can still be cleaned up. It returns an empty ID
// (and nil error) when no matching entity exists or no lookup is possible for the
// type.
func getKonnectIDForUID[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	ctx context.Context,
	sdk sdkops.SDKWrapper,
	cl client.Client,
	e TEnt,
) (string, error) {
	switch ent := any(e).(type) {
	case *konnectv1alpha2.KonnectGatewayControlPlane:
		return getControlPlaneForUID(ctx, sdk.GetControlPlaneSDK(), sdk.GetControlPlaneGroupSDK(), cl, ent)
	case *konnectv1alpha1.KonnectCloudGatewayNetwork:
		// NOTE: since Cloud Gateways resources do not support labels/tags,
		// we can't reliably get the Konnect ID for a Cloud Gateway Network
		// given a K8s object UID. This uses a list, with a name filter, instead.
		return getKonnectNetworkMatchingSpecName(ctx, sdk.GetCloudGatewaysSDK(), ent)
	case *konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration:
		// NOTE: can't get the ID for a DataPlaneGroupConfiguration as this
		// resource type does not support labels/tags nor a name-based lookup.
		return "", nil
	case *konnectv1alpha1.KonnectCloudGatewayTransitGateway:
		return getKonnectTransitGatewayMatchingSpecName(ctx, sdk.GetCloudGatewaysSDK(), ent)
	case *configurationv1alpha1.KongService:
		return getKongServiceForUID(ctx, sdk.GetServicesSDK(), ent)
	case *configurationv1alpha1.KongRoute:
		return getKongRouteForUID(ctx, sdk.GetRoutesSDK(), ent)
	case *configurationv1alpha1.KongSNI:
		return getKongSNIForUID(ctx, sdk.GetSNIsSDK(), ent)
	case *configurationv1.KongConsumer:
		return getKongConsumerForUID(ctx, sdk.GetConsumersSDK(), ent)
	case *configurationv1beta1.KongConsumerGroup:
		return getKongConsumerGroupForUID(ctx, sdk.GetConsumerGroupsSDK(), ent)
	case *configurationv1alpha1.KongKeySet:
		return getKongKeySetForUID(ctx, sdk.GetKeySetsSDK(), ent)
	case *configurationv1alpha1.KongKey:
		return getKongKeyForUID(ctx, sdk.GetKeysSDK(), ent)
	case *configurationv1alpha1.KongUpstream:
		return getKongUpstreamForUID(ctx, sdk.GetUpstreamsSDK(), ent)
	case *configurationv1alpha1.KongTarget:
		return getKongTargetForUID(ctx, sdk.GetTargetsSDK(), ent)
	case *configurationv1alpha1.KongPluginBinding:
		return getPluginForUID(ctx, sdk.GetPluginSDK(), ent)
	case *configurationv1alpha1.KongVault:
		return getKongVaultForUID(ctx, sdk.GetVaultSDK(), ent)
	case *configurationv1alpha1.KongCredentialHMAC:
		return getKongCredentialHMACForUID(ctx, sdk.GetHMACCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialJWT:
		return getKongCredentialJWTForUID(ctx, sdk.GetJWTCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialBasicAuth:
		return getKongCredentialBasicAuthForUID(ctx, sdk.GetBasicAuthCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialAPIKey:
		return getKongCredentialAPIKeyForUID(ctx, sdk.GetAPIKeyCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialACL:
		return getKongCredentialACLForUID(ctx, sdk.GetACLCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCertificate:
		return getKongCertificateForUID(ctx, sdk.GetCertificatesSDK(), ent)
	case *configurationv1alpha1.KongCACertificate:
		return getKongCACertificateForUID(ctx, sdk.GetCACertificatesSDK(), ent)
	case *configurationv1alpha1.EventGatewayDataPlaneCertificate:
		return getEventGatewayDataPlaneCertificateForUID(ctx, sdk.GetEventGatewayDataPlaneCertificatesSDK(), cl, ent)
	case *aiconfigurationv1alpha1.AIGatewayDataPlaneCertificate:
		id, err := getForUID(ctx, sdk, e)
		if _, notFound := errors.AsType[EntityWithMatchingUIDNotFoundError](err); notFound {
			// Certificates created before the operator labeled them never get
			// a k8s-uid label: fall back to matching them by their content.
			return getLegacyAIGatewayDataPlaneCertificateForUID(ctx, sdk.GetAIGatewayDataPlaneCertificatesSDK(), cl, ent)
		}
		return id, err

	// ---------------------------------------------------------------------
	// TODO: add other manually maintained Konnect types here
	default:
		return getForUID(ctx, sdk, e)
	}
}

// controlPlaneRefUnresolvedWithoutID reports whether the entity has no ControlPlane ID
// because its ControlPlaneRef never resolved to a usable ControlPlane:
// ControlPlaneRefValid=False with reason Invalid (for example a Control Plane
// Group) or NotProgrammed (the referenced ControlPlane was never programmed).
// The ControlPlane ID is only copied to the status once the referenced
// ControlPlane is programmed, so in both cases the entity can't have been
// created in Konnect.
func controlPlaneRefUnresolvedWithoutID(ent k8sutils.ConditionsAware) bool {
	cpEnt, ok := ent.(interface{ GetControlPlaneID() string })
	if !ok || cpEnt.GetControlPlaneID() != "" {
		return false
	}
	cond, ok := k8sutils.GetCondition(konnectv1alpha1.ControlPlaneRefValidConditionType, ent)
	if !ok || cond.Status != metav1.ConditionFalse {
		return false
	}
	switch cond.Reason {
	case konnectv1alpha1.ControlPlaneRefReasonInvalid, konnectv1alpha1.ControlPlaneRefReasonNotProgrammed:
		return true
	default:
		return false
	}
}

// Delete deletes a Konnect entity.
// It returns an error if the entity does not have a Konnect ID or if the operation fails.
func Delete[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ctx context.Context, sdk sdkops.SDKWrapper, cl client.Client, metricRecorder metrics.Recorder, ent TEnt) error {
	if ent.GetKonnectStatus().GetKonnectID() == "" && EntityPersistsKonnectID(ent) {
		// An entity whose ControlPlaneRef was rejected (for example one that
		// references a Control Plane Group) or points at a ControlPlane that was
		// never programmed never gets a ControlPlane ID, so it
		// can't have been created in Konnect: creation requires that ID. There is
		// nothing to clean up, and probing Konnect without an ID would fail
		// forever. An empty ControlPlane ID alone proves nothing: a KongRoute gets
		// its ControlPlane ID from its KongService after the last status patch, so
		// the UID probe must still run for it.
		if controlPlaneRefUnresolvedWithoutID(ent) {
			return nil
		}

		// The Konnect ID was never persisted to the status. This can happen if the
		// operator created the entity in Konnect but was interrupted before writing
		// the ID to the status (and the in-memory record was lost, e.g. on restart).
		// Probe Konnect to recover the ID so the entity can still be cleaned up.
		id, errGet := getKonnectIDForUID(ctx, sdk, cl, ent)
		if errGet != nil {
			_, uidNotFound := errors.AsType[EntityWithMatchingUIDNotFoundError](errGet)
			_, idNotFound := errors.AsType[EntityWithMatchingIDNotFoundError](errGet)
			_, noConflictHandling := errors.AsType[ConflictOnCreateButNoConflifctHandlingImplementedError](errGet)
			relationsFailed, okRelationsFailed := errors.AsType[KonnectEntityCreatedButRelationsFailedError](errGet)
			switch {
			// No matching entity exists in Konnect (it was never created or is
			// already gone), so there is nothing to delete.
			case uidNotFound, idNotFound:
				return nil
			// No lookup is implemented for this type, so we can't determine whether a
			// Konnect entity exists. There's nothing we can safely delete.
			case noConflictHandling:
				return nil
			// The entity was found (its Konnect ID is known) but a side effect of the
			// lookup failed, e.g. setting control plane group membership. That side
			// effect is irrelevant when the entity is being deleted, so proceed with
			// the recovered ID instead of getting stuck requeueing on the error.
			case okRelationsFailed && relationsFailed.KonnectID != "":
				id = relationsFailed.KonnectID
			default:
				return fmt.Errorf(
					"failed to look up Konnect ID for %T %s during deletion: %w",
					ent, client.ObjectKeyFromObject(ent), errGet,
				)
			}
		}
		if id == "" {
			// No matching Konnect entity exists (it was never created or is already
			// gone), so there is nothing to delete.
			return nil
		}
		ent.SetKonnectID(id)
	}

	var (
		err        error
		start      = time.Now()
		entityType = ent.GetTypeName()
		statusCode int
	)
	switch e := any(ent).(type) {
	case *konnectv1alpha2.KonnectGatewayControlPlane:
		err = deleteControlPlane(ctx, sdk.GetControlPlaneSDK(), e)
	case *konnectv1alpha1.KonnectCloudGatewayNetwork:
		err = deleteKonnectNetwork(ctx, sdk.GetCloudGatewaysSDK(), e)
	case *konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration:
		err = deleteKonnectDataPlaneGroupConfiguration(ctx, sdk.GetCloudGatewaysSDK(), e, sdk.GetServer().Region())
	case *konnectv1alpha1.KonnectCloudGatewayTransitGateway:
		err = deleteKonnectTransitGateway(ctx, sdk.GetCloudGatewaysSDK(), e)
	case *konnectv1alpha1.KonnectConfigStore:
		err = deleteKonnectConfigStoreGuarded(ctx, sdk.GetConfigStoresSDK(), sdk.GetConfigStoreSecretsSDK(), e)
	case *aiconfigurationv1alpha1.AIGatewayCustomPolicy:
		err = deleteAIGatewayCustomPolicyGuarded(ctx, sdk.GetAIGatewayCustomPoliciesSDK(), sdk.GetAIGatewayPoliciesSDK(), cl, e)
	case *aiconfigurationv1alpha1.AIGatewayDatastore:
		err = deleteAIGatewayDatastoreGuarded(ctx, sdk.GetAIGatewayDatastoresSDK(), e)
	case *configurationv1alpha1.EventGatewayStaticKey:
		err = deleteEventGatewayStaticKeyGuarded(
			ctx, sdk.GetEventGatewayStaticKeysSDK(), sdk.GetEventGatewayVirtualClustersSDK(), sdk.GetEventGatewayVirtualClusterProducePoliciesSDK(), cl, e,
		)
	case *configurationv1alpha1.EventGatewayTLSTrustBundle:
		err = deleteEventGatewayTLSTrustBundleGuarded(
			ctx, sdk.GetEventGatewayTLSTrustBundlesSDK(), sdk.GetEventGatewayListenersSDK(), sdk.GetEventGatewayListenerPoliciesSDK(), cl, e,
		)
	case *configurationv1alpha1.EventGatewayBackendCluster:
		err = deleteEventGatewayBackendClusterGuarded(ctx, sdk.GetEventGatewayBackendClustersSDK(), cl, e)
	case *configurationv1alpha1.EventGatewaySchemaRegistry:
		err = deleteEventGatewaySchemaRegistryGuarded(
			ctx, sdk.GetEventGatewaySchemaRegistriesSDK(), sdk.GetEventGatewayVirtualClustersSDK(),
			sdk.GetEventGatewayVirtualClusterProducePoliciesSDK(), sdk.GetEventGatewayVirtualClusterConsumePoliciesSDK(), cl, e,
		)
	case *configurationv1alpha1.EventGatewayVirtualCluster:
		err = deleteEventGatewayVirtualClusterGuarded(ctx, sdk.GetEventGatewayVirtualClustersSDK(), cl, e)
	case *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy:
		err = deleteEventGatewayVirtualClusterProducePolicyGuarded(ctx, sdk.GetEventGatewayVirtualClusterProducePoliciesSDK(), cl, e)
	case *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy:
		err = deleteEventGatewayVirtualClusterConsumePolicyGuarded(ctx, sdk.GetEventGatewayVirtualClusterConsumePoliciesSDK(), cl, e)
	case *configurationv1alpha1.KongService:
		err = deleteService(ctx, sdk.GetServicesSDK(), e)
	case *configurationv1alpha1.KongRoute:
		err = deleteRoute(ctx, sdk.GetRoutesSDK(), e)
	case *configurationv1.KongConsumer:
		err = deleteConsumer(ctx, sdk.GetConsumersSDK(), e)
	case *configurationv1beta1.KongConsumerGroup:
		err = deleteConsumerGroup(ctx, sdk.GetConsumerGroupsSDK(), e)
	case *configurationv1alpha1.KongPluginBinding:
		err = deletePlugin(ctx, sdk.GetPluginSDK(), e)
	case *configurationv1alpha1.KongUpstream:
		err = deleteUpstream(ctx, sdk.GetUpstreamsSDK(), e)
	case *configurationv1alpha1.KongCredentialBasicAuth:
		err = deleteKongCredentialBasicAuth(ctx, sdk.GetBasicAuthCredentialsSDK(), e)
	case *configurationv1alpha1.KongCredentialAPIKey:
		err = deleteKongCredentialAPIKey(ctx, sdk.GetAPIKeyCredentialsSDK(), e)
	case *configurationv1alpha1.KongCredentialACL:
		err = deleteKongCredentialACL(ctx, sdk.GetACLCredentialsSDK(), e)
	case *configurationv1alpha1.KongCredentialJWT:
		err = deleteKongCredentialJWT(ctx, sdk.GetJWTCredentialsSDK(), e)
	case *configurationv1alpha1.KongCredentialHMAC:
		err = deleteKongCredentialHMAC(ctx, sdk.GetHMACCredentialsSDK(), e)
	case *configurationv1alpha1.KongCACertificate:
		err = deleteCACertificate(ctx, sdk.GetCACertificatesSDK(), e)
	case *configurationv1alpha1.KongCertificate:
		err = deleteCertificate(ctx, sdk.GetCertificatesSDK(), e)
	case *configurationv1alpha1.KongTarget:
		err = deleteTarget(ctx, sdk.GetTargetsSDK(), e)
	case *configurationv1alpha1.KongVault:
		err = deleteVault(ctx, sdk.GetVaultSDK(), e)
	case *configurationv1alpha1.KongKey:
		err = deleteKey(ctx, sdk.GetKeysSDK(), e)
	case *configurationv1alpha1.KongKeySet:
		err = deleteKeySet(ctx, sdk.GetKeySetsSDK(), e)
	case *configurationv1alpha1.KongSNI:
		err = deleteSNI(ctx, sdk.GetSNIsSDK(), e)
	case *configurationv1alpha1.KongDataPlaneClientCertificate:
		err = DeleteKongDataPlaneClientCertificate(ctx, sdk.GetDataPlaneCertificatesSDK(), e)
	case *configurationv1alpha1.EventGatewayVirtualClusterPolicyChain,
		*configurationv1alpha1.EventGatewayListenerPolicyChain,
		*configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain,
		*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain:
		// Deleting the declaration relinquishes management, not remote configuration.
		break
	case *konnectv1alpha1.MCPServer:
		// MCPServer is mirror-only, so we use Konnect as the source of truth for it.
		break
	// ---------------------------------------------------------------------
	// TODO: add other manually maintained Konnect types here
	default:
		err = DeleteGeneratedOps(ctx, sdk, ent)
	}

	var isMirror bool
	if isMirrorableEntity(ent) {
		isMirror = isMirrorEntity(ent)
	}

	if err != nil {
		if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
			statusCode = errSDK.StatusCode
		} else if errBadRequest, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err); ok {
			statusCode = int(errBadRequest.Status)
		}
		metricRecorder.RecordKonnectEntityOperationFailure(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationDelete,
			entityType,
			time.Since(start),
			failureStatusCode(statusCode, err),
		)
	} else if !isMirror {
		metricRecorder.RecordKonnectEntityOperationSuccess(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationDelete,
			entityType,
			time.Since(start),
		)
	}
	logOpComplete(ctx, start, DeleteOp, ent, err)

	// Clear the instance field from the error to avoid requeueing the resource
	// because of the trace ID in the instance field is different for each request.
	err = ClearInstanceFromError(err)

	return err
}

// isProgrammedForCurrentGeneration reports whether the entity was successfully programmed in Konnect
// for its current generation.
func isProgrammedForCurrentGeneration[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ent TEnt) bool {
	condProgrammed, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, ent)
	return ok &&
		condProgrammed.Status == metav1.ConditionTrue &&
		condProgrammed.Reason == konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed &&
		condProgrammed.ObservedGeneration == ent.GetObjectMeta().GetGeneration()
}

// isParentNotFoundForCurrentState reports whether the last attempt found that the parent
// does not exist in Konnect, for the current generation and parent IDs of the entity.
func isParentNotFoundForCurrentState[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ent TEnt) bool {
	condProgrammed, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, ent)
	return ok &&
		condProgrammed.Status == metav1.ConditionFalse &&
		condProgrammed.Reason == string(kcfgkonnect.KonnectEntitiesParentNotFoundReason) &&
		condProgrammed.ObservedGeneration == ent.GetObjectMeta().GetGeneration() &&
		condProgrammed.Message == NewParentNotFoundInKonnectError(ent, nil).Error()
}

func shouldUpdate[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	ctx context.Context,
	ent TEnt,
	syncPeriod time.Duration,
	now time.Time,
) (bool, ctrl.Result) {
	var (
		condProgrammed, _  = k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, ent)
		timeFromLastUpdate = time.Since(condProgrammed.LastTransitionTime.Time)
	)

	// If the entity is already programmed and the last update was less than
	// the configured sync period, requeue after the remaining time.
	// Do the same if its parent did not exist in Konnect at the last attempt,
	// so that events from other objects do not cause more attempts.
	if (isProgrammedForCurrentGeneration(ent) || isParentNotFoundForCurrentState(ent)) &&
		timeFromLastUpdate <= syncPeriod {
		requeueAfter := syncPeriod - timeFromLastUpdate
		log.Debug(ctrllog.FromContext(ctx),
			"no need for update, requeueing after configured sync period",
			"last_update", condProgrammed.LastTransitionTime.String(),
			"time_from_last_update", timeFromLastUpdate.String(),
			"requeue_after", requeueAfter.String(),
			"requeue_at", now.Add(requeueAfter).String(),
		)
		return false, ctrl.Result{
			RequeueAfter: requeueAfter,
		}
	}

	return true, ctrl.Result{}
}

// syncStatusStater is implemented by entities that persist their internal Konnect synchronization state in status.
type syncStatusStater interface {
	GetSyncStatus() *configurationv1alpha1.SyncStatus
	SetSyncStatus(*configurationv1alpha1.SyncStatus)
}

// SyncResult carries the in-memory sync record produced by a real PUT in Update.
//
// The record is persisted in the entity status by the reconciler together with
// the other status changes. Commit stores it in the in-memory tracker and must
// be called only after the status patch succeeds, so a failed status write
// cannot make the tracker believe an unpersisted state is durable.
type SyncResult struct {
	tracker *ConfigVersionTracker
	uid     types.UID
	record  entitySyncRecord
	ok      bool
}

// Commit stores the record in the in-memory tracker.
func (r *SyncResult) Commit() {
	if r == nil || !r.ok || r.tracker == nil {
		return
	}
	r.tracker.store(r.uid, r.record)
}

// Update updates a Konnect entity.
// It returns an error if the entity does not have a Konnect ID or if the operation fails.
// When tracker is not nil, periodic updates of Kong Gateway entities that are in sync with Konnect are skipped.
// The returned SyncResult, when non-nil, must be committed after the status carrying it is persisted.
func Update[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	ctx context.Context,
	sdk sdkops.SDKWrapper,
	syncPeriod time.Duration,
	cl client.Client,
	metricRecorder metrics.Recorder,
	e TEnt,
	tracker *ConfigVersionTracker,
) (ctrl.Result, *SyncResult, error) {
	now := time.Now()

	update, res := shouldUpdate(ctx, e, syncPeriod, now)
	if !update {
		// Policy chains validate the complete remote set on every reconciliation,
		// including reference and scope watches within the sync period. An
		// unchanged chain returns early without refreshing Programmed or writing
		// status.
		switch any(e).(type) {
		case *configurationv1alpha1.EventGatewayVirtualClusterPolicyChain,
			*configurationv1alpha1.EventGatewayListenerPolicyChain,
			*configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain,
			*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain:
		default:
			return res, nil, nil
		}
	}

	if e.GetKonnectStatus().GetKonnectID() == "" && EntityPersistsKonnectID(e) {
		return ctrl.Result{}, nil, fmt.Errorf(
			"can't update %T %s when it does not have the Konnect ID",
			e, client.ObjectKeyFromObject(e),
		)
	}

	var (
		err        error
		entityType = e.GetTypeName()
		statusCode int
		start      = time.Now()
		g          *syncGuard
	)
	var persisted *configurationv1alpha1.SyncStatus
	if stater, ok := any(e).(syncStatusStater); ok {
		persisted = stater.GetSyncStatus()
	}
	if cpEnt, ok := any(e).(interface{ GetControlPlaneID() string }); ok && tracker != nil {
		g = tracker.guard(
			sdk.GetDPNodesSDK(), e.GetUID(), cpEnt.GetControlPlaneID(), isProgrammedForCurrentGeneration(e), persisted,
		)
		if isSecretBearingSyncEntity(e) {
			g = g.withSecretBearingPayload()
		}
	} else if gatewayID, ok := generatedAIGatewaySyncScope(e); ok && tracker != nil {
		// AI Gateway entities whose generated update skips unchanged periodic
		// updates. Their sync state is persisted in status.sync.
		g = tracker.aiGatewayGuard(
			sdk.GetAIGatewayNodesSDK(), e.GetUID(), gatewayID, isProgrammedForCurrentGeneration(e), persisted,
		)
		if isSecretBearingSyncEntity(e) {
			g = g.withSecretBearingPayload()
		}
	} else if gatewayID, ok := generatedEventGatewaySyncScope(e); ok && tracker != nil {
		// Event Gateway entities whose generated update skips unchanged
		// periodic updates. Their sync state is persisted in status.sync.
		g = tracker.eventGatewayGuard(
			sdk.GetEventGatewaysSDK(), e.GetUID(), gatewayID, isProgrammedForCurrentGeneration(e), persisted,
		)
		if isSecretBearingSyncEntity(e) {
			g = g.withSecretBearingPayload()
		}
	}
	switch ent := any(e).(type) {
	case *konnectv1alpha2.KonnectGatewayControlPlane:
		// if the ControlPlane is of type origin, enforce the spec on Konnect.
		if *ent.Spec.Source == commonv1alpha1.EntitySourceOrigin {
			err = updateControlPlane(ctx, sdk.GetControlPlaneSDK(), sdk.GetControlPlaneGroupSDK(), cl, ent)
		}
	case *konnectv1alpha1.KonnectCloudGatewayNetwork:
		err = updateKonnectNetwork(ctx, sdk.GetCloudGatewaysSDK(), ent)
	case *konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration:
		err = updateKonnectDataPlaneGroupConfiguration(ctx, sdk.GetCloudGatewaysSDK(), cl, ent, sdk.GetServer())
	case *konnectv1alpha1.KonnectCloudGatewayTransitGateway:
		err = updateKonnectTransitGateway(ctx, sdk.GetCloudGatewaysSDK(), ent)
	case *configurationv1alpha1.KongService:
		err = updateService(ctx, sdk.GetServicesSDK(), g, ent)
	case *configurationv1alpha1.KongRoute:
		err = updateRoute(ctx, sdk.GetRoutesSDK(), g, ent)
	case *configurationv1.KongConsumer:
		err = updateConsumer(ctx, sdk.GetConsumersSDK(), sdk.GetConsumerGroupsSDK(), cl, g, ent)
	case *configurationv1beta1.KongConsumerGroup:
		err = updateConsumerGroup(ctx, sdk.GetConsumerGroupsSDK(), g, ent)
	case *configurationv1alpha1.KongPluginBinding:
		err = updatePlugin(ctx, sdk.GetPluginSDK(), cl, g, ent)
	case *configurationv1alpha1.KongUpstream:
		err = updateUpstream(ctx, sdk.GetUpstreamsSDK(), g, ent)
	case *configurationv1alpha1.KongCredentialBasicAuth:
		err = updateKongCredentialBasicAuth(ctx, sdk.GetBasicAuthCredentialsSDK(), g, ent)
	case *configurationv1alpha1.KongCredentialAPIKey:
		err = updateKongCredentialAPIKey(ctx, sdk.GetAPIKeyCredentialsSDK(), g, ent)
	case *configurationv1alpha1.KongCredentialACL:
		err = updateKongCredentialACL(ctx, sdk.GetACLCredentialsSDK(), g, ent)
	case *configurationv1alpha1.KongCredentialJWT:
		err = updateKongCredentialJWT(ctx, sdk.GetJWTCredentialsSDK(), g, ent)
	case *configurationv1alpha1.KongCredentialHMAC:
		err = updateKongCredentialHMAC(ctx, sdk.GetHMACCredentialsSDK(), g, ent)
	case *configurationv1alpha1.KongCACertificate:
		err = updateCACertificate(ctx, cl, sdk.GetCACertificatesSDK(), g, ent)
	case *configurationv1alpha1.KongCertificate:
		err = updateCertificate(ctx, cl, sdk.GetCertificatesSDK(), g, ent)
	case *configurationv1alpha1.KongTarget:
		err = updateTarget(ctx, sdk.GetTargetsSDK(), g, ent)
	case *configurationv1alpha1.KongVault:
		err = updateVault(ctx, cl, sdk.GetVaultSDK(), g, ent)
	case *configurationv1alpha1.KongKey:
		err = updateKey(ctx, sdk.GetKeysSDK(), g, ent)
	case *configurationv1alpha1.KongKeySet:
		err = updateKeySet(ctx, sdk.GetKeySetsSDK(), g, ent)
	case *configurationv1alpha1.KongSNI:
		err = updateSNI(ctx, sdk.GetSNIsSDK(), g, ent)
	case *configurationv1alpha1.KongDataPlaneClientCertificate:
		err = nil // DataPlaneCertificates are immutable.
	case *aiconfigurationv1alpha1.AIGatewayConsumerCredential:
		err = nil // AIGatewayConsumerCredentials are immutable.
	case *konnectv1alpha1.KonnectEventGateway:
		err = sendChecked(ctx, cl, ent, checkAll[*konnectv1alpha1.KonnectEventGateway](),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
	case *configurationv1alpha1.EventGatewayStaticKey:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewayStaticKey]),
			func() error { return updateEventGatewayStaticKey(ctx, cl, sdk.GetEventGatewayStaticKeysSDK(), ent) })
	case *configurationv1alpha1.EventGatewayVirtualClusterPolicyChain:
		var applied bool
		applied, err = applyEventGatewayVirtualClusterPolicyChain(ctx, cl, sdk.GetEventGatewayVirtualClusterPoliciesSDK(), ent, UpdateOp)
		if err == nil && !applied {
			return policyChainUnchanged(ent, res, syncPeriod)
		}
	case *configurationv1alpha1.EventGatewayListenerPolicyChain:
		var applied bool
		applied, err = applyEventGatewayListenerPolicyChain(ctx, cl, sdk.GetEventGatewayListenerPoliciesSDK(), ent, UpdateOp)
		if err == nil && !applied {
			return policyChainUnchanged(ent, res, syncPeriod)
		}
	case *configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain:
		var applied bool
		applied, err = applyEventGatewayVirtualClusterProducePolicyChain(ctx, cl, sdk.GetEventGatewayVirtualClusterProducePoliciesSDK(), ent, UpdateOp)
		if err == nil && !applied {
			return policyChainUnchanged(ent, res, syncPeriod)
		}
	case *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain:
		var applied bool
		applied, err = applyEventGatewayVirtualClusterConsumePolicyChain(ctx, cl, sdk.GetEventGatewayVirtualClusterConsumePoliciesSDK(), ent, UpdateOp)
		if err == nil && !applied {
			return policyChainUnchanged(ent, res, syncPeriod)
		}
	case *konnectv1alpha1.MCPServer:
		// MCPServer is mirror-only, so we use Konnect as the source of truth for it.
		break

	case *configurationv1alpha1.EventGatewayBackendCluster:
		err = withAnonymousRuleLock(ent.GetKonnectID(), func() error {
			return sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayBackendCluster, checkEventGatewayName[*configurationv1alpha1.EventGatewayBackendCluster]),
				func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
		})
	case *configurationv1alpha1.EventGatewayVirtualCluster:
		err = withAnonymousRuleLock(ent.GetEventGatewayBackendClusterID(), func() error {
			return sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayVirtualCluster, checkEventGatewayVirtualClusterDNSLabel, checkEventGatewayName[*configurationv1alpha1.EventGatewayVirtualCluster]),
				func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
		})
	case *configurationv1alpha1.EventGatewayVirtualClusterPolicy:
		err = sendChecked(ctx, cl, ent, checkAll(checkEventGatewayVirtualClusterPolicy, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayVirtualClusterPolicy])),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
	case *configurationv1alpha1.EventGatewayVirtualClusterProducePolicy:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayVirtualClusterProducePolicy]),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
	case *configurationv1alpha1.EventGatewayTLSTrustBundle:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewayTLSTrustBundle]),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
	case *configurationv1alpha1.EventGatewaySchemaRegistry:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewaySchemaRegistry]),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
	case *configurationv1alpha1.EventGatewayListener:
		// Its ports and addresses can't change once in Konnect: only its name
		// is checked.
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayName[*configurationv1alpha1.EventGatewayListener]),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
	case *configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy:
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicy]),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })
	case *configurationv1alpha1.EventGatewayListenerPolicy:
		// How it forwards can't change once in Konnect: only its name is checked.
		err = sendChecked(ctx, cl, ent, withReader(sdkReader{sdk}, checkEventGatewayPolicyName[*configurationv1alpha1.EventGatewayListenerPolicy]),
			func() error { return UpdateGeneratedOps(ctx, sdk, cl, g, e) })

	// ---------------------------------------------------------------------
	// TODO: add other manually maintained Konnect types here
	default:
		err = UpdateGeneratedOps(ctx, sdk, cl, g, e)
	}

	// Persist the sync state produced by a real PUT, or by a verification of
	// hashes persisted with the previous sync hash key, together with the rest of
	// the status. The caller commits the in-memory record only after the status
	// patch that carries it succeeds.
	var syncResult *SyncResult
	if err == nil && g.pendingStatusWrite() {
		if stater, ok := any(e).(syncStatusStater); ok {
			// A nil status clears hashes that must not be persisted, for
			// example of a secret-bearing entity without a sync hash key.
			stater.SetSyncStatus(g.pendingStatus())
		}
		if record, ok := g.pendingRecord(); ok {
			syncResult = &SyncResult{tracker: tracker, uid: e.GetUID(), record: record, ok: true}
		}
	}

	// Leave the Programmed condition untouched so that it keeps the time of the
	// last update sent to Konnect. A verification that rewrote the sync hashes
	// still returns its record to be committed after the status patch.
	if err == nil && g.notSent() {
		return ctrl.Result{RequeueAfter: syncPeriod}, syncResult, nil
	}

	errSDK, isSDKErr := errors.AsType[*sdkkonnecterrs.SDKError](err)
	errRelationsFailed, isRelationsFailed := errors.AsType[KonnectEntityCreatedButRelationsFailedError](err)
	errParentNotFound, isParentNotFound := errors.AsType[ParentNotFoundInKonnectError](err)

	switch {
	case IsNotSent(err):
		SetKonnectEntityProgrammedConditionFalse(e, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, err)
	case isCheckFailed(err):
		// Nothing was sent, but the check failed, e.g. reading Konnect with
		// an expired token: told as an update sent would tell it, and retried.
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToUpdateReason, err)
	case isParentNotFound:
		if isSDKErr {
			statusCode = errSDK.StatusCode
		}
		SetKonnectEntityProgrammedConditionParentNotFound(e, errParentNotFound)
	case isSDKErr:
		statusCode = errSDK.StatusCode
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToUpdateReason, errSDK)
	case isRelationsFailed:
		e.SetKonnectID(errRelationsFailed.KonnectID)
		SetKonnectEntityProgrammedConditionFalse(e, errRelationsFailed.Reason, err)
	case err != nil:
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToUpdateReason, err)
	default:
		SetKonnectEntityProgrammedConditionTrue(e)
	}

	var isMirror bool
	// For mirrorable entities, we need to check if the source type is mirror
	// and set the mirrored condition accordingly.
	if isMirrorableEntity(e) {
		isMirror = isMirrorEntity(e)
		if isMirror {
			if err == nil {
				SetKonnectEntityMirroredConditionTrue(e)
			} else {
				SetKonnectEntityMirroredConditionFalse(e, err)
			}
		}
	}

	logOpComplete(ctx, start, UpdateOp, e, err)

	switch {
	case IsNotSent(err), isCheckFailed(err):
		// Not sent: no update to record.
	case err != nil:
		metricRecorder.RecordKonnectEntityOperationFailure(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationUpdate,
			entityType,
			time.Since(start),
			failureStatusCode(statusCode, err),
		)
	case !isMirror:
		metricRecorder.RecordKonnectEntityOperationSuccess(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationUpdate,
			entityType,
			time.Since(start),
		)
	}

	switch any(e).(type) {
	case *configurationv1alpha1.EventGatewayVirtualClusterPolicyChain,
		*configurationv1alpha1.EventGatewayListenerPolicyChain,
		*configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain,
		*configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain:
		return ctrl.Result{}, nil, policyChainOperationError(err)
	}
	logger := loggerForEntity(ctx, e, UpdateOp)
	err = IgnoreUnrecoverableAPIErr(err, logger)
	err = IgnoreAlreadyHandledErr(err, logger)

	return ctrl.Result{}, syncResult, err
}

// policyChainUnchanged handles a policy chain whose complete remote order already
// matches the desired one. A GET-only check must not refresh Programmed and
// trigger a watch loop, so the condition is rewritten only when it is missing or
// stale. The next check is scheduled one sync period later, even when the
// condition timestamp is older than the period.
func policyChainUnchanged(
	ent entityType,
	res ctrl.Result,
	syncPeriod time.Duration,
) (ctrl.Result, *SyncResult, error) {
	condition, ok := k8sutils.GetCondition(konnectv1alpha1.KonnectEntityProgrammedConditionType, ent)
	if !ok || condition.Status != metav1.ConditionTrue ||
		condition.Reason != konnectv1alpha1.KonnectEntityProgrammedReasonProgrammed ||
		condition.ObservedGeneration != ent.GetGeneration() {
		SetKonnectEntityProgrammedConditionTrue(ent)
	}
	if res.IsZero() {
		res.RequeueAfter = syncPeriod
	}
	return res, nil, nil
}

// Adopt adopts an exiting entity in Konnect and take over the management of the entity.
func Adopt[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	ctx context.Context,
	sdk sdkops.SDKWrapper,
	syncPeriod time.Duration,
	cl client.Client,
	metricRecorder metrics.Recorder,
	e TEnt,
	adoptOptions commonv1alpha1.AdoptOptions,
) (ctrl.Result, error) {

	var (
		err        error
		entityType = e.GetTypeName()
		statusCode int
		start      = time.Now()
	)

	switch ent := any(e).(type) {
	case *configurationv1alpha1.KongService:
		err = adoptService(ctx, sdk.GetServicesSDK(), ent)
	case *configurationv1.KongConsumer:
		err = adoptConsumer(ctx, sdk.GetConsumersSDK(), sdk.GetConsumerGroupsSDK(), cl, ent, adoptOptions)
	case *configurationv1beta1.KongConsumerGroup:
		err = adoptConsumerGroup(ctx, sdk.GetConsumerGroupsSDK(), ent, adoptOptions)
	case *konnectv1alpha1.KonnectCloudGatewayNetwork:
		err = adoptKonnectCloudGatewayNetwork(ctx, sdk.GetCloudGatewaysSDK(), ent, adoptOptions)
	case *konnectv1alpha1.KonnectCloudGatewayDataPlaneGroupConfiguration:
		err = adoptKonnectDataPlaneGroupConfiguration(ctx, sdk.GetCloudGatewaysSDK(), cl, ent, adoptOptions)
	case *konnectv1alpha1.KonnectCloudGatewayTransitGateway:
		err = adoptKonnectTransitGateway(ctx, sdk.GetCloudGatewaysSDK(), ent, adoptOptions)
	case *configurationv1alpha1.KongRoute:
		err = adoptRoute(ctx, sdk.GetRoutesSDK(), ent)
	case *configurationv1alpha1.KongUpstream:
		err = adoptUpstream(ctx, sdk.GetUpstreamsSDK(), ent)
	case *configurationv1alpha1.KongTarget:
		err = adoptTarget(ctx, sdk.GetTargetsSDK(), ent)
	case *configurationv1alpha1.KongCertificate:
		err = adoptCertificate(ctx, cl, sdk.GetCertificatesSDK(), ent)
	case *configurationv1alpha1.KongCACertificate:
		err = adoptCACertificate(ctx, cl, sdk.GetCACertificatesSDK(), ent)
	case *configurationv1alpha1.KongSNI:
		err = adoptSNI(ctx, sdk.GetSNIsSDK(), ent)
	case *configurationv1alpha1.KongVault:
		err = adoptVault(ctx, cl, sdk.GetVaultSDK(), ent)
	case *configurationv1alpha1.KongKey:
		err = adoptKey(ctx, sdk.GetKeysSDK(), ent)
	case *configurationv1alpha1.KongKeySet:
		err = adoptKeySet(ctx, sdk.GetKeySetsSDK(), ent)
	case *configurationv1alpha1.KongPluginBinding:
		err = adoptPluginBinding(ctx, sdk.GetPluginSDK(), cl, ent)
	case *configurationv1alpha1.KongCredentialAPIKey:
		err = adoptKongCredentialAPIKey(ctx, sdk.GetAPIKeyCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialBasicAuth:
		err = adoptKongCredentialBasicAuth(ctx, sdk.GetBasicAuthCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialACL:
		err = adoptKongCredentialACL(ctx, sdk.GetACLCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialJWT:
		err = adoptKongCredentialJWT(ctx, sdk.GetJWTCredentialsSDK(), ent)
	case *configurationv1alpha1.KongCredentialHMAC:
		err = adoptKongCredentialHMAC(ctx, sdk.GetHMACCredentialsSDK(), ent)
	case *configurationv1alpha1.KongDataPlaneClientCertificate:
		err = adoptKongDataPlaneCertificate(ctx, sdk.GetDataPlaneCertificatesSDK(), ent)
	case *konnectv1alpha1.Portal:
		// TODO: implement Portal adoption
		err = fmt.Errorf("Portal adopt operation not yet implemented")
	// TODO: implement adoption for other types.
	default:
		return ctrl.Result{}, fmt.Errorf("unsupported entity type %T", ent)
	}

	// Set "Adopted" and "Programmed" conditions of the object based on errors returned in the adopt operation.
	errFetch, isFetchErr := errors.AsType[KonnectEntityAdoptionFetchError](err)
	errUIDConflict, isUIDConflict := errors.AsType[KonnectEntityAdoptionUIDTagConflictError](err)
	errNotMatch, isNotMatch := errors.AsType[KonnectEntityAdoptionNotMatchError](err)
	errSDK, isSDKErr := errors.AsType[*sdkkonnecterrs.SDKError](err)

	switch {
	// If the adoption process failed to fetch the entity, we use the "FetchFailed" reason in the "adopted" condition.
	case isFetchErr:
		if errSDKInner, ok := errors.AsType[*sdkkonnecterrs.SDKError](errFetch.Err); ok {
			statusCode = errSDKInner.StatusCode
		}
		SetKonnectEntityAdoptedConditionFalse(e, konnectv1alpha1.KonnectEntityAdoptedReasonFetchFailed, err)
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToAdoptReason, err)
	case isUIDConflict:
		SetKonnectEntityAdoptedConditionFalse(e, konnectv1alpha1.KonnectEntityAdoptedReasonUIDConflict, errUIDConflict)
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToAdoptReason, errUIDConflict)
	case isNotMatch:
		SetKonnectEntityAdoptedConditionFalse(e, konnectv1alpha1.KonnectEntityAdoptedReasonNotMatch, errNotMatch)
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToAdoptReason, errNotMatch)
	case isSDKErr:
		statusCode = errSDK.StatusCode
		SetKonnectEntityAdoptedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToAdoptReason, errSDK)
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToAdoptReason, errSDK)
	case err != nil:
		SetKonnectEntityAdoptedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToAdoptReason, err)
		SetKonnectEntityProgrammedConditionFalse(e, kcfgkonnect.KonnectEntitiesFailedToAdoptReason, err)
	default:
		SetKonnectEntityAdoptedConditionTrue(e)
		SetKonnectEntityProgrammedConditionTrue(e)
	}

	if err != nil {
		metricRecorder.RecordKonnectEntityOperationFailure(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationAdopt,
			entityType,
			time.Since(start),
			failureStatusCode(statusCode, err),
		)
	} else {
		metricRecorder.RecordKonnectEntityOperationSuccess(
			sdk.GetServerURL(),
			metrics.KonnectEntityOperationAdopt,
			entityType,
			time.Since(start),
		)
	}

	logOpComplete(ctx, start, AdoptOp, e, err)
	return ctrl.Result{}, IgnoreUnrecoverableAPIErr(err, loggerForEntity(ctx, e, AdoptOp))
}

func loggerForEntity[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ctx context.Context, e TEnt, op Op) logr.Logger {
	keysAndValues := []any{
		"op", op,
		"namespacedName", e.GetNamespace() + "/" + e.GetName(),
	}

	// Only add the Konnect ID if it exists and it's a create operation.
	// Otherwise the Konnect ID is already set in the logger.
	if id := e.GetKonnectStatus().GetKonnectID(); id != "" && op == CreateOp {
		keysAndValues = append(keysAndValues, "konnect_id", id)
	}
	return ctrllog.FromContext(ctx).WithValues(keysAndValues...)
}

func logOpComplete[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ctx context.Context, start time.Time, op Op, e TEnt, err error) {
	// if the entity is a Mirror, don't log the konnect operation,
	// as no operation occurred.
	if isMirrorableEntity(e) {
		if isMirrorEntity(e) {
			return
		}
	}

	if crossnamespace.IsReferenceNotGranted(err) {
		// Don't log errors due to missing KongReferenceGrant,
		// as they are expected until the user creates the required resource.
		return
	}

	if IsNotSent(err) || isCheckFailed(err) {
		// No create took place: Programmed tells why, and a failed check
		// is returned, and logged, as an error.
		return
	}

	logger := loggerForEntity(ctx, e, op).
		WithValues("duration", time.Since(start).String())

	if err != nil {
		// NOTE: We don't want to print stack trace information here so skip 99 frames
		// just in case.
		logger.WithCallDepth(99).Error(errorWithTraceID(err), "operation in Konnect API failed")
		return
	}
	logger.Info("operation in Konnect API complete")
}

// wrapErrIfKonnectOpFailed checks the response from the Konnect API and returns a uniform
// error for all Konnect entities if the operation failed.
func wrapErrIfKonnectOpFailed[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](err error, op Op, e TEnt) error {
	if err != nil {
		if errBadRequest, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err); ok {
			errBadRequest.Instance = ""
			err = errBadRequest
		}

		entityTypeName := constraints.EntityTypeName[T]()
		if e == nil {
			return fmt.Errorf("failed to %s %s: %w",
				op, entityTypeName, err,
			)
		}
		return KonnectOperationFailedError{
			Op:         op,
			EntityType: entityTypeName,
			EntityKey:  client.ObjectKeyFromObject(e).String(),
			Err:        err,
		}
	}
	return nil
}

func logEntityNotFoundRecreating[
	T constraints.SupportedKonnectEntityType,
](ctx context.Context, _ *T, id string) {
	ctrllog.FromContext(ctx).
		Info(
			"entity not found in Konnect, trying to recreate",
			"type", constraints.EntityTypeName[T](),
			"id", id,
		)
}

// sliceToEntityWithIDPtrSlice converts a slice of entities to a slice of entityWithIDPtr.
func sliceToEntityWithIDPtrSlice[
	T any,
	TPtr interface {
		*T
		GetID() *string
	},
](
	slice []T,
) []TPtr {
	result := make([]TPtr, 0, len(slice))
	for _, item := range slice {
		result = append(result, TPtr(&item))
	}
	return result
}

// sliceToEntityWithIDSlice converts a slice of entities to a slice of entityWithID.
func sliceToEntityWithIDSlice[
	T any,
	TPtr interface {
		*T
		GetID() string
	},
](
	slice []T,
) []TPtr {
	result := make([]TPtr, 0, len(slice))
	for _, item := range slice {
		result = append(result, TPtr(&item))
	}
	return result
}

// extractedEntityID represents the ID of an entity.
// The type is defined to satisfy the interface in the parameter of getMatchingEntryFromListResponseData.
// Some types of responses do not provide a GetID in sdk-konnect-go
// so we need to extract the ID and return this type for getMatchingEntryFromListResponseData.
type extractedEntityID string

// GetID returns the extracted ID. Implements the interface in the parameter of getMatchingEntryFromListResponseData.
func (e extractedEntityID) GetID() string {
	return string(e)
}

// getMatchingEntryFromListResponseData returns the ID of the first entry in the list response data.
// It returns an error if no entry with a non-empty ID was found.
// It is used in conjunction with the list operation to get the ID of the entity that matches the UID
// hence no filtering is done here because it is assumed that the provided list response data is already filtered.
func getMatchingEntryFromListResponseData[
	T interface {
		GetID() IDType
	},
	IDType string | *string,
](
	data []T,
	entity entity,
) (string, error) {
	var id string
	for _, entry := range data {
		entryID := entry.GetID()
		switch entryID := any(entryID).(type) {
		case string:
			if entryID != "" {
				id = entryID
				break
			}
		case *string:
			if entryID != nil && *entryID != "" {
				id = *entryID
				break
			}
		}
	}

	if id == "" {
		return "", EntityWithMatchingUIDNotFoundError{
			Entity: entity,
		}
	}

	return id, nil
}

// ClearInstanceFromError clears the instance field from the error.
// This is needed because the instance field contains the trace ID which changes
// with each request and makes the reconciliation loop requeue the resource
// instead of performing the backoff. The text of an error that wraps the SDK
// error stays in front of the cleared message.
func ClearInstanceFromError(err error) error {
	// Some delete operations wrap the typed SDK error in a richer error that
	// carries extra context for the reconciler (a DeletionBlockedError such as
	// KonnectConfigStoreNotEmptyError, AIGatewayCustomPolicyInUseError,
	// AIGatewayDatastoreInUseError, EventGatewayTLSTrustBundleInUseError or
	// EventGatewayStaticKeyInUseError describes what blocks the deletion). Keep such wrappers intact so
	// reconcilers can act on them; the instance field of the underlying typed
	// error is still cleared in place. This check must stay ahead of clearInstance,
	// which unwraps and would otherwise silently drop the wrapper.
	if _, ok := errors.AsType[DeletionBlockedError](err); ok {
		if errBadRequest, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err); ok {
			errBadRequest.Instance = ""
		}
		return err
	}

	return clearInstance(err)
}

// clearInstance does the work of ClearInstanceFromError, for an error that is not a
// DeletionBlockedError. It does not change err: it clears a copy. It keeps the text
// of the wrapper around the SDK error.
func clearInstance(err error) error {
	// A 429 has no stable text. Its trace ID, detail and body differ on each response.
	// A message that changes on each attempt makes the status update start a new
	// reconcile at once, so the operator retries without waiting for Retry-After.
	// Clear a copy of the error. It keeps its type and raw response, so the
	// caller can still read the Retry-After header from it.
	if errRateLimited, ok := errors.AsType[*sdkkonnecterrs.RateLimited](err); ok {
		c := *errRateLimited
		c.Instance, c.Detail = nil, nil
		return keepWrapperText(err, errRateLimited, &c)
	}

	if errTooManyRequests, ok := errors.AsType[*sdkkonnecterrs.TooManyRequestsError](err); ok {
		c := *errTooManyRequests
		c.Instance, c.Detail = "", ""
		return keepWrapperText(err, errTooManyRequests, &c)
	}

	if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok && errSDK.StatusCode == http.StatusTooManyRequests {
		c := *errSDK
		c.Body = ""
		return keepWrapperText(err, errSDK, &c)
	}

	if errBadRequest, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err); ok {
		c := *errBadRequest
		c.Instance = ""
		return keepWrapperText(err, errBadRequest, &c)
	}

	if errConflict, ok := errors.AsType[*sdkkonnecterrs.ConflictError](err); ok {
		c := *errConflict
		c.Instance = ""
		return keepWrapperText(err, errConflict, &c)
	}

	if errNotFound, ok := errors.AsType[*sdkkonnecterrs.NotFoundError](err); ok {
		c := *errNotFound
		c.Instance = ""
		return keepWrapperText(err, errNotFound, &c)
	}

	// Clear a copy of the other typed errors that carry a trace ID, so the logs
	// keep it. Without this, the message of each of them differs on each attempt.
	if errUnauthorized, ok := errors.AsType[*sdkkonnecterrs.UnauthorizedError](err); ok {
		c := *errUnauthorized
		c.Instance = ""
		return keepWrapperText(err, errUnauthorized, &c)
	}

	if errForbidden, ok := errors.AsType[*sdkkonnecterrs.ForbiddenError](err); ok {
		c := *errForbidden
		c.Instance = ""
		return keepWrapperText(err, errForbidden, &c)
	}

	if errGone, ok := errors.AsType[*sdkkonnecterrs.GoneError](err); ok {
		c := *errGone
		c.Instance = ""
		return keepWrapperText(err, errGone, &c)
	}

	if errPreconditionFailed, ok := errors.AsType[*sdkkonnecterrs.PreconditionFailed](err); ok {
		c := *errPreconditionFailed
		c.Instance = nil
		return keepWrapperText(err, errPreconditionFailed, &c)
	}

	if errUnsupportedMediaType, ok := errors.AsType[*sdkkonnecterrs.UnsupportedMediaTypeError](err); ok {
		c := *errUnsupportedMediaType
		c.Instance = ""
		return keepWrapperText(err, errUnsupportedMediaType, &c)
	}

	if errNotImplemented, ok := errors.AsType[*sdkkonnecterrs.NotImplementedError](err); ok {
		c := *errNotImplemented
		c.Instance = ""
		return keepWrapperText(err, errNotImplemented, &c)
	}

	if errSlugConflict, ok := errors.AsType[*sdkkonnecterrs.APISlugConflict](err); ok {
		c := *errSlugConflict
		c.Instance = ""
		return keepWrapperText(err, errSlugConflict, &c)
	}

	// 5xx: clear a copy so logs and the returned error keep the trace ID.
	if errInternal, ok := errors.AsType[*sdkkonnecterrs.InternalError](err); ok {
		c := *errInternal
		c.Instance = ""
		return keepWrapperText(err, errInternal, &c)
	}

	if errInternalServer, ok := errors.AsType[*sdkkonnecterrs.InternalServerError](err); ok {
		c := *errInternalServer
		c.Instance = ""
		return keepWrapperText(err, errInternalServer, &c)
	}

	if errServiceUnavailable, ok := errors.AsType[*sdkkonnecterrs.ServiceUnavailable](err); ok {
		c := *errServiceUnavailable
		c.Instance = ""
		return keepWrapperText(err, errServiceUnavailable, &c)
	}

	if errNotAvailable, ok := errors.AsType[*sdkkonnecterrs.NotAvailableError](err); ok {
		c := *errNotAvailable
		c.Instance = ""
		return keepWrapperText(err, errNotAvailable, &c)
	}

	// The SDK returns a generic SDKError for status codes that the API spec does
	// not declare (e.g. 404 on some AI Gateway creates). Its body is the raw
	// problem+json with the per-request instance.
	if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
		c := *errSDK
		if errSDK.StatusCode >= http.StatusInternalServerError {
			// Generic 5xx body may carry per-request IDs (e.g. Kong's request_id).
			c.Body = ""
		} else {
			// Keep the 4xx details, as they tell the user what to fix.
			c.Body = clearPerRequestIDsFromBody(errSDK.Body)
		}
		return keepWrapperText(err, errSDK, &c)
	}

	return err
}

// keepWrapperText returns cleared with the text of err in front of the inner error.
// For example, "failed to create X: <inner>" stays in front of the cleared error.
// [errors.AsType] still finds the cleared error in the chain of the result.
func keepWrapperText(err, inner, cleared error) error {
	// A wrapper that holds more than one error keeps the text of an error that
	// this clear does not touch. That text can carry a per-request trace ID.
	for e := err; e != nil; e = errors.Unwrap(e) {
		if _, multi := e.(interface{ Unwrap() []error }); multi {
			return cleared
		}
	}

	prefix, found := strings.CutSuffix(err.Error(), inner.Error())
	if !found || prefix == "" {
		return cleared
	}

	return fmt.Errorf("%s%w", prefix, cleared)
}

// perRequestIDBodyFields are the error body fields whose values change with each request.
var perRequestIDBodyFields = []string{"instance", "request_id"}

// clearPerRequestIDsFromBody sets perRequestIDBodyFields to "" in a JSON object body.
// It returns the body unchanged if it is not a JSON object.
func clearPerRequestIDsFromBody(body string) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		return body
	}
	var changed bool
	for _, f := range perRequestIDBodyFields {
		if _, ok := fields[f]; ok {
			fields[f] = json.RawMessage(`""`)
			changed = true
		}
	}
	if !changed {
		return body
	}
	// Do not escape HTML, so that the details read as Konnect sent them.
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(fields); err != nil {
		return body
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// MirrorableEntity is implemented by generated Konnect CRD types that opted into
// Origin/Mirror source support via the crd-from-oas source.supportsMirror config.
// It lets isMirrorableEntity/isMirrorEntity recognize those types generically,
// without a per-type switch case. Hand-written mirror types
// (KonnectGatewayControlPlane, MCPServer) keep their explicit switch cases and do
// NOT implement this interface.
type MirrorableEntity interface {
	GetSource() *commonv1alpha1.EntitySource
	GetMirror() *konnectv1alpha2.MirrorSpec
}

// isMirrorableViaInterface reports whether v implements MirrorableEntity.
func isMirrorableViaInterface(v any) bool {
	_, ok := v.(MirrorableEntity)
	return ok
}

// isMirrorEntityViaInterface reports whether v implements MirrorableEntity and its
// source is Mirror.
func isMirrorEntityViaInterface(v any) bool {
	m, ok := v.(MirrorableEntity)
	if !ok {
		return false
	}
	return m.GetSource() != nil && *m.GetSource() == commonv1alpha1.EntitySourceMirror
}

// isMirrorableEntity checks if the entity is mirrorable.
// This is used to determine if the entity can be mirrored to Konnect.
func isMirrorableEntity[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ent TEnt) bool {
	switch any(ent).(type) {
	case *konnectv1alpha2.KonnectGatewayControlPlane:
		return true
	case *konnectv1alpha1.MCPServer:
		return true
	default:
		return isMirrorableViaInterface(any(ent))
	}
}

// isMirrorEntity checks if the entity is a mirror entity.
// This is used to determine if the entity is a mirror of a Konnect entity.
func isMirrorEntity[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ent TEnt) bool {
	switch cp := any(ent).(type) {
	case *konnectv1alpha2.KonnectGatewayControlPlane:
		return cp.Spec.Source != nil && *cp.Spec.Source == commonv1alpha1.EntitySourceMirror
	case *konnectv1alpha1.MCPServer:
		// MCPServer is mirror-only
		return cp.Spec.Source == nil || *cp.Spec.Source == commonv1alpha1.EntitySourceMirror
	default:
		return isMirrorEntityViaInterface(any(ent))
	}
}

// findUIDTag finds tags annotating the k8s UID.
func findUIDTag(tags []string) (string, bool) {
	return lo.Find(tags, func(s string) bool {
		return strings.HasPrefix(s, "k8s-uid:")
	})
}

// extractUIDFromTag extracts the k8s UID from the tag.
func extractUIDFromTag(tag string) string {
	return strings.TrimPrefix(tag, "k8s-uid:")
}

// equalWithDefault compares two values from the pointers and falls back to
// the given default value if the pointer is nil or the value is the zero value for the given type.
func equalWithDefault[T comparable](
	a *T, b *T, defaultValue T,
) bool {
	var aVal, bVal T
	if a == nil || lo.IsEmpty(*a) {
		aVal = defaultValue
	} else {
		aVal = *a
	}
	if b == nil || lo.IsEmpty(*b) {
		bVal = defaultValue
	} else {
		bVal = *b
	}
	return aVal == bVal
}
