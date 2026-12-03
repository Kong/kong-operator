package crdsvalidation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	common "github.com/kong/kong-operator/v2/test/crdsvalidation/common"
	"github.com/kong/kong-operator/v2/test/envtest"
)

// validAIGatewayMCPServer returns a minimal, valid AIGatewayMCPServer using the
// "listener" deployment mode, which has the shallowest required-field tree of
// the five discriminated union variants (no required nested Config fields).
func validAIGatewayMCPServer(ns string) *aiconfigurationv1alpha1.AIGatewayMCPServer {
	return &aiconfigurationv1alpha1.AIGatewayMCPServer{
		Kind:       "AIGatewayMCPServer",
		APIVersion: aiconfigurationv1alpha1.GroupVersion.String(),
		ObjectMeta: common.CommonObjectMeta(ns),
		Spec: aiconfigurationv1alpha1.AIGatewayMCPServerSpec{
			AIGatewayRef: aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{
					Name: "test-ai-gateway",
				},
			},
			APISpec: aiconfigurationv1alpha1.AIGatewayMCPServerAPISpec{
				AIGatewayMCPServerConfig: &aiconfigurationv1alpha1.AIGatewayMCPServerConfig{
					Type: aiconfigurationv1alpha1.AIGatewayMCPServerConfigTypeListener,
					Listener: &aiconfigurationv1alpha1.AIGatewayMCPServerListener{
						Name:        "test-mcp-server",
						DisplayName: "Test MCP Server",
						Sources:     []aiconfigurationv1alpha1.AIGatewayMCPServerRef{{Name: "test-source"}},
						Access: &aiconfigurationv1alpha1.AIGatewayMCPServerListenerAccess{
							AclAttributeType: aiconfigurationv1alpha1.AIGatewayMCPServerListenerAccessTypeConsumer,
							Consumer:         &aiconfigurationv1alpha1.AIGatewayMCPServerListenerConsumer{},
						},
						Config: aiconfigurationv1alpha1.AIGatewayMCPServerListenerConfig{
							Route: aiconfigurationv1alpha1.AIGatewayMCPServerRouteWithMatcher{
								Paths: []string{"/mcp"},
							},
						},
					},
				},
			},
		},
	}
}

