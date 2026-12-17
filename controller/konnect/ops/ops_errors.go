package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/go-logr/logr"
	"github.com/samber/lo"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/kong/kong-operator/v2/controller/konnect/constraints"
	"github.com/kong/kong-operator/v2/controller/pkg/log"
	"github.com/kong/kong-operator/v2/internal/utils/crossnamespace"
)

// ErrNilResponse is an error indicating that a Konnect operation returned an empty response.
// This can sometimes happen regardless of the err being nil.
var ErrNilResponse = errors.New("nil response received")

// ErrUnexpectedIDType is returned by generated getForUID code when an SDK list/get
// response item exposes an ID via GetID() whose dynamic type is neither string
// nor *string. Surfacing this explicitly avoids silently treating the entity as
// "not found" and looping on create conflicts.
var ErrUnexpectedIDType = errors.New("unexpected ID type from SDK response")

type entity interface {
	client.Object
	GetTypeName() string
}

// DeletionBlockedError is implemented by errors returned when Konnect refuses
// to delete an entity until something else is removed first (e.g. a config
// store that still holds secret entries, or a custom policy still used by
// policies). The reconciler keeps the cleanup finalizer, reports
// DeletionBlockedMessage in a DeletionBlocked Programmed condition, and retries
// on a fixed period.
type DeletionBlockedError interface {
	error
	DeletionBlockedMessage() string
}

// EntityWithMatchingUIDNotFoundError is an error indicating that an entity with a matching UID was not found on Konnect.
type EntityWithMatchingUIDNotFoundError struct {
	Entity entity
}

// Error implements the error interface.
func (e EntityWithMatchingUIDNotFoundError) Error() string {
	return fmt.Sprintf(
		"%s %s (matching UID %s) not found on Konnect",
		e.Entity.GetTypeName(), e.Entity.GetName(), e.Entity.GetUID(),
	)
}

// EntityWithMatchingIDNotFoundError is an error indicating that an entity with the matching ID was not found on Konnect.
type EntityWithMatchingIDNotFoundError struct {
	ID string
}

// Error implements the error interface.
func (e EntityWithMatchingIDNotFoundError) Error() string {
	return fmt.Sprintf("entity with ID %s not found on Konnect", e.ID)
}

// MultipleEntitiesWithMatchingIDFoundError is an error indicating that multiple entities with the same ID were found on Konnect.
type MultipleEntitiesWithMatchingIDFoundError struct {
	ID string
}

// Error implements the error interface.
func (e MultipleEntitiesWithMatchingIDFoundError) Error() string {
	return fmt.Sprintf("multiple entities with ID %s found on Konnect", e.ID)
}

// CantPerformOperationWithoutControlPlaneIDError is an error indicating that an
// operation cannot be performed without a ControlPlane ID.
type CantPerformOperationWithoutControlPlaneIDError struct {
	Entity entity
	Op     Op
}

// Error implements the error interface.
func (e CantPerformOperationWithoutControlPlaneIDError) Error() string {
	return fmt.Sprintf(
		"can't %s %s %s without a Konnect ControlPlane ID",
		e.Op, e.Entity.GetTypeName(), client.ObjectKeyFromObject(e.Entity),
	)
}

// Is reports any error in err's tree matches target.
func (e CantPerformOperationWithoutControlPlaneIDError) Is(target error) bool {
	t, ok := target.(CantPerformOperationWithoutControlPlaneIDError)
	return ok && e.Entity.GetTypeName() == t.Entity.GetTypeName() &&
		client.ObjectKeyFromObject(e.Entity) == client.ObjectKeyFromObject(t.Entity) &&
		e.Op == t.Op
}

// CantPerformOperationWithoutNetworkIDError is an error indicating that an
// operation cannot be performed without a Konnect network ID.
type CantPerformOperationWithoutNetworkIDError struct {
	Entity entity
	Op     Op
}

func (e CantPerformOperationWithoutNetworkIDError) Error() string {
	return fmt.Sprintf(
		"can't %s %s %s without a Konnect Cloud Gateway Network ID",
		e.Op, e.Entity.GetTypeName(), client.ObjectKeyFromObject(e.Entity),
	)
}

// CantPerformOperationWithoutEventGatewayIDError is an error indicating that an
// operation cannot be performed without a Konnect Event Gateway ID.
type CantPerformOperationWithoutEventGatewayIDError struct {
	Entity entity
	Op     Op
}

