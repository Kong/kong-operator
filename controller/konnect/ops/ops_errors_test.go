package ops

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/stretchr/testify/require"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
)

func TestErrorIsForbiddenError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "error is ForbiddenError",
			err: &sdkkonnecterrs.ForbiddenError{
				Status:   403,
				Title:    "Quota Exceeded",
				Instance: "kong:trace:0000000000000000000",
				Detail:   "Maximum number of Active Networks exceeded. Max allowed: 0",
			},
			want: true,
		},
		{
			name: "error is SDKError with 403 status code",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 403,
				Body: `{
					"code": 7,
					"message": "usage constraint error",
					"details": [
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"messages": [
								"operation not permitted on KIC cluster"
							]
						}
					]
				}`,
			},
			want: true,
		},
		{
			name: "error is SDKError with non-403 status code",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 404,
				Body: `{
					"code": 7,
					"message": "usage constraint error",
					"details": [
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"messages": [
								"operation not permitted on KIC cluster"
							]
						}
					]
				}`,
			},
			want: false,
		},
		{
			name: "error is not SDKError",
			err:  errors.New("some other error"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ErrorIsForbiddenError(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestErrorIsSDKBadRequestError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "error is BadRequestError",
			err:  &sdkkonnecterrs.BadRequestError{},
			want: true,
		},
		{
			name: "error is not BadRequestError",
			err:  errors.New("some other error"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ErrorIsSDKBadRequestError(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestErrorIsSDKError400(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "error is not SDKError",
			err:  errors.New("some other error"),
			want: false,
		},
		{
			name: "SDKError with non-400 status code",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 500,
				Body:       `{"code": 13, "message": "internal error"}`,
			},
			want: false,
		},
		{
			name: "SDKError with 400 status code and invalid JSON body",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 400,
				Body:       `invalid json`,
			},
			want: true,
		},
		{
			name: "SDKError with 400 status code and empty details",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 400,
				Body:       `{"code": 3, "message": "validation error", "details": []}`,
			},
			want: true,
		},
		{
			name: "SDKError with 400 status code and non-reference error type",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 400,
				Body: `{
					"code": 3,
					"message": "validation error",
					"details": [
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"type": "ERROR_TYPE_FIELD",
							"field": "name",
							"messages": ["name is required"]
						}
					]
				}`,
			},
			want: true,
		},
		{
			name: "SDKError with 400 status code and ERROR_TYPE_REFERENCE should be recoverable",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 400,
				Body: `{
					"code": 3,
					"message": "data constraint error",
					"details": [
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"type": "ERROR_TYPE_REFERENCE",
							"field": "service.id",
							"messages": ["service.id (type: foreign) constraint failed"]
						}
					]
				}`,
			},
			want: false,
		},
		{
			name: "SDKError with 400 status code and multiple details including ERROR_TYPE_REFERENCE",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 400,
				Body: `{
					"code": 3,
					"message": "data constraint error",
					"details": [
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"type": "ERROR_TYPE_FIELD",
							"field": "name",
							"messages": ["name is invalid"]
						},
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"type": "ERROR_TYPE_REFERENCE",
							"field": "service.id",
							"messages": ["service.id (type: foreign) constraint failed"]
						}
					]
				}`,
			},
			want: true,
		},
		{
			name: "SDKError with 400 status code and multiple details, all ERROR_TYPE_REFERENCE",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: 400,
				Body: `{
					"code": 3,
					"message": "data constraint error",
					"details": [
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"type": "ERROR_TYPE_REFERENCE",
							"field": "service.uuid",
							"messages": ["service.uuid (type: primary) constraint failed"]
						},
						{
							"@type": "type.googleapis.com/kong.admin.model.v1.ErrorDetail",
							"type": "ERROR_TYPE_REFERENCE",
							"field": "service.id",
							"messages": ["service.id (type: foreign) constraint failed"]
						}
					]
				}`,
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ErrorIsSDKError400(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestErrorIsCreateConflict(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "error is ConflictError",
			err:  &sdkkonnecterrs.ConflictError{},
			want: true,
		},
		{
			name: "error is SDKError with conflict message",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 3,
					"message": "data constraint error",
					"details": []
				}`,
			},
			want: true,
		},
		{
			name: "error is SDKError with non-conflict message",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 3,
					"message": "some other error",
					"details": []
				}`,
			},
			want: false,
		},
		{
			name: "error is SDKError with code 6",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 6,
					"message": "already exists",
					"details": []
				}`,
			},
			want: true,
		},
		{
			name: "error is SDKError with code 7",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 7,
					"message": "other error",
					"details": []
				}`,
			},
			want: false,
		},
		{
			name: "error is not ConflictError or SDKError",
			err:  errors.New("some other error"),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ErrorIsCreateConflict(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestSDKErrorIsConflict(t *testing.T) {
	tests := []struct {
		name string
		err  *sdkkonnecterrs.SDKError
		want bool
	}{
		{
			name: "SDKError with data constraint error message and code 3",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 3,
					"message": "data constraint error",
					"details": []
				}`,
			},
			want: true,
		},
		{
			name: "SDKError with data constraint error message and code 6",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 6,
					"message": "data constraint error",
					"details": []
				}`,
			},
			want: true,
		},
		{
			name: "SDKError with unique constraint failed message",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 3,
					"message": "name (type: unique) constraint failed",
					"details": []
				}`,
			},
			want: true,
		},
		{
			name: "SDKError with non-conflict message",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 3,
					"message": "some other error",
					"details": []
				}`,
			},
			want: false,
		},
		{
			name: "SDKError with conflict message but different code",
			err: &sdkkonnecterrs.SDKError{
				Body: `{
					"code": 4,
					"message": "data constraint error",
					"details": []
				}`,
			},
			want: false,
		},
		{
			name: "SDKError with invalid JSON body",
			err: &sdkkonnecterrs.SDKError{
				Body: `invalid json`,
			},
			want: false,
		},

		{
			name: "SDKError with conflict code",
			err: &sdkkonnecterrs.SDKError{
				Body:       "{\"status\":409,\"title\":\"Conflict\",\"instance\":\"kong:trace:3542252681634544464\",\"detail\":\"hostname: portal1.customdomain.com already in use\"}",
				StatusCode: 409,
				Message:    "API error occurred",
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SDKErrorIsConflict(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestErrorIsDataPlaneGroupConflictProposedConfigIsTheSame(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "not a ConflictError",
			err:  errors.New("not a conflict error"),
			want: false,
		},
		{
			name: "ConflictError with non-int code type",
			err: &sdkkonnecterrs.ConflictError{
				Status: 409.0,
				Detail: "Proposed configuration and current configuration are identical",
			},
			want: true,
		},
		{
			name: "ConflictError with wrong code",
			err: &sdkkonnecterrs.ConflictError{
				Status: 400,
				Detail: "Proposed configuration and current configuration are identical",
			},
			want: false,
		},
		{
			name: "ConflictError with message missing expected substring",
			err: &sdkkonnecterrs.ConflictError{
				Status: 409,
				Detail: "Some other conflict detail",
			},
			want: false,
		},
		{
			name: "Valid ConflictError with matching float code and message",
			err: &sdkkonnecterrs.ConflictError{
				Status: 409.0,
				Detail: "Error: Proposed configuration and current configuration are identical, no changes required",
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := errorIsDataPlaneGroupConflictProposedConfigIsTheSame(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestErrorIsDataPlaneGroupBadRequestPreviousConfigNotFinishedProvisioning(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "error is not BadRequestError",
			err:  errors.New("not a bad request error"),
			want: false,
		},
		{
			name: "BadRequestError with empty invalid parameters",
			err:  &sdkkonnecterrs.BadRequestError{InvalidParameters: []sdkkonnectcomp.InvalidParameters{}},
			want: false,
		},
		{
			name: "BadRequestError with invalid parameter of wrong type",
			err: &sdkkonnecterrs.BadRequestError{
				InvalidParameters: []sdkkonnectcomp.InvalidParameters{
					{
						Type: "some_wrong_type",
					},
				},
			},
			want: false,
		},
		{
			name: "BadRequestError with matching type but nil InvalidParameterStandard",
			err: &sdkkonnecterrs.BadRequestError{
				InvalidParameters: []sdkkonnectcomp.InvalidParameters{
					{
						Type: sdkkonnectcomp.InvalidParametersTypeInvalidParameterStandard,
					},
				},
			},
			want: false,
		},
		{
			name: "BadRequestError with matching type, but non-matching field",
			err: &sdkkonnecterrs.BadRequestError{
				InvalidParameters: []sdkkonnectcomp.InvalidParameters{
					{
						Type: sdkkonnectcomp.InvalidParametersTypeInvalidParameterStandard,
						InvalidParameterStandard: &sdkkonnectcomp.InvalidParameterStandard{
							Field:  "wrong_field",
							Reason: "Data-plane groups in the previous configuration have not finished provisioning",
						},
					},
				},
			},
			want: false,
		},
		{
			name: "BadRequestError with matching type and field but non-matching reason",
			err: &sdkkonnecterrs.BadRequestError{
				InvalidParameters: []sdkkonnectcomp.InvalidParameters{
					{
						Type: sdkkonnectcomp.InvalidParametersTypeInvalidParameterStandard,
						InvalidParameterStandard: &sdkkonnectcomp.InvalidParameterStandard{
							Field:  "dataplane_groups",
							Reason: "some other reason",
						},
					},
				},
			},
			want: false,
		},
		{
			name: "BadRequestError with valid matching invalid parameter",
			err: &sdkkonnecterrs.BadRequestError{
				InvalidParameters: []sdkkonnectcomp.InvalidParameters{
					{
						Type: sdkkonnectcomp.InvalidParametersTypeInvalidParameterStandard,
						InvalidParameterStandard: &sdkkonnectcomp.InvalidParameterStandard{
							Field:  "dataplane_groups",
							Reason: "Error: Data-plane groups in the previous configuration have not finished provisioning",
						},
					},
				},
			},
			want: true,
		},
		{
			name: "BadRequestError with multiple parameters where one matches",
			err: &sdkkonnecterrs.BadRequestError{
				InvalidParameters: []sdkkonnectcomp.InvalidParameters{
					{
						Type: sdkkonnectcomp.InvalidParametersTypeInvalidParameterStandard,
						InvalidParameterStandard: &sdkkonnectcomp.InvalidParameterStandard{
							Field:  "some_field",
							Reason: "irrelevant reason",
						},
					},
					{
						Type: sdkkonnectcomp.InvalidParametersTypeInvalidParameterStandard,
						InvalidParameterStandard: &sdkkonnectcomp.InvalidParameterStandard{
							Field:  "dataplane_groups",
							Reason: "Data-plane groups in the previous configuration have not finished provisioning fully",
						},
					},
				},
			},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := errorIsDataPlaneGroupBadRequestPreviousConfigNotFinishedProvisioning(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestErrorIsRateLimited(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "error is RateLimited",
			err:  &sdkkonnecterrs.RateLimited{Status: new(int64(429)), Title: new("Too Many Requests")},
			want: true,
		},
		{
			name: "error is TooManyRequestsError",
			err:  &sdkkonnecterrs.TooManyRequestsError{Status: 429, Title: "Too Many Requests"},
			want: true,
		},
		{
			name: "error is SDKError with 429 status code",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
			},
			want: true,
		},
		{
			name: "error is SDKError with non-429 status code",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusInternalServerError,
				Body:       `{"error": "internal server error"}`,
			},
			want: false,
		},
		{
			name: "error is not rate limit related",
			err:  errors.New("some other error"),
			want: false,
		},
		{
			name: "nil error",
			err:  nil,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ErrorIsRateLimited(tt.err)
			require.Equal(t, tt.want, got)
		})
	}
}

func TestGetRetryAfterFromRateLimitError(t *testing.T) {
	tests := []struct {
		name              string
		err               error
		wantDuration      time.Duration
		wantIsRateLimited bool
	}{
		{
			name:              "non-rate-limit error returns false",
			err:               errors.New("some other error"),
			wantDuration:      0,
			wantIsRateLimited: false,
		},
		{
			name: "SDKError with Retry-After header in seconds",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
				RawResponse: &http.Response{
					Header: http.Header{
						"Retry-After": []string{"30"},
					},
				},
			},
			wantDuration:      30 * time.Second,
			wantIsRateLimited: true,
		},
		{
			name:              "TooManyRequestsError returns default",
			err:               &sdkkonnecterrs.TooManyRequestsError{Status: 429},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		},
		{
			name: "SDKError with no Retry-After header returns default",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
				RawResponse: &http.Response{
					Header: http.Header{},
				},
			},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		},
		{
			name: "SDKError with nil RawResponse returns default",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
			},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		},
		{
			name: "SDKError with invalid Retry-After header returns default",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
				RawResponse: &http.Response{
					Header: http.Header{
						"Retry-After": []string{"invalid"},
					},
				},
			},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		},
		{
			name: "SDKError with zero Retry-After header returns default",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
				RawResponse: &http.Response{
					Header: http.Header{
						"Retry-After": []string{"0"},
					},
				},
			},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		},
		{
			name: "SDKError with negative Retry-After header returns default",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
				RawResponse: &http.Response{
					Header: http.Header{
						"Retry-After": []string{"-5"},
					},
				},
			},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		},
		{
			name:              "RateLimited error returns default (no RawResponse)",
			err:               &sdkkonnecterrs.RateLimited{Status: new(int64(429)), Title: new("Too Many Requests")},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		}, {
			name: "SDKError with Retry-After header as HTTP date in the past returns default",
			err: &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
				RawResponse: &http.Response{
					Header: http.Header{
						// RFC 1123 format date in the past
						"Retry-After": []string{"Wed, 21 Oct 2015 07:28:00 GMT"},
					},
				},
			},
			wantDuration:      DefaultRateLimitRetryAfter,
			wantIsRateLimited: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotDuration, gotIsRateLimited := GetRetryAfterFromRateLimitError(tt.err)
			require.Equal(t, tt.wantIsRateLimited, gotIsRateLimited)
			if tt.wantIsRateLimited {
				require.Equal(t, tt.wantDuration, gotDuration)
			}
		})
	}

	// Test HTTP date format in the future separately since duration depends on current time
	t.Run("SDKError with Retry-After header as HTTP date in the future", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			futureTime := time.Now().Add(60 * time.Second)
			err := &sdkkonnecterrs.SDKError{
				StatusCode: http.StatusTooManyRequests,
				Body:       `{"error": "rate limited"}`,
				RawResponse: &http.Response{
					Header: http.Header{
						// RFC 1123 format (HTTP date)
						"Retry-After": []string{futureTime.UTC().Format(http.TimeFormat)},
					},
				},
			}

			gotDuration, gotIsRateLimited := GetRetryAfterFromRateLimitError(err)
			require.True(t, gotIsRateLimited)
			require.Equal(t, 60*time.Second, gotDuration)
		})
	})
}

