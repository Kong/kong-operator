package konnectother

import (
	"encoding/json"
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	apiwatch "k8s.io/apimachinery/pkg/watch"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// actorsOf returns config.principals.actors of the openid-connect auth strategy
// in the JSON form of an SDK request, or nil when the request has none.
func actorsOf(t *testing.T, req any) map[string]any {
	t.Helper()

	body, err := json.Marshal(req)
	require.NoError(t, err)
	var decoded struct {
		Config struct {
			Principals struct {
				Actors map[string]any `json:"actors"`
			} `json:"principals"`
		} `json:"config"`
	}
	require.NoError(t, json.Unmarshal(body, &decoded))
	return decoded.Config.Principals.Actors
}

// actorSources returns the sources of the actors as maps.
func actorSources(actors map[string]any) []map[string]any {
	raw, _ := actors["sources"].([]any)
	sources := make([]map[string]any, 0, len(raw))
	for _, s := range raw {
		m, ok := s.(map[string]any)
		if !ok {
			return nil
		}
		sources = append(sources, m)
	}
	return sources
}

// hasExpectedActors reports whether actors carries all three kinds of actor
// sources converted to the Konnect wire format: a bool `enabled`, snake_case
// keys, and a `claim` source that kept its type next to its claim path.
func hasExpectedActors(actors map[string]any, principalBy string) bool {
	sources := actorSources(actors)
	if actors["enabled"] != true || actors["principal_by"] != principalBy || len(sources) != 3 {
		return false
	}
	claim, _ := sources[1]["claim"].([]any)
	return sources[0]["type"] == "act_chain" && sources[0]["max_depth"] == float64(3) &&
		sources[1]["type"] == "claim" && len(claim) == 2 && claim[0] == "act" && claim[1] == "sub" &&
		sources[2]["type"] == "client_id"
}

// TestAIGatewayAuthStrategyPrincipalsActors checks that the openid-connect
// principals.actors reach Konnect in the wire format of the SDK, on create and
// on update. A {type: claim, claim: [...]} source used to be collapsed to the
// bare claim path by the union flattening, which failed the conversion.
func TestAIGatewayAuthStrategyPrincipalsActors(t *testing.T) {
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
			konnect.WithKonnectEntitySyncPeriod[aiconfigurationv1alpha1.AIGatewayAuthStrategy](consts.KonnectInfiniteSyncTime),
			konnect.WithMetricRecorder[aiconfigurationv1alpha1.AIGatewayAuthStrategy](&metricsmocks.MockRecorder{}),
		),
	)

	t.Log("Setting up clients")
	cl, err := client.NewWithWatch(mgr.GetConfig(), client.Options{
		Scheme: scheme.Get(),
	})
	require.NoError(t, err)
	clientNamespaced := client.NewNamespacedClient(mgr.GetClient(), ns.Name)

	t.Log("Creating KonnectAPIAuthConfiguration and parent KonnectAIGateway")
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, clientNamespaced)
	gateway := deploy.KonnectAIGateway(t, ctx, clientNamespaced, apiAuth)

	const (
		konnectAIGatewayID = "ai-gw-cp-actors-12345"
		strategyID         = "ai-auth-strategy-actors-12345"
		initialPrincipalBy = "initial-identity"
		updatedPrincipalBy = "updated-identity"
	)
	updateKonnectAIGatewayStatusWithProgrammed(t, ctx, clientNamespaced, gateway, konnectAIGatewayID)

	response := sdkkonnectcomp.CreateAIGatewayAuthStrategyOpenidConnect(sdkkonnectcomp.AIGatewayAuthStrategyOpenIDConnectResponse{ID: strategyID})

	t.Log("Setting up SDK expectations on AIGatewayAuthStrategy creation")
	sdk.AIGatewayAuthStrategiesSDK.EXPECT().
		CreateAiGatewayAuthStrategy(mock.Anything, konnectAIGatewayID, mock.MatchedBy(func(req sdkkonnectcomp.CreateAIGatewayAuthStrategyRequest) bool {
			return hasExpectedActors(actorsOf(t, req), initialPrincipalBy)
		})).
		Return(&sdkkonnectops.CreateAiGatewayAuthStrategyResponse{AIGatewayAuthStrategy: &response}, nil)

	// A reconcile running on a stale cache right after creation can reach
	// ops.Update with the unchanged spec. Absorb it: the real update below
	// carries updatedPrincipalBy and is asserted by its own expectation.
	sdk.AIGatewayAuthStrategiesSDK.EXPECT().
		UpdateAiGatewayAuthStrategy(mock.Anything, mock.MatchedBy(func(req sdkkonnectops.UpdateAiGatewayAuthStrategyRequest) bool {
			return hasExpectedActors(actorsOf(t, req.UpdateAIGatewayAuthStrategyRequest), initialPrincipalBy)
		})).
		Return(&sdkkonnectops.UpdateAiGatewayAuthStrategyResponse{AIGatewayAuthStrategy: &response}, nil).
		Maybe()

	w := envtest.SetupWatch[aiconfigurationv1alpha1.AIGatewayAuthStrategyList](t, ctx, cl, client.InNamespace(ns.Name))

	t.Log("Creating AIGatewayAuthStrategy with principals.actors")
	strategy := &aiconfigurationv1alpha1.AIGatewayAuthStrategy{
		Name: "oidc-actors", Namespace: ns.Name,
		Spec: aiconfigurationv1alpha1.AIGatewayAuthStrategySpec{
			AIGatewayRef: aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: gateway.Name},
			},
			APISpec: aiconfigurationv1alpha1.AIGatewayAuthStrategyAPISpec{
				AIGatewayAuthStrategyConfig: &aiconfigurationv1alpha1.AIGatewayAuthStrategyConfig{
					Type: aiconfigurationv1alpha1.AIGatewayAuthStrategyConfigTypeOpenIDConnect,
					OpenIDConnect: &aiconfigurationv1alpha1.AIGatewayAuthStrategyOpenIDConnect{
						Name:        "oidc-actors",
						DisplayName: "OIDC with actors",
						Config: aiconfigurationv1alpha1.AIGatewayAuthStrategyOpenIDConnectConfig{
							Issuer:          "https://idp.example.com/.well-known/openid-configuration",
							CacheTokensSalt: "salt",
							ClientID:        []string{"client-id"},
							ClientSecret: []aiconfigurationv1alpha1.SensitiveDataSource{
								{Type: aiconfigurationv1alpha1.SensitiveDataSourceTypeInline, Value: new("client-secret")},
							},
							Principals: aiconfigurationv1alpha1.AIGatewayAuthStrategyOpenIDConnectConfigPrincipals{
								Enabled: "Enabled",
								Actors: aiconfigurationv1alpha1.AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActors{
									Enabled:     "Enabled",
									PrincipalBy: initialPrincipalBy,
									Sources: []aiconfigurationv1alpha1.AIGatewayAuthStrategyOpenIDConnectConfigPrincipalsActorsSources{
										{Type: "act_chain", MaxDepth: 3},
										{Type: "claim", Claim: []string{"act", "sub"}},
										{Type: "client_id"},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	require.NoError(t, clientNamespaced.Create(ctx, strategy))

	t.Log("Waiting for AIGatewayAuthStrategy to be programmed")
	envtest.WatchFor(t, ctx, w, apiwatch.Modified,
		envtest.AssertsAnd(
			envtest.ObjectMatchesName(strategy),
			envtest.ObjectMatchesKonnectID[*aiconfigurationv1alpha1.AIGatewayAuthStrategy](strategyID),
			envtest.ObjectHasConditionProgrammedSetToTrue[*aiconfigurationv1alpha1.AIGatewayAuthStrategy](),
		),
		"AIGatewayAuthStrategy didn't get Programmed status condition and Konnect ID",
	)
	envtest.EventuallyAssertSDKExpectations(t, sdk.AIGatewayAuthStrategiesSDK, consts.WaitTime, consts.TickTime)

	t.Log("Setting up SDK expectations on AIGatewayAuthStrategy update")
	sdk.AIGatewayAuthStrategiesSDK.EXPECT().
		UpdateAiGatewayAuthStrategy(mock.Anything, mock.MatchedBy(func(req sdkkonnectops.UpdateAiGatewayAuthStrategyRequest) bool {
			return req.GatewayID == konnectAIGatewayID &&
				req.AuthStrategyIDOrName == strategyID &&
				hasExpectedActors(actorsOf(t, req.UpdateAIGatewayAuthStrategyRequest), updatedPrincipalBy)
		})).
		Return(&sdkkonnectops.UpdateAiGatewayAuthStrategyResponse{AIGatewayAuthStrategy: &response}, nil)

	t.Log("Patching AIGatewayAuthStrategy")
	toPatch := strategy.DeepCopy()
	toPatch.Spec.APISpec.OpenIDConnect.Config.Principals.Actors.PrincipalBy = updatedPrincipalBy
	require.NoError(t, clientNamespaced.Patch(ctx, toPatch, client.MergeFrom(strategy)))

	envtest.EventuallyAssertSDKExpectations(t, sdk.AIGatewayAuthStrategiesSDK, consts.WaitTime, consts.TickTime)

	t.Log("Setting up SDK expectations on AIGatewayAuthStrategy deletion")
	sdk.AIGatewayAuthStrategiesSDK.EXPECT().
		DeleteAiGatewayAuthStrategy(mock.Anything, konnectAIGatewayID, strategyID).
		Return(&sdkkonnectops.DeleteAiGatewayAuthStrategyResponse{}, nil)
	require.NoError(t, clientNamespaced.Delete(ctx, toPatch))
	envtest.EventuallyAssertSDKExpectations(t, sdk.AIGatewayAuthStrategiesSDK, consts.WaitTime, consts.TickTime)
}