func (e CantPerformOperationWithoutEventGatewayIDError) Error() string {
	return fmt.Sprintf(
		"can't %s %s %s without a Konnect Event Gateway ID",
		e.Op, e.Entity.GetTypeName(), client.ObjectKeyFromObject(e.Entity),
	)
}

// CantPerformOperationWithoutParentIDError is an error indicating that an
// operation cannot be performed because the parent entity's Konnect ID has not
// been populated on the child object's status. Used by generated ops code for
// non-root (scoped) entities.
type CantPerformOperationWithoutParentIDError struct {
	Entity entity
	Parent string
	Op     Op
}

func (e CantPerformOperationWithoutParentIDError) Error() string {
	return fmt.Sprintf(
		"can't %s %s %s without a Konnect %s ID",
		e.Op, e.Entity.GetTypeName(), client.ObjectKeyFromObject(e.Entity), e.Parent,
	)
}

// ParentNotFoundInKonnectError is returned when an entity was not found in
// Konnect on update, and its creation also failed with not found. This means
// that its parent does not exist in Konnect.
type ParentNotFoundInKonnectError struct {
	EntityType string
	EntityKey  string
	ParentIDs  string
	Err        error
}

// NewParentNotFoundInKonnectError returns a ParentNotFoundInKonnectError for the entity.
func NewParentNotFoundInKonnectError(ent entity, err error) ParentNotFoundInKonnectError {
	return ParentNotFoundInKonnectError{
		EntityType: ent.GetTypeName(),
		EntityKey:  client.ObjectKeyFromObject(ent).String(),
		ParentIDs:  konnectParentIDs(ent),
		Err:        err,
	}
}

// Error does not include the wrapped error, so that the message stays the
// same between attempts and can be compared with the Programmed condition.
func (e ParentNotFoundInKonnectError) Error() string {
	return fmt.Sprintf("can't create %s %s in Konnect: its parent (%s) does not exist in Konnect",
		e.EntityType, e.EntityKey, e.ParentIDs,
	)
}

func (e ParentNotFoundInKonnectError) Unwrap() error {
	return e.Err
}

// konnectParentIDs returns the Konnect IDs of the parents of the entity in a fixed order.
func konnectParentIDs(ent any) string {
	var ids []string
	add := func(kind, id string) {
		if id != "" {
			ids = append(ids, kind+" "+id)
		}
	}
	if e, ok := ent.(interface{ GetControlPlaneID() string }); ok {
		add("control plane", e.GetControlPlaneID())
	}
	if e, ok := ent.(interface{ GetGatewayID() string }); ok {
		add("gateway", e.GetGatewayID())
	}
	if e, ok := ent.(interface{ GetPortalID() string }); ok {
		add("portal", e.GetPortalID())
	}
	if e, ok := ent.(interface{ GetNetworkID() string }); ok {
		add("network", e.GetNetworkID())
	}
	if e, ok := ent.(interface{ GetVirtualClusterID() string }); ok {
		add("virtual cluster", e.GetVirtualClusterID())
	}
	if e, ok := ent.(interface{ GetEventGatewayListenerID() string }); ok {
		add("listener", e.GetEventGatewayListenerID())
	}
	if e, ok := ent.(interface{ GetEventGatewayBackendClusterID() string }); ok {
		add("backend cluster", e.GetEventGatewayBackendClusterID())
	}
	if e, ok := ent.(interface{ GetConsumerID() string }); ok {
		add("consumer", e.GetConsumerID())
	}
	if len(ids) == 0 {
		return "unknown"
	}
	return strings.Join(ids, ", ")
}

type sdkErrorDetails struct {
	TypeAt   string   `json:"@type"`
	Type     string   `json:"type"`
	Field    string   `json:"field"`
	Messages []string `json:"messages"`
}

type sdkErrorBody struct {
	Code    int               `json:"code"`
	Message string            `json:"message"`
	Details []sdkErrorDetails `json:"details"`
}

// ParseSDKErrorBody parses the body of an SDK error response.
// Exemplary body:
//
//	{
//		"code": 3,
//		"message": "data constraint error",
//		"details": [
//			{
//				"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
//				"type": "ERROR_TYPE_REFERENCE",
//				"field": "name",
//				"messages": [
//					"name (type: unique) constraint failed"
//				]
//			}
//		]
//	}
func ParseSDKErrorBody(body string) (sdkErrorBody, error) {
	var sdkErr sdkErrorBody
	if err := json.Unmarshal([]byte(body), &sdkErr); err != nil {
		return sdkErr, err
	}

	return sdkErr, nil
}