func TestIsCreateNameConflict(t *testing.T) {
	// Bodies returned by Konnect when creating an Event Gateway policy.
	const (
		nameMustBeUniqueBody = `{"type":"https://kongapi.info/konnect/bad-request","status":400,"title":"Bad Request","instance":"konnect:trace:1","detail":"Bad Request: name: must be unique","invalid_parameters":[{"field":"name","reason":"must be unique","source":"body"}]}`
		otherBadRequestBody  = `{"type":"https://kongapi.info/konnect/bad-request","status":400,"title":"Bad Request","instance":"konnect:trace:2","detail":"Bad Request: config.actions.0 [discriminator]: discriminator property \"op\" has invalid value","invalid_parameters":[{"field":"config.actions.0","rule":"discriminator","reason":"discriminator property \"op\" has invalid value","source":""}]}`
	)
	badRequest := func(t *testing.T, body string) error {
		var err sdkkonnecterrs.BadRequestError
		require.NoError(t, json.Unmarshal([]byte(body), &err))
		// Wrapped as the generated create functions do.
		return FailedKonnectOpError[configurationv1alpha1.EventGatewayVirtualClusterProducePolicy]{Op: CreateOp, Err: &err}
	}

	tests := []struct {
		name string
		// isCreateNameConflict calls isCreateNameConflict with the entity type
		// under test.
		isCreateNameConflict func(err error) bool
		err                  func(t *testing.T) error
		want                 bool
	}{
		{
			name: "Event Gateway produce policy: name must be unique",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewayVirtualClusterProducePolicy{}, err)
			},
			err:  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want: true,
		},
		{
			name: "Event Gateway listener policy: name must be unique",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewayListenerPolicy{}, err)
			},
			err:  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want: true,
		},
		{
			name:                 "Event Gateway: name must be unique",
			isCreateNameConflict: func(err error) bool { return isCreateNameConflict(&konnectv1alpha1.KonnectEventGateway{}, err) },
			err:                  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want:                 true,
		},
		{
			name: "Event Gateway backend cluster: name must be unique",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewayBackendCluster{}, err)
			},
			err:  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want: true,
		},
		{
			name:                 "Event Gateway listener: name must be unique",
			isCreateNameConflict: func(err error) bool { return isCreateNameConflict(&configurationv1alpha1.EventGatewayListener{}, err) },
			err:                  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want:                 true,
		},
		{
			name: "Event Gateway virtual cluster: name must be unique",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewayVirtualCluster{}, err)
			},
			err:  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want: true,
		},
		{
			name: "Event Gateway schema registry: name must be unique",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewaySchemaRegistry{}, err)
			},
			err:  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want: true,
		},
		{
			name: "Event Gateway data plane certificate: name must be unique",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewayDataPlaneCertificate{}, err)
			},
			err:  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want: true,
		},
		{
			name: "Event Gateway produce policy: other bad request",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewayVirtualClusterProducePolicy{}, err)
			},
			err:  func(t *testing.T) error { return badRequest(t, otherBadRequestBody) },
			want: false,
		},
		{
			name:                 "other entity type: name must be unique",
			isCreateNameConflict: func(err error) bool { return isCreateNameConflict(&configurationv1alpha1.KongService{}, err) },
			err:                  func(t *testing.T) error { return badRequest(t, nameMustBeUniqueBody) },
			want:                 false,
		},
		{
			name: "Event Gateway produce policy: not a bad request",
			isCreateNameConflict: func(err error) bool {
				return isCreateNameConflict(&configurationv1alpha1.EventGatewayVirtualClusterProducePolicy{}, err)
			},
			err:  func(*testing.T) error { return errors.New("some other error") },
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, tt.isCreateNameConflict(tt.err(t)))
		})
	}
}

