package ops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	sdkkonnectgo "github.com/Kong/sdk-konnect-go"
	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/samber/lo"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	kcfgkonnect "github.com/kong/kong-operator/v2/api/konnect"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	k8sutils "github.com/kong/kong-operator/v2/pkg/utils/kubernetes"
)

func createConsumer(
	ctx context.Context,
	sdk sdkkonnectgo.ConsumersSDK,
	cgSDK sdkkonnectgo.ConsumerGroupsSDK,
	cl client.Client,
	consumer *configurationv1.KongConsumer,
) error {
	cpID := consumer.GetControlPlaneID()
	workspace := consumer.GetWorkspace()
	if cpID == "" {
		return CantPerformOperationWithoutControlPlaneIDError{Entity: consumer, Op: CreateOp}
	}

	resp, err := sdk.CreateConsumer(ctx, sdkkonnectops.CreateConsumerRequest{
		ControlPlaneID: cpID,
		Workspace:      workspace,
		Consumer:       kongConsumerToSDKConsumerInput(consumer),
	})

	if errWrap := wrapErrIfKonnectOpFailed(err, CreateOp, consumer); errWrap != nil {
		return errWrap
	}

	if resp == nil || resp.Consumer == nil || resp.Consumer.ID == nil || *resp.Consumer.ID == "" {
		return fmt.Errorf("failed creating %s: %w", consumer.GetTypeName(), ErrNilResponse)
	}

	// Set the Konnect ID in the status to keep it even if ConsumerGroup assignments fail.
	id := *resp.Consumer.ID
	consumer.SetKonnectID(id)

	if err = handleConsumerGroupAssignments(ctx, consumer, cl, sdk, cgSDK, cpID); err != nil {
		return KonnectEntityCreatedButRelationsFailedError{
			KonnectID: id,
			Reason:    kcfgkonnect.FailedToAttachConsumerToConsumerGroupReason,
			Err:       err,
		}
	}

	return nil
}

// updateConsumer updates a KongConsumer in Konnect.
// The KongConsumer is assumed to have a Konnect ID set in status.
// It returns an error if the KongConsumer does not have a ControlPlaneRef.
func updateConsumer(
	ctx context.Context,
	sdk sdkkonnectgo.ConsumersSDK,
	cgSDK sdkkonnectgo.ConsumerGroupsSDK,
	cl client.Client,
	g *syncGuard,
	consumer *configurationv1.KongConsumer,
) error {
	cpID := consumer.GetControlPlaneID()
	workspace := consumer.GetWorkspace()
	if cpID == "" {
		return CantPerformOperationWithoutControlPlaneIDError{Entity: consumer, Op: UpdateOp}
	}
	id := consumer.GetKonnectStatus().GetKonnectID()

	req := sdkkonnectops.UpsertConsumerRequest{
		ControlPlaneID: cpID,
		Workspace:      workspace,
		ConsumerID:     id,
		Consumer:       kongConsumerToSDKConsumerInput(consumer),
	}
	// Consumer group assignments are not part of the consumer entity, so they are
	// included in the payload to send the consumer again when they change.
	groupIDs, invalidGroups, err := resolveConsumerGroupsKonnectIDs(ctx, consumer, cl)
	if err != nil {
		g = nil
	}
	payload := newConsumerSyncPayload(req, groupIDs, invalidGroups)

	err = upsertUnlessInSync(ctx, g, id, payload,
		func(ctx context.Context) (*sdkkonnectcomp.Consumer, error) {
			resp, err := sdk.GetConsumer(ctx, sdkkonnectops.GetConsumerRequest{ControlPlaneID: cpID, Workspace: workspace, ConsumerID: id})
			return resp.GetConsumer(), err
		},
		func(ctx context.Context) (*sdkkonnectcomp.Consumer, error) {
			resp, err := sdk.UpsertConsumer(ctx, req)
			return resp.GetConsumer(), err
		},
	)

	if errWrap := wrapErrIfKonnectOpFailed(err, UpdateOp, consumer); errWrap != nil {
		return errWrap
	}
	if g.skipped() {
		return nil
	}

	if err = handleConsumerGroupAssignments(ctx, consumer, cl, sdk, cgSDK, cpID); err != nil {
		g.invalidate()
		return KonnectEntityCreatedButRelationsFailedError{
			KonnectID: id,
			Reason:    kcfgkonnect.FailedToAttachConsumerToConsumerGroupReason,
			Err:       err,
		}
	}

	return nil
}