// ErrorIsForbiddenError returns true if the provided error is a 403 Forbidden error.
// This can happen when the requested operation is not permitted.
// Example SDKError body (SDKError message is a separate field from body message):
//
//	{
//		"code": 7,
//		"message": "usage constraint error",
//		"details": [
//			{
//				"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
//				"messages": [
//					"operation not permitted on KIC cluster"
//				]
//			}
//		]
//	}
func ErrorIsForbiddenError(err error) bool {
	if _, ok := errors.AsType[*sdkkonnecterrs.ForbiddenError](err); ok {
		return true
	}
	errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err)
	if !ok {
		return false
	}

	return errSDK.StatusCode == 403
}

const (
	// errorTypeReference is the error type for reference errors.
	errorTypeReference = "ERROR_TYPE_REFERENCE"
)

// ErrorIsSDKError400 returns true if the provided error is a 400 BadRequestError.
// This can happen when the requested entity fails the validation.
//
// It returns false when the error can be parsed as SDK error and all sub errors
// are of type ERROR_TYPE_REFERENCE since those depend on
// other entities that can be independently created/deleted in Konnect.
//
// If the provided SDK error's details are empty or cannot be parsed, it returns true.
func ErrorIsSDKError400(err error) bool {
	errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err)
	if !ok {
		return false
	}

	if errSDK.StatusCode != 400 {
		return false
	}

	// Parse the body to check for ERROR_TYPE_REFERENCE errors.
	// These are recoverable because they depend on other entities that can be
	// independently created/deleted in Konnect.
	sdkErrBody, parseErr := ParseSDKErrorBody(errSDK.Body)
	if parseErr != nil {
		// If we can't parse the body, treat it as a 400 error.
		return true
	}

	seenErrorReferenceError := false
	allErrorReferenceErrors := true
	for _, detail := range sdkErrBody.Details {
		switch detail.Type {
		case errorTypeReference:
			seenErrorReferenceError = true
		default:
			allErrorReferenceErrors = false
		}
	}
	if seenErrorReferenceError && allErrorReferenceErrors {
		return false
	}

	return true
}

// ErrorIsRateLimited returns true if the provided error is a 429 Too Many Requests error.
// This can happen when the Konnect API rate limit is exhausted.
func ErrorIsRateLimited(err error) bool {
	if _, ok := errors.AsType[*sdkkonnecterrs.RateLimited](err); ok {
		return true
	}

	if _, ok := errors.AsType[*sdkkonnecterrs.TooManyRequestsError](err); ok {
		return true
	}

	if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
		return errSDK.StatusCode == http.StatusTooManyRequests
	}

	return false
}

// failureStatusCode returns the status code for the failure metric of an operation.
// It uses the status code from the caller when it is set. Otherwise it reads the
// status code from the SDK error. For a rate limit error without a status code, it
// returns 429.
func failureStatusCode(statusCode int, err error) int {
	if statusCode != 0 {
		return statusCode
	}

	if statusCode := sdkErrorStatusCode(err); statusCode != 0 {
		return statusCode
	}

	if ErrorIsRateLimited(err) {
		return http.StatusTooManyRequests
	}

	return 0
}