func TestErrorIsServerError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "InternalError", err: &sdkkonnecterrs.InternalError{Status: 500}, want: true},
		{name: "InternalServerError", err: &sdkkonnecterrs.InternalServerError{Status: 500}, want: true},
		{name: "ServiceUnavailable", err: &sdkkonnecterrs.ServiceUnavailable{Status: 503}, want: true},
		{name: "NotAvailableError", err: &sdkkonnecterrs.NotAvailableError{Status: 503}, want: true},
		{name: "SDKError 500", err: &sdkkonnecterrs.SDKError{StatusCode: 500}, want: true},
		{name: "SDKError 502", err: &sdkkonnecterrs.SDKError{StatusCode: 502}, want: true},
		{name: "SDKError 504", err: &sdkkonnecterrs.SDKError{StatusCode: 504}, want: true},
		{name: "wrapped InternalError", err: fmt.Errorf("wrapped: %w", &sdkkonnecterrs.InternalError{Status: 500}), want: true},
		{name: "SDKError 499", err: &sdkkonnecterrs.SDKError{StatusCode: 499}, want: false},
		{name: "SDKError 400", err: &sdkkonnecterrs.SDKError{StatusCode: 400}, want: false},
		{name: "SDKError 429", err: &sdkkonnecterrs.SDKError{StatusCode: 429}, want: false},
		{name: "ForbiddenError", err: &sdkkonnecterrs.ForbiddenError{Status: 403}, want: false},
		{name: "generic error", err: errors.New("boom"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, ErrorIsServerError(tt.err))
		})
	}
}