func TestAIGatewayMCPServer(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	scheme := scheme.Get()
	cfg, ns := envtest.Setup(t, ctx, scheme)

	t.Run("aiGatewayRef validation", func(t *testing.T) {
		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayMCPServer]{
			{
				Name:       "namespacedRef is accepted",
				TestObject: validAIGatewayMCPServer(ns.Name),
			},
			{
				Name: "deprecated type namespacedRef is accepted for backward compatibility",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					//nolint:staticcheck // SA1019: deliberately set the deprecated field to verify backward compatibility.
					obj.Spec.AIGatewayRef.Type = aiconfigurationv1alpha1.AIGatewayRefTypeNamespacedRef
					return obj
				}(),
			},
			{
				Name: "namespacedRef is required",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{}
					return obj
				}(),
				ExpectedErrorMessage: new("spec.aiGatewayRef: Required value"),
			},
			{
				Name: "unknown kind is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Kind: "NotARealKind",
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				ExpectedErrorMessage: new("spec.aiGatewayRef.kind"),
			},
			{
				Name: "unknown group is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: "not-a-real-group",
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				ExpectedErrorMessage: new("spec.aiGatewayRef.group"),
			},
			{
				Name: "OnPremAIGateway kind with aigateway.konghq.com group is accepted",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: aiconfigurationv1alpha1.AIGatewayRefGroupOnPrem,
						Kind:  aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
			},
			{
				Name: "OnPremAIGateway kind without group is rejected (group defaults to konnect.konghq.com)",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Kind: aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				ExpectedErrorMessage: new("group must be aigateway.konghq.com when kind is OnPremAIGateway"),
			},
			{
				Name: "OnPremAIGateway kind with explicit konnect.konghq.com group is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: aiconfigurationv1alpha1.AIGatewayRefGroupKonnect,
						Kind:  aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				ExpectedErrorMessage: new("group must be aigateway.konghq.com when kind is OnPremAIGateway"),
			},
			{
				Name: "KonnectAIGateway kind with aigateway.konghq.com group is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: aiconfigurationv1alpha1.AIGatewayRefGroupOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				ExpectedErrorMessage: new("group must be aigateway.konghq.com when kind is OnPremAIGateway"),
			},
			{
				Name: "repointing from KonnectAIGateway to OnPremAIGateway is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				Update: func(obj *aiconfigurationv1alpha1.AIGatewayMCPServer) {
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: aiconfigurationv1alpha1.AIGatewayRefGroupOnPrem,
						Kind:  aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
				},
				ExpectedUpdateErrorMessage: new("repointing an entity between KonnectAIGateway and OnPremAIGateway is forbidden"),
			},
			{
				Name: "repointing from OnPremAIGateway to KonnectAIGateway is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: aiconfigurationv1alpha1.AIGatewayRefGroupOnPrem,
						Kind:  aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				Update: func(obj *aiconfigurationv1alpha1.AIGatewayMCPServer) {
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
				},
				ExpectedUpdateErrorMessage: new("repointing an entity between KonnectAIGateway and OnPremAIGateway is forbidden"),
			},
			{
				Name: "repointing to a different OnPremAIGateway is accepted",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: aiconfigurationv1alpha1.AIGatewayRefGroupOnPrem,
						Kind:  aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "test-ai-gateway",
						},
					}
					return obj
				}(),
				Update: func(obj *aiconfigurationv1alpha1.AIGatewayMCPServer) {
					obj.Spec.AIGatewayRef = aiconfigurationv1alpha1.AIGatewayRef{
						Group: aiconfigurationv1alpha1.AIGatewayRefGroupOnPrem,
						Kind:  aiconfigurationv1alpha1.AIGatewayRefKindOnPrem,
						NamespacedRef: &commonv1alpha1.NamespacedRef{
							Name: "another-ai-gateway",
						},
					}
				},
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("apiSpec.type discriminator validation", func(t *testing.T) {
		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayMCPServer]{
			{
				Name: "invalid type value is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.APISpec.Type = "not-a-real-type"
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.type"),
			},
			{
				Name:       "conversion-only is accepted",
				TestObject: validAIGatewayMCPServerConversionOnly(ns.Name),
			},
			{
				Name:       "conversion-listener is accepted",
				TestObject: validAIGatewayMCPServerConversionListener(ns.Name),
			},
			{
				Name:       "listener is accepted",
				TestObject: validAIGatewayMCPServer(ns.Name),
			},
			{
				Name:       "passthrough-listener is accepted",
				TestObject: validAIGatewayMCPServerPassthroughListener(ns.Name),
			},
			{
				Name:       "upstream-server is accepted",
				TestObject: validAIGatewayMCPServerUpstreamServer(ns.Name),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("required field validation", func(t *testing.T) {
		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayMCPServer]{
			{
				Name: "missing listener.name is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.APISpec.Listener.Name = ""
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.listener.name"),
			},
			{
				Name: "missing listener.displayName is rejected",
				TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
					obj := validAIGatewayMCPServer(ns.Name)
					obj.Spec.APISpec.Listener.DisplayName = ""
					return obj
				}(),
				ExpectedErrorMessage: new("spec.apiSpec.listener.displayName"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("rate limiting validation", func(t *testing.T) {
		limits := []aiconfigurationv1alpha1.AIGatewayMCPServerRateLimit{
			{Method: "tools/call", Limit: 100, WindowSize: 60},
			{Tool: "test-tool", Limit: 10, WindowSize: 1},
		}
		conversionListener := func(limits ...aiconfigurationv1alpha1.AIGatewayMCPServerRateLimit) *aiconfigurationv1alpha1.AIGatewayMCPServer {
			obj := validAIGatewayMCPServerConversionListener(ns.Name)
			obj.Spec.APISpec.ConversionListener.RateLimiting = aiconfigurationv1alpha1.AIGatewayMCPServerRateLimiting{Limits: limits}
			return obj
		}
		passthroughListener := func(limits ...aiconfigurationv1alpha1.AIGatewayMCPServerRateLimit) *aiconfigurationv1alpha1.AIGatewayMCPServer {
			obj := validAIGatewayMCPServerPassthroughListener(ns.Name)
			obj.Spec.APISpec.PassthroughListener.RateLimiting = aiconfigurationv1alpha1.AIGatewayMCPServerRateLimiting{Limits: limits}
			return obj
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayMCPServer]{
			{
				Name:       "conversion-listener with method and tool limits is accepted",
				TestObject: conversionListener(limits...),
			},
			{
				Name:       "passthrough-listener with method and tool limits is accepted",
				TestObject: passthroughListener(limits...),
			},
			{
				Name:                 "conversion-listener limit of 0 is rejected",
				TestObject:           conversionListener(aiconfigurationv1alpha1.AIGatewayMCPServerRateLimit{Method: "tools/call", Limit: 0, WindowSize: 60}),
				ExpectedErrorMessage: new("spec.apiSpec.conversion-listener.rateLimiting.limits[0].limit"),
			},
			{
				Name:                 "passthrough-listener limit above the maximum is rejected",
				TestObject:           passthroughListener(aiconfigurationv1alpha1.AIGatewayMCPServerRateLimit{Method: "tools/call", Limit: 2147483647, WindowSize: 60}),
				ExpectedErrorMessage: new("spec.apiSpec.passthrough-listener.rateLimiting.limits[0].limit"),
			},
			{
				Name:                 "conversion-listener tool name with invalid characters is rejected",
				TestObject:           conversionListener(aiconfigurationv1alpha1.AIGatewayMCPServerRateLimit{Tool: "bad name", Limit: 1, WindowSize: 60}),
				ExpectedErrorMessage: new("spec.apiSpec.conversion-listener.rateLimiting.limits[0].tool"),
			},
			{
				Name:                 "passthrough-listener missing windowSize is rejected",
				TestObject:           passthroughListener(aiconfigurationv1alpha1.AIGatewayMCPServerRateLimit{Method: "tools/call", Limit: 1}),
				ExpectedErrorMessage: new("spec.apiSpec.passthrough-listener.rateLimiting.limits[0].windowSize"),
			},
		}.RunWithConfig(t, cfg, scheme)
	})

	t.Run("url and targets validation", func(t *testing.T) {
		targets := []aiconfigurationv1alpha1.AIGatewayUpstreamTarget{
			{Address: "mcp-one:8080", Weight: new(100)},
			{Address: "mcp-two:8080", Failover: new("Enabled")},
		}
		conversionListener := func(mutate func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig)) *aiconfigurationv1alpha1.AIGatewayMCPServer {
			obj := validAIGatewayMCPServerConversionListener(ns.Name)
			mutate(&obj.Spec.APISpec.ConversionListener.Config)
			return obj
		}

		common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayMCPServer]{
			{
				Name: "conversion-listener with targets only is accepted",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.URL = ""
					cfg.Targets = targets
				}),
			},
			{
				Name: "conversion-listener with both url and targets is rejected",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.Targets = targets
				}),
				ExpectedErrorMessage: new("exactly one of url and targets must be set"),
			},
			{
				Name: "conversion-listener with neither url nor targets is rejected",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.URL = ""
				}),
				ExpectedErrorMessage: new("exactly one of url and targets must be set"),
			},
			{
				Name: "conversion-listener with an empty targets list is rejected",
				// The typed client drops an empty list (omitempty), so the
				// create re-enters with neither field set and the
				// exactly-one rule fires first.
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.URL = ""
					cfg.Targets = []aiconfigurationv1alpha1.AIGatewayUpstreamTarget{}
				}),
				ExpectedErrorMessage: new("exactly one of url and targets must be set"),
			},
			{
				Name: "conversion-listener path without targets is rejected",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.Path = "/mcp"
				}),
				ExpectedErrorMessage: new("balancer, protocol, and path are only valid with targets"),
			},
			{
				Name: "conversion-listener balancer without targets is rejected",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.Balancer = &aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancer{
						Algorithm:  aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancerTypeRoundRobin,
						RoundRobin: &aiconfigurationv1alpha1.AIGatewayUpstreamBalancerRoundRobinConfig{},
					}
				}),
				ExpectedErrorMessage: new("balancer, protocol, and path are only valid with targets"),
			},
			{
				Name: "conversion-listener failover targets with consistent-hashing are rejected",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.URL = ""
					cfg.Targets = targets
					cfg.Balancer = &aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancer{
						Algorithm:         aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancerTypeConsistentHashing,
						ConsistentHashing: &aiconfigurationv1alpha1.AIGatewayUpstreamBalancerConsistentHashingConfig{HashOnHeader: "x-user-id"},
					}
				}),
				ExpectedErrorMessage: new("failover targets are not supported with the consistent-hashing algorithm"),
			},
			{
				Name: "conversion-listener with failover disabled and consistent-hashing is accepted",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.URL = ""
					cfg.Targets = []aiconfigurationv1alpha1.AIGatewayUpstreamTarget{
						{Address: "mcp-one:8080", Weight: new(100)},
						{Address: "mcp-two:8080", Failover: new("Disabled")},
					}
					cfg.Balancer = &aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancer{
						Algorithm:         aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancerTypeConsistentHashing,
						ConsistentHashing: &aiconfigurationv1alpha1.AIGatewayUpstreamBalancerConsistentHashingConfig{HashOnHeader: "x-user-id"},
					}
				}),
			},
			{
				Name: "conversion-listener failover targets with round-robin are accepted",
				TestObject: conversionListener(func(cfg *aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig) {
					cfg.URL = ""
					cfg.Targets = targets
					cfg.Balancer = &aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancer{
						Algorithm:  aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfigBalancerTypeRoundRobin,
						RoundRobin: &aiconfigurationv1alpha1.AIGatewayUpstreamBalancerRoundRobinConfig{},
					}
				}),
			},
		}.RunWithConfig(t, cfg, scheme)

		// The typed client drops an empty list (omitempty), so an explicit
		// empty targets list only reaches the API from a raw object:
		// exercise the minItems constraint there.
		cl, err := client.New(cfg, client.Options{Scheme: scheme})
		require.NoError(t, err)
		mcpServer := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": aiconfigurationv1alpha1.GroupVersion.String(),
			"kind":       "AIGatewayMCPServer",
			"metadata": map[string]any{
				"name":      "mcp-server-empty-targets",
				"namespace": ns.Name,
			},
			"spec": map[string]any{
				"aiGatewayRef": map[string]any{
					"namespacedRef": map[string]any{"name": "test-ai-gateway"},
				},
				"apiSpec": map[string]any{
					"type": "conversion-listener",
					"conversion-listener": map[string]any{
						"name":        "empty-targets-mcp",
						"displayName": "Empty Targets MCP",
						"config": map[string]any{
							"targets": []any{},
							"route":   map[string]any{"paths": []any{"/mcp"}},
						},
						"tools": []any{
							map[string]any{"name": "search_flights", "description": "Search flights", "method": "GET", "path": "/flights"},
						},
					},
				},
			},
		}}
		err = cl.Create(t.Context(), mcpServer)
		require.ErrorContains(t, err, "should have at least 1 items")
	})

	// Tool names must match ^[A-Za-z0-9._-]+$ and be at most 128 characters
	// long, for both conversion tools and upstream tools.
	t.Run("tool name validation", func(t *testing.T) {
		longName := strings.Repeat("a", 129)

		t.Run("conversion tools", func(t *testing.T) {
			common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayMCPServer]{
				{
					Name: "conversion-only tool name of 128 characters is accepted",
					TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
						obj := validAIGatewayMCPServerConversionOnly(ns.Name)
						obj.Spec.APISpec.ConversionOnly.Tools[0].Name = strings.Repeat("a", 128)
						return obj
					}(),
				},
				{
					Name: "conversion-only tool name with invalid characters is rejected",
					TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
						obj := validAIGatewayMCPServerConversionOnly(ns.Name)
						obj.Spec.APISpec.ConversionOnly.Tools[0].Name = "bad/name"
						return obj
					}(),
					ExpectedErrorMessage: new("spec.apiSpec.conversion-only.tools[0].name in body should match"),
				},
				{
					Name: "conversion-only tool name longer than 128 characters is rejected",
					TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
						obj := validAIGatewayMCPServerConversionOnly(ns.Name)
						obj.Spec.APISpec.ConversionOnly.Tools[0].Name = longName
						return obj
					}(),
					// Keep the expected suffix version-agnostic: the apiserver's
					// maxLength wording differs across Kubernetes versions
					// ("may not be longer than 128" before, "may not be more
					// than 128 bytes" later) - same pattern as
					// gatewayconfiguration_v2_test.go.
					ExpectedErrorMessage: new("spec.apiSpec.conversion-only.tools[0].name: Too long: may not be"),
				},
				{
					Name: "conversion-listener tool name with invalid characters is rejected",
					TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
						obj := validAIGatewayMCPServerConversionListener(ns.Name)
						obj.Spec.APISpec.ConversionListener.Tools[0].Name = "bad name"
						return obj
					}(),
					ExpectedErrorMessage: new("spec.apiSpec.conversion-listener.tools[0].name in body should match"),
				},
			}.RunWithConfig(t, cfg, scheme)
		})

		t.Run("upstream tools", func(t *testing.T) {
			common.TestCasesGroup[*aiconfigurationv1alpha1.AIGatewayMCPServer]{
				{
					Name: "upstream-server tool name of 128 characters is accepted",
					TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
						obj := validAIGatewayMCPServerUpstreamServer(ns.Name)
						obj.Spec.APISpec.UpstreamServer.Tools = []aiconfigurationv1alpha1.AIGatewayMCPUpstreamTool{
							{Name: strings.Repeat("a", 128)},
						}
						return obj
					}(),
				},
				{
					Name: "upstream-server tool name with invalid characters is rejected",
					TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
						obj := validAIGatewayMCPServerUpstreamServer(ns.Name)
						obj.Spec.APISpec.UpstreamServer.Tools = []aiconfigurationv1alpha1.AIGatewayMCPUpstreamTool{
							{Name: "bad/name"},
						}
						return obj
					}(),
					ExpectedErrorMessage: new("spec.apiSpec.upstream-server.tools[0].name in body should match"),
				},
				{
					Name: "upstream-server tool name longer than 128 characters is rejected",
					TestObject: func() *aiconfigurationv1alpha1.AIGatewayMCPServer {
						obj := validAIGatewayMCPServerUpstreamServer(ns.Name)
						obj.Spec.APISpec.UpstreamServer.Tools = []aiconfigurationv1alpha1.AIGatewayMCPUpstreamTool{
							{Name: longName},
						}
						return obj
					}(),
					// Version-agnostic suffix, see the conversion-only case above.
					ExpectedErrorMessage: new("spec.apiSpec.upstream-server.tools[0].name: Too long: may not be"),
				},
			}.RunWithConfig(t, cfg, scheme)
		})
	})
}