// sdkErrorStatusCode returns the HTTP status code of the SDK error in err's chain,
// or 0 when the error has no status code.
func sdkErrorStatusCode(err error) int {
	if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
		return errSDK.StatusCode
	}
	if errValidation, ok := errors.AsType[*sdkkonnecterrs.ResponseValidationError](err); ok {
		return errValidation.StatusCode
	}
	if errRateLimited, ok := errors.AsType[*sdkkonnecterrs.RateLimited](err); ok && errRateLimited.Status != nil {
		return int(*errRateLimited.Status)
	}
	if errTooManyRequests, ok := errors.AsType[*sdkkonnecterrs.TooManyRequestsError](err); ok {
		return int(errTooManyRequests.Status)
	}
	if errBadRequest, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err); ok {
		return int(errBadRequest.Status)
	}
	if errConflict, ok := errors.AsType[*sdkkonnecterrs.ConflictError](err); ok {
		return int(errConflict.Status)
	}
	if errNotFound, ok := errors.AsType[*sdkkonnecterrs.NotFoundError](err); ok {
		return int(errNotFound.Status)
	}
	if errUnauthorized, ok := errors.AsType[*sdkkonnecterrs.UnauthorizedError](err); ok {
		return int(errUnauthorized.Status)
	}
	if errForbidden, ok := errors.AsType[*sdkkonnecterrs.ForbiddenError](err); ok {
		return int(errForbidden.Status)
	}
	if errGone, ok := errors.AsType[*sdkkonnecterrs.GoneError](err); ok {
		return int(errGone.Status)
	}
	if errPreconditionFailed, ok := errors.AsType[*sdkkonnecterrs.PreconditionFailed](err); ok && errPreconditionFailed.Status != nil {
		return int(*errPreconditionFailed.Status)
	}
	if errUnsupportedMediaType, ok := errors.AsType[*sdkkonnecterrs.UnsupportedMediaTypeError](err); ok {
		return int(errUnsupportedMediaType.Status)
	}
	if errNotImplemented, ok := errors.AsType[*sdkkonnecterrs.NotImplementedError](err); ok {
		return int(errNotImplemented.Status)
	}
	if errSlugConflict, ok := errors.AsType[*sdkkonnecterrs.APISlugConflict](err); ok {
		return int(errSlugConflict.Status)
	}
	if errInternal, ok := errors.AsType[*sdkkonnecterrs.InternalError](err); ok {
		return int(errInternal.Status)
	}
	if errInternalServer, ok := errors.AsType[*sdkkonnecterrs.InternalServerError](err); ok {
		return int(errInternalServer.Status)
	}
	if errServiceUnavailable, ok := errors.AsType[*sdkkonnecterrs.ServiceUnavailable](err); ok {
		return int(errServiceUnavailable.Status)
	}
	if errNotAvailable, ok := errors.AsType[*sdkkonnecterrs.NotAvailableError](err); ok {
		return int(errNotAvailable.Status)
	}
	if _, ok := errors.AsType[*sdkkonnecterrs.KonnectCPLegacyNotFoundError](err); ok {
		return http.StatusNotFound
	}

	return 0
}

// rawResponseOf returns the raw HTTP response of the Konnect API error in err's chain,
// or nil when err has no raw response. Only SDKError and ResponseValidationError keep
// the raw response. The typed SDK errors do not carry it.
func rawResponseOf(err error) *http.Response {
	if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
		return errSDK.RawResponse
	}
	if errValidation, ok := errors.AsType[*sdkkonnecterrs.ResponseValidationError](err); ok {
		return errValidation.RawResponse
	}

	return nil
}

// rateLimitHeader returns the headers of the raw HTTP response of a rate limit error, or nil.
func rateLimitHeader(err error) http.Header {
	resp := rawResponseOf(err) //nolint:bodyclose // The SDK already closed the body.
	if resp == nil {
		return nil
	}

	return resp.Header
}

// traceIDHeader is the response header with the trace ID of a request.
const traceIDHeader = "X-Trace-Id"

// traceIDOf returns the trace ID in the x-trace-id header of the response, or an empty string.
func traceIDOf(resp *http.Response) string {
	if resp == nil {
		return ""
	}

	return resp.Header.Get(traceIDHeader)
}

// errorWithTraceID adds the trace ID of the response to the text of the error.
// A user can give it to support. It returns the error as it is without a trace ID,
// or when its text already has it. It does not change err.
// Use it for the logs only. The trace ID differs on each response.
func errorWithTraceID(err error) error {
	traceID := traceIDOf(rawResponseOf(err)) //nolint:bodyclose // The SDK already closed the body.
	if traceID == "" || strings.Contains(err.Error(), traceID) {
		return err
	}

	return fmt.Errorf("%w (trace ID: %s)", err, traceID)
}

// ErrorIsServerError returns true if the provided error is a Konnect 5xx server error.
func ErrorIsServerError(err error) bool {
	if _, ok := errors.AsType[*sdkkonnecterrs.InternalError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*sdkkonnecterrs.InternalServerError](err); ok {
		return true
	}
	if _, ok := errors.AsType[*sdkkonnecterrs.ServiceUnavailable](err); ok {
		return true
	}
	if _, ok := errors.AsType[*sdkkonnecterrs.NotAvailableError](err); ok {
		return true
	}
	if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
		return errSDK.StatusCode >= http.StatusInternalServerError
	}
	return false
}