func TestErrorWithTraceID(t *testing.T) {
	traceHeader := func(id string) http.Header {
		return http.Header{"X-Trace-Id": []string{id}}
	}
	sdkErr := &sdkkonnecterrs.SDKError{
		Message: "API error occurred", StatusCode: http.StatusBadRequest, Body: `{"message":"bad"}`,
		RawResponse: &http.Response{Header: traceHeader("0123abcd")},
	}

	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "SDKError",
			err:  sdkErr,
			want: sdkErr.Error() + " (trace ID: 0123abcd)",
		},
		{
			name: "typed error has no raw response",
			err:  &sdkkonnecterrs.ForbiddenError{Title: "Forbidden", Instance: "kong:trace:1"},
			want: (&sdkkonnecterrs.ForbiddenError{Title: "Forbidden", Instance: "kong:trace:1"}).Error(),
		},
		{
			name: "response validation error",
			err: &sdkkonnecterrs.ResponseValidationError{
				Message:     "response did not match the declared error schema",
				RawResponse: &http.Response{Header: traceHeader("0123abcd")},
			},
			want: (&sdkkonnecterrs.ResponseValidationError{
				Message: "response did not match the declared error schema",
			}).Error() + " (trace ID: 0123abcd)",
		},
		{
			name: "wrapped error",
			err:  fmt.Errorf("create failed: %w", sdkErr),
			want: "create failed: " + sdkErr.Error() + " (trace ID: 0123abcd)",
		},
		{
			name: "error that wraps several errors",
			err:  fmt.Errorf("lookup failed: %w, %w", errors.New("not found"), sdkErr),
			want: "lookup failed: not found, " + sdkErr.Error() + " (trace ID: 0123abcd)",
		},
		{
			name: "response without a trace ID",
			err:  &sdkkonnecterrs.SDKError{Message: "m", StatusCode: 500, RawResponse: &http.Response{Header: http.Header{}}},
			want: (&sdkkonnecterrs.SDKError{Message: "m", StatusCode: 500}).Error(),
		},
		{
			name: "error without a response",
			err:  &sdkkonnecterrs.SDKError{Message: "m", StatusCode: 500},
			want: (&sdkkonnecterrs.SDKError{Message: "m", StatusCode: 500}).Error(),
		},
		{
			name: "error that is not from the SDK",
			err:  errors.New("some other error"),
			want: "some other error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, errorWithTraceID(tt.err).Error())
		})
	}

	t.Run("nil error", func(t *testing.T) {
		require.NoError(t, errorWithTraceID(nil))
	})

	t.Run("keeps the error in the chain", func(t *testing.T) {
		got := errorWithTraceID(fmt.Errorf("create failed: %w", sdkErr))
		errSDK, ok := errors.AsType[*sdkkonnecterrs.SDKError](got)
		require.True(t, ok)
		require.Same(t, sdkErr, errSDK)
	})
}