func validAIGatewayMCPServerConversionOnly(ns string) *aiconfigurationv1alpha1.AIGatewayMCPServer {
	obj := validAIGatewayMCPServer(ns)
	obj.Spec.APISpec.AIGatewayMCPServerConfig = &aiconfigurationv1alpha1.AIGatewayMCPServerConfig{
		Type: aiconfigurationv1alpha1.AIGatewayMCPServerConfigTypeConversionOnly,
		ConversionOnly: &aiconfigurationv1alpha1.AIGatewayMCPServerConversionOnly{
			Name:        "test-mcp-server-conversion-only",
			DisplayName: "Test MCP Server Conversion Only",
			Config: aiconfigurationv1alpha1.AIGatewayMCPServerWithUpstreamNoProxyConfigNoServerConfig{
				URL: "https://example.com/mcp",
			},
			Tools: []aiconfigurationv1alpha1.AIGatewayMCPConversionTool{
				{
					Name:        "test-tool",
					Description: "test-tool-description",
					Method:      "GET",
				},
			},
		},
	}
	return obj
}

func validAIGatewayMCPServerConversionListener(ns string) *aiconfigurationv1alpha1.AIGatewayMCPServer {
	obj := validAIGatewayMCPServer(ns)
	obj.Spec.APISpec.AIGatewayMCPServerConfig = &aiconfigurationv1alpha1.AIGatewayMCPServerConfig{
		Type: aiconfigurationv1alpha1.AIGatewayMCPServerConfigTypeConversionListener,
		ConversionListener: &aiconfigurationv1alpha1.AIGatewayMCPServerConversionListener{
			Name:        "test-mcp-server-conversion-listener",
			DisplayName: "Test MCP Server Conversion Listener",
			Access: &aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerAccess{
				AclAttributeType: aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerAccessTypeConsumer,
				Consumer:         &aiconfigurationv1alpha1.AIGatewayMCPServerListenerConsumer{},
			},
			Config: aiconfigurationv1alpha1.AIGatewayMCPServerConversionListenerConfig{
				URL:   "https://example.com/mcp",
				Route: aiconfigurationv1alpha1.AIGatewayMCPServerRouteWithMatcher{Paths: []string{"/mcp"}},
			},
			Tools: []aiconfigurationv1alpha1.AIGatewayMCPConversionTool{
				{
					Name:        "test-tool",
					Description: "test-tool-description",
					Method:      "GET",
				},
			},
		},
	}
	return obj
}