const (
	// DefaultRateLimitRetryAfter is the default retry-after duration when the
	// Retry-After header is not present in the rate limit response.
	DefaultRateLimitRetryAfter = 15 * time.Second

	// DefaultReferenceRetryAfter is the fixed retry-after duration used when a Konnect
	// operation returns a 400 with only ERROR_TYPE_REFERENCE errors. This avoids
	// controller-runtime's exponential backoff (which can grow into minutes) for a
	// condition that is inherently transient (e.g. all targets recreated at once while
	// the upstream is not yet present in Konnect).
	DefaultReferenceRetryAfter = 500 * time.Millisecond
)

// GetRetryAfterFromRateLimitError extracts the Retry-After duration from a rate limit error.
// It checks for the Retry-After header in the HTTP response.
// If the header is not present or cannot be parsed, it returns the default retry-after duration.
// If the error is not a rate limit error, it returns 0 and false.
func GetRetryAfterFromRateLimitError(err error) (time.Duration, bool) {
	if !ErrorIsRateLimited(err) {
		return 0, false
	}

	if header := rateLimitHeader(err); header != nil {
		if retryAfter := header.Get("Retry-After"); retryAfter != "" {
			// Try parsing as seconds (integer)
			if seconds, parseErr := strconv.ParseInt(retryAfter, 10, 64); parseErr == nil && seconds > 0 {
				return time.Duration(seconds) * time.Second, true
			}

			// Try parsing as HTTP-date
			if t, parseErr := http.ParseTime(retryAfter); parseErr == nil {
				duration := time.Until(t)
				if duration > 0 {
					return duration, true
				}
			}
		}
	}

	// Return default retry-after duration if we couldn't extract a value
	return DefaultRateLimitRetryAfter, true
}

// ErrorIsSDKBadRequestError returns true if the provided error is a BadRequestError.
func ErrorIsSDKBadRequestError(err error) bool {
	_, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err)
	return ok
}

// ErrorIsCreateConflict returns true if the provided error is a Konnect conflict error.
//
// Example error body:
//
//	{
//		"status": 409,
//		"title": "Conflict",
//		"instance": "kong:trace:14893476519012495000",
//		"detail": "Key (org_id, name)=(8a6e97b1-1111-1111-1111-111111111111, test1) already exists."
//	}
//
// NOTE: Konnect APIs specific for Konnect only APIs like Gateway Control Planes
// return 409 conflict for already existing entities and return ConflictError.
// APIs that are shared with Kong Admin API return 400 for conflicts and return SDKError.
func ErrorIsCreateConflict(err error) bool {
	if _, ok := errors.AsType[*sdkkonnecterrs.ConflictError](err); ok {
		return true
	}
	if sdkError, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok {
		return SDKErrorIsConflict(sdkError)
	}
	return false
}

// errorIsNameMustBeUnique reports whether err is the 400 Bad Request that
// Konnect returns when an entity's name is already taken, e.g.:
//
//	{
//	  "status": 400,
//	  "title": "Bad Request",
//	  "detail": "Bad Request: name: must be unique",
//	  "invalid_parameters": [{"field": "name", "reason": "must be unique", "source": "body"}]
//	}
//
// Some Konnect APIs (e.g. Event Gateway policies) report a name conflict this
// way instead of with a 409 Conflict.
func errorIsNameMustBeUnique(err error) bool {
	badRequest, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err)
	if !ok {
		return false
	}
	for _, p := range badRequest.InvalidParameters {
		// The SDK decodes an invalid parameter into whichever union variant
		// the JSON fits first (e.g. {"field", "reason"} lands in
		// InvalidParameterDependentItem), so check all of them.
		for _, v := range []interface {
			GetField() string
			GetReason() string
		}{
			p.InvalidParameterStandard,
			p.InvalidParameterMinimumLength,
			p.InvalidParameterMaximumLength,
			p.InvalidParameterChoiceItem,
			p.InvalidParameterDependentItem,
		} {
			if v.GetField() == "name" && v.GetReason() == "must be unique" {
				return true
			}
		}
	}
	return false
}