// The trace ID is added for the logs only. The error that the function gets keeps its text
// and its instance, because the operator returns it and writes it to the condition after
// it cleared a copy.
func TestErrorWithTraceIDDoesNotChangeTheError(t *testing.T) {
	newHeader := func() http.Header {
		return http.Header{"X-Trace-Id": []string{"0123abcd"}}
	}
	withTraceHeader := func(cause error) error {
		return &sdkkonnecterrs.ResponseValidationError{
			Message:     "response did not match the declared error schema",
			RawResponse: &http.Response{Header: newHeader()},
			Cause:       cause,
		}
	}
	badRequest := withTraceHeader(&sdkkonnecterrs.BadRequestError{Title: "Bad Request", Instance: "kong:trace:1"})

	tests := []struct {
		name         string
		err          error
		wantInstance string
	}{
		{
			name:         "BadRequestError",
			err:          withTraceHeader(&sdkkonnecterrs.BadRequestError{Title: "Bad Request", Instance: "kong:trace:1"}),
			wantInstance: "kong:trace:1",
		},
		{
			name:         "ConflictError",
			err:          withTraceHeader(&sdkkonnecterrs.ConflictError{Title: "Conflict", Instance: "kong:trace:2"}),
			wantInstance: "kong:trace:2",
		},
		{
			name:         "NotFoundError",
			err:          withTraceHeader(&sdkkonnecterrs.NotFoundError{Title: "Not Found", Instance: "kong:trace:3"}),
			wantInstance: "kong:trace:3",
		},
		{
			name:         "BadRequestError in a deletion blocked error",
			err:          KonnectConfigStoreNotEmptyError{ConfigStoreID: "store-id", Err: badRequest},
			wantInstance: "kong:trace:1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.err.Error()

			got := errorWithTraceID(tt.err)

			require.Equal(t, before, tt.err.Error(), "the error must not change")
			require.Contains(t, tt.err.Error(), tt.wantInstance, "the error must keep its instance")
			require.Contains(t, got.Error(), "(trace ID: 0123abcd)")
		})
	}
}

