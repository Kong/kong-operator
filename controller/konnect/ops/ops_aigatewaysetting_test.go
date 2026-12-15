package ops

import (
	"errors"
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	sdkkonnecterrs "github.com/Kong/sdk-konnect-go/models/sdkerrors"
	"github.com/Kong/sdk-konnect-go/test/mocks"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestDeleteAIGatewaySetting_OnlyResetsOwnedSettings(t *testing.T) {
	t.Parallel()

	readErr := errors.New("GET failed")
	for _, tt := range []struct {
		name        string
		response    *sdkkonnectops.GetAiGatewaySettingsResponse
		sdkErr      error
		expectedErr error
	}{
		{
			name: "unmanaged settings",
			response: &sdkkonnectops.GetAiGatewaySettingsResponse{
				AIGatewaySettings: &sdkkonnectcomp.AIGatewaySettings{
					Labels: map[string]string{"source": "external"},
				},
			},
		},
		{
			name: "settings owned by another object",
			response: &sdkkonnectops.GetAiGatewaySettingsResponse{
				AIGatewaySettings: &sdkkonnectcomp.AIGatewaySettings{
					Labels: map[string]string{KubernetesUIDLabelKey: "different-uid"},
				},
			},
		},
		{
			name:   "gateway not found",
			sdkErr: &sdkkonnecterrs.NotFoundError{},
		},
		{
			name:        "GET failure is returned for retry",
			sdkErr:      readErr,
			expectedErr: readErr,
		},
		{
			name:        "missing response body is returned for retry",
			response:    &sdkkonnectops.GetAiGatewaySettingsResponse{},
			expectedErr: ErrNilResponse,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			sdk := mocks.NewMockAIGatewaySettingsSDK(t)
			obj := testGeneratedAIGatewaySettingForSDKOps()
			obj.SetGatewayID("gateway-id")
			sdk.EXPECT().GetAiGatewaySettings(mock.Anything, obj.GetGatewayID(), (*sdkkonnectcomp.AIGatewaySettingsView)(nil)).
				Return(tt.response, tt.sdkErr).
				Once()

			err := deleteAIGatewaySetting(t.Context(), sdk, obj)
			if tt.expectedErr != nil {
				require.ErrorIs(t, err, tt.expectedErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