// SDKErrorIsConflict returns true if the provided SDKError indicates a conflict.
// We currently handle two codes (as mapped in
// https://grpc.io/docs/guides/status-codes/#the-full-list-of-status-codes)
// from SDK error:
// - 3: INVALID_ARGUMENT
// - 6: ALREADY_EXISTS
//
// Example error body:
//
//	{
//	"code": 3,
//	"message": "name (type: unique) constraint failed",
//	"details": [
//	  {
//	  "@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
//	  "type": "ERROR_TYPE_REFERENCE",
//	  "field": "name",
//	  "messages": [
//	    "name (type: unique) constraint failed"
//	  ]
//	  }
//	]
//	}
func SDKErrorIsConflict(sdkError *sdkkonnecterrs.SDKError) bool {
	if sdkError.StatusCode == http.StatusConflict {
		return true
	}

	sdkErrorBody, err := ParseSDKErrorBody(sdkError.Body)
	if err != nil {
		return false
	}

	switch sdkErrorBody.Code {
	case 3: // INVALID_ARGUMENT
		const (
			dataConstraintMesasge      = "data constraint error"
			typeUniqueConstraintFailed = "(type: unique) constraint failed"
		)

		if sdkErrorBody.Message == dataConstraintMesasge ||
			strings.Contains(sdkErrorBody.Message, typeUniqueConstraintFailed) {
			return true
		}

	case 6: // ALREADY_EXISTS
		return true
	}

	return false
}

// ErrIsNotFound returns true if the provided error indicates that the entity was not found on Konnect.
func ErrIsNotFound(err error) bool {
	if _, ok := errors.AsType[*sdkkonnecterrs.NotFoundError](err); ok {
		return true
	}
	if sdkError, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok && sdkError.StatusCode == http.StatusNotFound {
		return true
	}
	// Returned by e.g. ListKongDataPlaneClientCertificates(...) for non-existing Control Plane ID.
	if _, ok := errors.AsType[*sdkkonnecterrs.KonnectCPLegacyNotFoundError](err); ok {
		return true
	}
	return false
}

// handleUpdateError handles errors that occur during an update operation.
// If the entity is not found, then it uses the provided create function to
// recreate the it.
func handleUpdateError[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](
	ctx context.Context,
	err error,
	ent TEnt,
	createFunc func(ctx context.Context) error,
) error {
	if ErrIsNotFound(err) {
		id := ent.GetKonnectStatus().GetKonnectID()
		logEntityNotFoundRecreating(ctx, ent, id)
		if createErr := createFunc(ctx); createErr != nil {
			// A relations error means that the entity was created, so its parent exists.
			_, relationsFailed := errors.AsType[KonnectEntityCreatedButRelationsFailedError](createErr)
			if ErrIsNotFound(createErr) && !relationsFailed {
				return FailedKonnectOpError[T]{
					Op:  CreateOp,
					Err: NewParentNotFoundInKonnectError(ent, createErr),
				}
			}
			return FailedKonnectOpError[T]{
				Op:  CreateOp,
				Err: fmt.Errorf("failed to create %s %s: %w", ent.GetTypeName(), id, createErr),
			}
		}
		return nil
	}
	return FailedKonnectOpError[T]{
		Op:  UpdateOp,
		Err: err,
	}
}

// handleDeleteError handles errors that occur during a delete operation.
// It logs a message and returns nil if the entity was not found in Konnect (when
// the delete operation is skipped).
func handleDeleteError[
	T constraints.SupportedKonnectEntityType,
	TEnt constraints.EntityType[T],
](ctx context.Context, err error, ent TEnt) error {
	if ErrIsNotFound(err) {
		ctrllog.FromContext(ctx).
			Info("entity not found in Konnect, skipping delete",
				"op", DeleteOp,
				"type", ent.GetTypeName(),
				"id", ent.GetKonnectStatus().GetKonnectID(),
			)
		return nil
	}

	return FailedKonnectOpError[T]{
		Op:  DeleteOp,
		Err: err,
	}
}