func TestErrorWithTraceIDDoesNotAddATraceIDTwice(t *testing.T) {
	err := &sdkkonnecterrs.SDKError{
		Message: "API error occurred", StatusCode: http.StatusBadRequest,
		Body:        `{"instance":"0123abcd"}`,
		RawResponse: &http.Response{Header: http.Header{"X-Trace-Id": []string{"0123abcd"}}},
	}

	require.Equal(t, err.Error(), errorWithTraceID(err).Error())
}

func TestFailureStatusCode(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		err        error
		want       int
	}{
		{name: "keeps the status code of the caller", statusCode: http.StatusBadRequest, err: errors.New("x"), want: 400},
		{name: "keeps the status code of the caller for a rate limit error", statusCode: 429, err: &sdkkonnecterrs.SDKError{StatusCode: 429}, want: 429},
		{name: "RateLimited has no status code in the caller", err: &sdkkonnecterrs.RateLimited{}, want: http.StatusTooManyRequests},
		{name: "TooManyRequestsError has no status code in the caller", err: &sdkkonnecterrs.TooManyRequestsError{}, want: http.StatusTooManyRequests},
		{
			name: "ForbiddenError takes the status code from the error",
			err: fmt.Errorf(
				"update failed: %w",
				&sdkkonnecterrs.ForbiddenError{
					Title:  "Forbidden",
					Status: http.StatusForbidden,
				},
			),
			want: http.StatusForbidden,
		},
		{
			name: "NotFoundError takes the status code from the error",
			err: &sdkkonnecterrs.NotFoundError{
				Title:  "Not Found",
				Status: http.StatusNotFound,
			},
			want: http.StatusNotFound,
		},
		{
			name: "ResponseValidationError takes the status code from the error",
			err: &sdkkonnecterrs.ResponseValidationError{
				Message:    "response did not match the declared error schema",
				StatusCode: http.StatusBadGateway,
			},
			want: http.StatusBadGateway,
		},
		{name: "KonnectCPLegacyNotFoundError returns 404", err: &sdkkonnecterrs.KonnectCPLegacyNotFoundError{}, want: http.StatusNotFound},
		{name: "an error that is not a rate limit error stays 0", err: errors.New("x"), want: 0},
		{name: "a nil error stays 0", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, failureStatusCode(tt.statusCode, tt.err))
		})
	}
}