// handleConsumerGroupAssignments resolves ConsumerGroup references of a KongConsumer, reconciles them with Konnect, and
// updates the Consumer conditions accordingly:
// - sets KongConsumerGroupRefsValid to False if any of the ConsumerGroup references are invalid
// - sets KongConsumerGroupRefsValid to True if all ConsumerGroup references are valid
// It returns an error if any of the operations fail (fetching KongConsumers from cache, fetching the actual Konnect
// ConsumerGroups the Consumer is assigned to, etc.).
func handleConsumerGroupAssignments(
	ctx context.Context,
	consumer *configurationv1.KongConsumer,
	cl client.Client,
	sdk sdkkonnectgo.ConsumersSDK,
	cgSDK sdkkonnectgo.ConsumerGroupsSDK,
	cpID string,
) error {
	// Resolve the Konnect IDs of the ConsumerGroups referenced by the KongConsumer.
	desiredConsumerGroupsIDs, invalidConsumerGroups, err := resolveConsumerGroupsKonnectIDs(ctx, consumer, cl)

	// Even if we have invalid ConsumerGroup references, we carry on with the ones that are valid. Invalid ones will be
	// reported in the condition.
	populateConsumerGroupRefsValidCondition(invalidConsumerGroups, consumer)

	if err != nil {
		return KonnectEntityCreatedButRelationsFailedError{
			KonnectID: consumer.GetKonnectID(),
			Reason:    konnectv1alpha1.KonnectEntityProgrammedReasonFailedToResolveConsumerGroupRefs,
			Err:       err,
		}
	}

	// Reconcile the ConsumerGroups assigned to the KongConsumer in Konnect (list the actual ConsumerGroups, calculate the
	// difference, and add/remove the Consumer from the ConsumerGroups accordingly).
	if err := reconcileConsumerGroupsWithKonnect(ctx, desiredConsumerGroupsIDs, sdk, cgSDK, cpID, consumer); err != nil {
		return KonnectEntityCreatedButRelationsFailedError{
			KonnectID: consumer.GetKonnectID(),
			Reason:    konnectv1alpha1.KonnectEntityProgrammedReasonFailedToReconcileConsumerGroupsWithKonnect,
			Err:       err,
		}
	}
	return nil
}

// reconcileConsumerGroupsWithKonnect reconciles the ConsumerGroups assigned to a KongConsumer in Konnect. It calculates
// the difference between the desired ConsumerGroups and the actual ConsumerGroups in Konnect and adds or removes the
// Consumer from the ConsumerGroups accordingly. It returns an error if any of the Konnect operations fail.
//
// TODO: https://github.com/kong/kong-operator/issues/634
// Please note this implementation relies on imperative operations to list, add and remove Consumers from ConsumerGroups.
// This is because the Konnect API does not provide a way to atomically assign a Consumer to multiple ConsumerGroups
// declaratively. It's to be changed once such an API is made available (KOKO-1952).
func reconcileConsumerGroupsWithKonnect(
	ctx context.Context,
	desiredConsumerGroupsIDs []string,
	sdk sdkkonnectgo.ConsumersSDK,
	cgSDK sdkkonnectgo.ConsumerGroupsSDK,
	cpID string,
	consumer *configurationv1.KongConsumer,
) error {
	logger := ctrllog.FromContext(ctx).WithValues("kongconsumer", client.ObjectKeyFromObject(consumer).String())

	// List the ConsumerGroups that the Consumer is assigned to in Konnect.
	cgsResp, err := sdk.ListConsumerGroupsForConsumer(ctx, sdkkonnectops.ListConsumerGroupsForConsumerRequest{
		ControlPlaneID: cpID,
		Workspace:      consumer.GetWorkspace(),
		ConsumerID:     consumer.GetKonnectStatus().GetKonnectID(),
	})
	if err != nil {
		return fmt.Errorf("failed to list ConsumerGroups for Consumer %s: %w", client.ObjectKeyFromObject(consumer), err)
	}

	// Account for an unexpected case where the response body is nil.
	respBody := lo.FromPtrOr(cgsResp.Object, sdkkonnectops.ListConsumerGroupsForConsumerResponseBody{})
	// Filter out empty IDs with lo.Compact just in case we get nil IDs in the response.
	actualConsumerGroupsIDs := lo.Compact(lo.Map(respBody.Data, func(cg sdkkonnectcomp.ConsumerGroup, _ int) string {
		// Convert nil IDs to empty strings.
		return lo.FromPtrOr(cg.GetID(), "")
	}))

	// Calculate the difference between the desired and actual ConsumerGroups.
	consumerGroupsToBeAddedTo, consumerGroupsToBeRemovedFrom := lo.Difference(desiredConsumerGroupsIDs, actualConsumerGroupsIDs)
	log.Debug(logger, "reconciling ConsumerGroups for KongConsumer",
		"groupsToBeAddedTo", consumerGroupsToBeAddedTo,
		"groupsToBeRemovedFrom", consumerGroupsToBeRemovedFrom,
	)

	// Adding consumer to consumer groups that it is not assigned to yet.
	for _, cgID := range consumerGroupsToBeAddedTo {
		log.Debug(ctrllog.FromContext(ctx), "adding KongConsumer to group",
			"group", cgID,
		)
		_, err := cgSDK.AddConsumerToGroup(ctx, sdkkonnectops.AddConsumerToGroupRequest{
			ControlPlaneID:  cpID,
			Workspace:       consumer.GetWorkspace(),
			ConsumerGroupID: cgID,
			RequestBody: &sdkkonnectops.AddConsumerToGroupRequestBody{
				ConsumerID: new(consumer.GetKonnectStatus().GetKonnectID()),
			},
		})
		if err != nil {
			return fmt.Errorf("failed to add Consumer %s to ConsumerGroup %s: %w", client.ObjectKeyFromObject(consumer), cgID, err)
		}
	}

	// Removing consumer from consumer groups that it is not assigned to anymore.
	for _, cgID := range consumerGroupsToBeRemovedFrom {
		log.Debug(logger, "removing KongConsumer from group",
			"group", cgID,
		)
		_, err := cgSDK.RemoveConsumerFromGroup(ctx, sdkkonnectops.RemoveConsumerFromGroupRequest{
			ControlPlaneID:  cpID,
			Workspace:       consumer.GetWorkspace(),
			ConsumerGroupID: cgID,
			ConsumerID:      consumer.GetKonnectStatus().GetKonnectID(),
		})
		if err != nil {
			return fmt.Errorf("failed to remove Consumer %s from ConsumerGroup %s: %w", client.ObjectKeyFromObject(consumer), cgID, err)
		}
	}

	return nil
}