// IgnoreUnrecoverableAPIErr ignores unrecoverable errors that would cause the
// reconciler to endlessly requeue, and wraps transient errors with a fixed retry-after
// duration to avoid controller-runtime's exponential backoff.
func IgnoreUnrecoverableAPIErr(err error, logger logr.Logger) error {
	// The entity cannot be created until its parent exists in Konnect again.
	// The Programmed condition shows this, and shouldUpdate limits the attempts.
	if _, ok := errors.AsType[ParentNotFoundInKonnectError](err); ok {
		log.Debug(logger, "parent does not exist in Konnect, consult object's status for details", "err", err)
		return nil
	}

	// If the error is a rate limit error, wrap it with the retry-after duration
	// so the reconciler can use it to set RequeueAfter.
	if retryAfter, isRateLimited := GetRetryAfterFromRateLimitError(err); isRateLimited {
		logger.Info("rate limited by Konnect API", "retry_after", retryAfter.String())
		return RateLimitError{
			Err:        err,
			RetryAfter: retryAfter,
		}
	}

	// If the error is a 400 whose details are all ERROR_TYPE_REFERENCE it may be transient:
	// a unique-constraint violation because a stale entity hasn't been cleaned up yet, or a
	// forward-reference to an entity that hasn't propagated yet. Check this BEFORE the
	// conflict/bad-request block: some errors (e.g. "target (type: unique) constraint failed"
	// with ERROR_TYPE_REFERENCE details) would otherwise be swallowed by ErrorIsCreateConflict
	// and never retried.
	//
	// Whether to requeue on this error depends on context, not entity type. For a
	// user-created resource the same error shape can represent a permanent misconfiguration
	// (e.g. two plugins of the same type bound to the same resource), so the reconciler
	// suppresses it rather than retrying indefinitely. For HybridGateway-managed resources the
	// operator itself is responsible for both sides of the constraint, so a duplicate address
	// or reference conflict is always a transient race during cleanup and is safe to retry.
	if errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](err); ok && errSDK.StatusCode == 400 && !ErrorIsSDKError400(err) {
		logger.Info("reference-only 400 from Konnect, will retry shortly", "retry_after", DefaultReferenceRetryAfter.String())
		return ReferenceError{
			Err:        err,
			RetryAfter: DefaultReferenceRetryAfter,
		}
	}

	// If the error is a type field error or bad request error, then don't propagate
	// it to the caller.
	// We cannot recover from this error as this requires user to change object's
	// manifest. The entity's status is already updated with the error.
	if ErrorIsSDKBadRequestError(err) ||
		ErrorIsSDKError400(err) ||
		ErrorIsForbiddenError(err) ||
		ErrorIsCreateConflict(err) {
		log.Debug(logger, "ignoring unrecoverable API error, consult object's status for details", "err", err)
		return nil
	}

	return err
}

// IgnoreAlreadyHandledErr ignores errors that have already been handled
// by setting the appropriate conditions in the object's status.
// For now, it only handles cross-namespace reference errors: those should not
// be logged, retried or reported to controller runtime's error handling.
func IgnoreAlreadyHandledErr(err error, logger logr.Logger) error {
	if crossnamespace.IsReferenceNotGranted(err) {
		log.Info(logger, "cross-namespace reference error, consult object's status for details", "err", err)
		return nil
	}
	return err
}

func errorIsDataPlaneGroupConflictProposedConfigIsTheSame(err error) bool {
	errConflict, ok := errors.AsType[*sdkkonnecterrs.ConflictError](err)
	if !ok {
		return false
	}

	if !errConflictHasStatusCode(errConflict, 409) {
		return false
	}

	if !strings.Contains(
		errConflict.Detail, "Proposed configuration and current configuration are identical",
	) {
		return false
	}

	return true
}

func errConflictHasStatusCode(err *sdkkonnecterrs.ConflictError, n int) bool {
	if err == nil {
		return false
	}
	return int(err.Status) == n
}

func errorIsDataPlaneGroupBadRequestPreviousConfigNotFinishedProvisioning(err error) bool {
	errBadRequest, ok := errors.AsType[*sdkkonnecterrs.BadRequestError](err)
	if !ok {
		return false
	}

	const (
		errMsgConfigSameAsPrevious = "Data-plane groups in the previous configuration have not finished provisioning"
		errInvalidParameterField   = "dataplane_groups"
	)

	return lo.ContainsBy(
		errBadRequest.InvalidParameters,
		func(p sdkkonnectcomp.InvalidParameters) bool {
			return p.Type == sdkkonnectcomp.InvalidParametersTypeInvalidParameterStandard &&
				p.InvalidParameterStandard != nil &&
				p.InvalidParameterStandard.Field == errInvalidParameterField &&
				strings.Contains(p.InvalidParameterStandard.Reason, errMsgConfigSameAsPrevious)
		})
}