func validAIGatewayMCPServerPassthroughListener(ns string) *aiconfigurationv1alpha1.AIGatewayMCPServer {
	obj := validAIGatewayMCPServer(ns)
	obj.Spec.APISpec.AIGatewayMCPServerConfig = &aiconfigurationv1alpha1.AIGatewayMCPServerConfig{
		Type: aiconfigurationv1alpha1.AIGatewayMCPServerConfigTypePassthroughListener,
		PassthroughListener: &aiconfigurationv1alpha1.AIGatewayMCPServerPassthroughListener{
			Name:        "test-mcp-server-passthrough-listener",
			DisplayName: "Test MCP Server Passthrough Listener",
			Access: &aiconfigurationv1alpha1.AIGatewayMCPServerPassthroughListenerAccess{
				AclAttributeType: aiconfigurationv1alpha1.AIGatewayMCPServerPassthroughListenerAccessTypeConsumer,
				Consumer:         &aiconfigurationv1alpha1.AIGatewayMCPServerListenerConsumer{},
			},
			Config: aiconfigurationv1alpha1.AIGatewayMCPServerWithUpstreamConfig{
				URL:   "https://example.com/mcp",
				Route: aiconfigurationv1alpha1.AIGatewayMCPServerRouteWithMatcher{Paths: []string{"/mcp"}},
			},
		},
	}
	return obj
}

func validAIGatewayMCPServerUpstreamServer(ns string) *aiconfigurationv1alpha1.AIGatewayMCPServer {
	obj := validAIGatewayMCPServer(ns)
	obj.Spec.APISpec.AIGatewayMCPServerConfig = &aiconfigurationv1alpha1.AIGatewayMCPServerConfig{
		Type: aiconfigurationv1alpha1.AIGatewayMCPServerConfigTypeUpstreamServer,
		UpstreamServer: &aiconfigurationv1alpha1.AIGatewayMCPServerUpstreamServer{
			Name:        "test-mcp-server-upstream-server",
			DisplayName: "Test MCP Server Upstream Server",
			Config: aiconfigurationv1alpha1.AIGatewayMCPServerUpstreamServerConfig{
				URL:                  "https://example.com/mcp",
				Route:                aiconfigurationv1alpha1.AIGatewayMCPServerRouteWithMatcher{Paths: []string{"/mcp"}},
				ToolsCacheTtlSeconds: 60,
			},
		},
	}
	return obj
}