func populateConsumerGroupRefsValidCondition(invalidConsumerGroups []invalidConsumerGroupRef, consumer *configurationv1.KongConsumer) {
	if len(invalidConsumerGroups) > 0 {
		reasons := make([]string, 0, len(invalidConsumerGroups))
		for _, cg := range invalidConsumerGroups {
			reasons = append(reasons, fmt.Sprintf("%s: %s", cg.Name, cg.Reason))
		}
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(
				konnectv1alpha1.KongConsumerGroupRefsValidConditionType,
				metav1.ConditionFalse,
				commonv1alpha1.ConsumerGroupRefsReasonInvalid,
				fmt.Sprintf("Invalid ConsumerGroup references: %s", strings.Join(reasons, ", ")),
				consumer.GetGeneration(),
			),
			consumer,
		)
	} else {
		k8sutils.SetCondition(
			k8sutils.NewConditionWithGeneration(
				konnectv1alpha1.KongConsumerGroupRefsValidConditionType,
				metav1.ConditionTrue,
				commonv1alpha1.ConsumerGroupRefsReasonValid,
				"",
				consumer.GetGeneration(),
			),
			consumer,
		)
	}
}

type invalidConsumerGroupRef struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type consumerSyncPayload struct {
	Request       sdkkonnectops.UpsertConsumerRequest `json:"request"`
	GroupIDs      []string                            `json:"group_ids,omitempty"`
	InvalidGroups []invalidConsumerGroupRef           `json:"invalid_groups,omitempty"`
}

func newConsumerSyncPayload(
	req sdkkonnectops.UpsertConsumerRequest,
	groupIDs []string,
	invalidGroups []invalidConsumerGroupRef,
) consumerSyncPayload {
	sortedGroupIDs := slices.Clone(groupIDs)
	slices.Sort(sortedGroupIDs)

	sortedInvalid := slices.Clone(invalidGroups)
	slices.SortFunc(sortedInvalid, func(a, b invalidConsumerGroupRef) int {
		if c := cmp.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return cmp.Compare(a.Reason, b.Reason)
	})

	return consumerSyncPayload{
		Request:       req,
		GroupIDs:      sortedGroupIDs,
		InvalidGroups: sortedInvalid,
	}
}

