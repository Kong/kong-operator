package gatewayapi

import (
	"errors"
	"slices"

	"sigs.k8s.io/gateway-api/pkg/features"

	"github.com/kong/kong-operator/v2/pkg/consts"
)

var (
	traditionalCompatibleRouterSupportedFeatures = slices.Clone(commonSupportedFeatures)

	expressionsRouterSupportedFeatures = append(slices.Clone(commonSupportedFeatures),
		// HTTPRoute extended.
		features.SupportHTTPRouteMethodMatching,
		features.SupportHTTPRouteQueryParamMatching,
	)
)

var commonSupportedFeatures = []features.FeatureName{
	// Core features.
	features.SupportGateway,
	features.SupportHTTPRoute,
	features.SupportTLSRoute,
	features.SupportTCPRoute,
	features.SupportGRPCRoute,
	features.SupportUDPRoute,
	features.SupportReferenceGrant,

	// Gateway extended.
	features.SupportGatewayAddressEmpty,
	features.SupportGatewayPort8080,
	features.SupportGatewayInfrastructure,

	// HTTPRoute extended.
	features.SupportHTTPRouteResponseHeaderModification,
	features.SupportHTTPRoutePathRewrite,
	features.SupportHTTPRouteHostRewrite,
	features.SupportHTTPRouteBackendTimeout,
	// Kong Gateway retries transport-level failures (connection errors) through
	// the Service retries setting. It does not retry on HTTP response status
	// codes, so HTTPRouteRetryCodes is intentionally not advertised.
	features.SupportHTTPRouteRetryConnectionError,

	// TLSRoute extended.
	features.SupportTLSRouteModeTerminate,
	// TODO: support multiple TLSRoute modes on the same port:
	// https://github.com/Kong/kong-operator/issues/3511
	// features.SupportTLSRouteModeMixed,
}

// GetSupportedFeatures returns the supported features for the router type and gateway mode.
func GetSupportedFeatures(routerType consts.RouterFlavor, isHybrid bool) ([]features.FeatureName, error) {
	// Return a clone so callers cannot mutate the package-level slices
	// (e.g. via slices.Sort), which are shared across all callers and would
	// otherwise cause data races.
	switch routerType {
	case consts.RouterFlavorTraditionalCompatible:
		supportedFeatures := slices.Clone(traditionalCompatibleRouterSupportedFeatures)
		if isHybrid {
			supportedFeatures = append(supportedFeatures, features.SupportHTTPRouteMethodMatching)
		} else {
			supportedFeatures = append(supportedFeatures, features.SupportListenerSet)
		}
		return supportedFeatures, nil
	case consts.RouterFlavorExpressions:
		supportedFeatures := slices.Clone(expressionsRouterSupportedFeatures)
		if !isHybrid {
			supportedFeatures = append(supportedFeatures, features.SupportListenerSet)
		}
		return supportedFeatures, nil
	default:
		return nil, errors.New("unsupported router type")
	}
}