// resolveConsumerGroupsKonnectIDs resolves the Konnect IDs of the ConsumerGroups referenced by the KongConsumer. It
// returns the IDs of the desired ConsumerGroups, a list of invalid ConsumerGroup references, and an error if fetching
// any of the ConsumerGroups fails with an error other than NotFound.
func resolveConsumerGroupsKonnectIDs(
	ctx context.Context,
	consumer *configurationv1.KongConsumer,
	cl client.Client,
) ([]string, []invalidConsumerGroupRef, error) {
	var (
		desiredConsumerGroupsIDs []string
		invalidConsumerGroups    []invalidConsumerGroupRef
	)
	for _, cgName := range consumer.ConsumerGroups {
		var cg configurationv1beta1.KongConsumerGroup
		if err := cl.Get(ctx, client.ObjectKey{Name: cgName, Namespace: consumer.Namespace}, &cg); err != nil {
			if apierrors.IsNotFound(err) {
				invalidConsumerGroups = append(invalidConsumerGroups, invalidConsumerGroupRef{
					Name:   cgName,
					Reason: "NotFound",
				})
				continue
			}
			return nil, nil, fmt.Errorf("failed to get KongConsumerGroup %s/%s: %w", consumer.Namespace, cgName, err)
		}
		if cg.GetKonnectStatus() == nil || cg.GetKonnectStatus().GetKonnectID() == "" {
			invalidConsumerGroups = append(invalidConsumerGroups, invalidConsumerGroupRef{
				Name:   cgName,
				Reason: "NotCreatedInKonnect",
			})
			continue
		}
		desiredConsumerGroupsIDs = append(desiredConsumerGroupsIDs, cg.GetKonnectStatus().GetKonnectID())
	}
	if len(invalidConsumerGroups) > 0 {
		err := errors.New("some KongConsumerGroups couldn't be assigned to KongConsumer, see KongConsumer status for details")
		return desiredConsumerGroupsIDs, invalidConsumerGroups, err
	}
	return desiredConsumerGroupsIDs, invalidConsumerGroups, nil
}

// deleteConsumer deletes a KongConsumer in Konnect.
// The KongConsumer is assumed to have a Konnect ID set in status.
// It returns an error if the operation fails.
func deleteConsumer(
	ctx context.Context,
	sdk sdkkonnectgo.ConsumersSDK,
	consumer *configurationv1.KongConsumer,
) error {
	id := consumer.Status.Konnect.GetKonnectID()
	_, err := sdk.DeleteConsumer(ctx, sdkkonnectops.DeleteConsumerRequest{
		ControlPlaneID: consumer.Status.Konnect.ControlPlaneID,
		Workspace:      consumer.GetWorkspace(),
		ConsumerID:     id,
	})
	if errWrap := wrapErrIfKonnectOpFailed(err, DeleteOp, consumer); errWrap != nil {
		return handleDeleteError(ctx, err, consumer)
	}

	return nil
}

func adoptConsumer(
	ctx context.Context,
	sdk sdkkonnectgo.ConsumersSDK,
	cgSDK sdkkonnectgo.ConsumerGroupsSDK,
	cl client.Client,
	consumer *configurationv1.KongConsumer,
	adoptOptions commonv1alpha1.AdoptOptions,
) error {
	cpID := consumer.GetControlPlaneID()
	workspace := consumer.GetWorkspace()
	if cpID == "" {
		return CantPerformOperationWithoutControlPlaneIDError{Entity: consumer, Op: AdoptOp}
	}
	konnectID := adoptOptions.Konnect.ID
	resp, err := sdk.GetConsumer(ctx, sdkkonnectops.GetConsumerRequest{
		ConsumerID:     konnectID,
		ControlPlaneID: cpID,
		Workspace:      workspace,
	})
	if err != nil {
		return KonnectEntityAdoptionFetchError{
			KonnectID: konnectID,
			Err:       err,
		}
	}

	if resp == nil || resp.Consumer == nil {
		return fmt.Errorf("failed to adopt %s: %w", consumer.GetTypeName(), ErrNilResponse)
	}

	uidTag, hasUIDTag := findUIDTag(resp.Consumer.Tags)
	if hasUIDTag && extractUIDFromTag(uidTag) != string(consumer.UID) {
		return KonnectEntityAdoptionUIDTagConflictError{
			KonnectID:    konnectID,
			ActualUIDTag: extractUIDFromTag(uidTag),
		}
	}

	adoptMode := adoptOptions.Mode
	if adoptMode == "" {
		adoptMode = commonv1alpha1.AdoptModeOverride
	}

	switch adoptMode {
	case commonv1alpha1.AdoptModeOverride:
		consumerCopy := consumer.DeepCopy()
		consumerCopy.SetKonnectID(konnectID)
		if err = updateConsumer(ctx, sdk, cgSDK, cl, nil, consumerCopy); err != nil {
			return err
		}
	case commonv1alpha1.AdoptModeMatch:
		if err = ensureConsumerMatch(ctx, sdk, cl, consumer, resp.Consumer, cpID, konnectID); err != nil {
			return err
		}
	default:
		return fmt.Errorf("failed to adopt: adopt mode %q not supported", adoptMode)
	}

	consumer.SetKonnectID(konnectID)

	return nil
}

func ensureConsumerMatch(
	ctx context.Context,
	sdk sdkkonnectgo.ConsumersSDK,
	cl client.Client,
	consumer *configurationv1.KongConsumer,
	existing *sdkkonnectcomp.Consumer,
	cpID, konnectID string,
) error {
	if existing == nil {
		return fmt.Errorf("existing consumer data is nil")
	}

	if lo.FromPtrOr(existing.Username, "") != consumer.Username {
		return KonnectEntityAdoptionNotMatchError{
			KonnectID: konnectID,
		}
	}
	if lo.FromPtrOr(existing.CustomID, "") != consumer.CustomID {
		return KonnectEntityAdoptionNotMatchError{
			KonnectID: konnectID,
		}
	}

	desiredConsumerGroupsIDs, invalidConsumerGroups, err := resolveConsumerGroupsKonnectIDs(ctx, consumer, cl)
	populateConsumerGroupRefsValidCondition(invalidConsumerGroups, consumer)
	if err != nil {
		return KonnectEntityAdoptionNotMatchError{
			KonnectID: konnectID,
		}
	}

	resp, err := sdk.ListConsumerGroupsForConsumer(ctx, sdkkonnectops.ListConsumerGroupsForConsumerRequest{
		ControlPlaneID: cpID,
		Workspace:      consumer.GetWorkspace(),
		ConsumerID:     konnectID,
	})
	if err != nil {
		return KonnectEntityAdoptionFetchError{
			KonnectID: konnectID,
			Err:       err,
		}
	}

	respBody := lo.FromPtrOr(resp.Object, sdkkonnectops.ListConsumerGroupsForConsumerResponseBody{})
	actualIDs := lo.Compact(lo.Map(respBody.Data, func(item sdkkonnectcomp.ConsumerGroup, _ int) string {
		return lo.FromPtrOr(item.GetID(), "")
	}))

	if !lo.ElementsMatch(lo.Uniq(actualIDs), lo.Uniq(desiredConsumerGroupsIDs)) {
		return KonnectEntityAdoptionNotMatchError{
			KonnectID: konnectID,
		}
	}

	return nil
}

func kongConsumerToSDKConsumerInput(
	consumer *configurationv1.KongConsumer,
) sdkkonnectcomp.Consumer {
	return sdkkonnectcomp.Consumer{
		CustomID: new(consumer.CustomID),
		Tags:     GenerateTagsForObject(consumer, consumer.Spec.Tags...),
		Username: new(consumer.Username),
	}
}

// getKongConsumerForUID lists consumers in Konnect with given k8s uid as its tag.
func getKongConsumerForUID(
	ctx context.Context,
	sdk sdkkonnectgo.ConsumersSDK,
	consumer *configurationv1.KongConsumer,
) (string, error) {
	cpID := consumer.GetControlPlaneID()
	workspace := consumer.GetWorkspace()
	reqList := sdkkonnectops.ListConsumerRequest{
		// NOTE: only filter on object's UID.
		// Other fields like name might have changed in the meantime but that's OK.
		// Those will be enforced via subsequent updates.
		ControlPlaneID: cpID,
		Workspace:      workspace,
		Tags:           new(UIDLabelForObject(consumer)),
	}

	resp, err := sdk.ListConsumer(ctx, reqList)
	if err != nil {
		return "", fmt.Errorf("failed listing %s: %w", consumer.GetTypeName(), err)
	}
	if resp == nil || resp.Object == nil {
		return "", fmt.Errorf("failed listing %s: %w", consumer.GetTypeName(), ErrNilResponse)
	}

	return getMatchingEntryFromListResponseData(sliceToEntityWithIDPtrSlice(resp.Object.Data), consumer)
}
