package builder

import (
	"regexp"
	"testing"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

func TestKongRouteBuilder_NewKongRoute(t *testing.T) {
	builder := NewKongRoute()

	assert.NotNil(t, builder)
	assert.NotNil(t, builder.errors)
	assert.Empty(t, builder.errors)
	assert.Equal(t, configurationv1alpha1.KongRoute{}, builder.route)
}

func TestKongRouteBuilder_WithHosts(t *testing.T) {
	tests := []struct {
		name     string
		hosts    []string
		expected []string
	}{
		{
			name:     "single host",
			hosts:    []string{"example.com"},
			expected: []string{"example.com"},
		},
		{
			name:     "multiple hosts",
			hosts:    []string{"example.com", "api.example.com"},
			expected: []string{"example.com", "api.example.com"},
		},
		{
			name:     "empty hosts",
			hosts:    []string{},
			expected: nil,
		},
		{
			name:     "nil hosts",
			hosts:    nil,
			expected: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := NewKongRoute().WithHosts(tt.hosts)

			route, err := builder.Build()
			require.NoError(t, err)
			assert.Equal(t, tt.expected, route.Spec.Hosts)
		})
	}
}

func TestKongRouteBuilder_WithHosts_Chainable(t *testing.T) {
	builder := NewKongRoute().
		WithHosts([]string{"example.com"}).
		WithHosts([]string{"api.example.com", "test.example.com"})

	route, err := builder.Build()
	require.NoError(t, err)
	expected := []string{"example.com", "api.example.com", "test.example.com"}
	assert.Equal(t, expected, route.Spec.Hosts)
}

func TestKongRouteBuilder_WithHTTPRouteMatch(t *testing.T) {
	pathType := gatewayv1.PathMatchPathPrefix
	pathValue := "/api"
	method := gatewayv1.HTTPMethodGet

	tests := []struct {
		name            string
		match           gwtypes.HTTPRouteMatch
		setCaptureGroup bool
		validate        func(t *testing.T, route configurationv1alpha1.KongRoute)
	}{
		{
			name: "with path",
			match: gwtypes.HTTPRouteMatch{
				Path: &gatewayv1.HTTPPathMatch{
					Type:  &pathType,
					Value: &pathValue,
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Equal(t, []string{"~/api$", "/api/"}, route.Spec.Paths)
				assert.Nil(t, route.Spec.RegexPriority)
				assert.Empty(t, route.Spec.Methods)
				assert.Nil(t, route.Spec.Headers)
			},
		},
		{
			name: "with exact path",
			match: gwtypes.HTTPRouteMatch{
				Path: &gatewayv1.HTTPPathMatch{
					Type:  new(gatewayv1.PathMatchExact),
					Value: &pathValue,
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Equal(t, []string{"~/api$"}, route.Spec.Paths)
				assert.Nil(t, route.Spec.RegexPriority)
				assert.Empty(t, route.Spec.Methods)
				assert.Nil(t, route.Spec.Headers)
			},
		},
		{
			name: "with root prefix path",
			match: gwtypes.HTTPRouteMatch{
				Path: &gatewayv1.HTTPPathMatch{
					Type:  &pathType,
					Value: new("/"),
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Equal(t, []string{"/"}, route.Spec.Paths)
				assert.Nil(t, route.Spec.RegexPriority)
				assert.Empty(t, route.Spec.Methods)
				assert.Nil(t, route.Spec.Headers)
			},
		},
		{
			name: "with root prefix path and capture group",
			match: gwtypes.HTTPRouteMatch{
				Path: &gatewayv1.HTTPPathMatch{
					Type:  &pathType,
					Value: new("/"),
				},
			},
			setCaptureGroup: true,
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Equal(t, []string{"~/$", "~/(.*)"}, route.Spec.Paths)
				assert.Nil(t, route.Spec.RegexPriority)
				assert.Empty(t, route.Spec.Methods)
				assert.Nil(t, route.Spec.Headers)
			},
		},
		{
			name: "with regular expression path",
			match: gwtypes.HTTPRouteMatch{
				Path: &gatewayv1.HTTPPathMatch{
					Type:  new(gatewayv1.PathMatchRegularExpression),
					Value: &pathValue,
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Equal(t, []string{"~/api"}, route.Spec.Paths)
				assert.Nil(t, route.Spec.RegexPriority)
				assert.Empty(t, route.Spec.Methods)
				assert.Nil(t, route.Spec.Headers)
			},
		},
		{
			name: "with method",
			match: gwtypes.HTTPRouteMatch{
				Method: &method,
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Empty(t, route.Spec.Paths)
				assert.Equal(t, []string{"GET"}, route.Spec.Methods)
				assert.Nil(t, route.Spec.Headers)
				assert.Nil(t, route.Spec.RegexPriority)
			},
		},
		{
			name: "with headers",
			match: gwtypes.HTTPRouteMatch{
				Headers: []gatewayv1.HTTPHeaderMatch{
					{
						Type:  new(gatewayv1.HeaderMatchExact),
						Name:  "Authorization",
						Value: "Bearer token",
					},
					{
						Type:  nil,
						Name:  "Content-Type",
						Value: "application/json",
					},
					{
						Type:  new(gatewayv1.HeaderMatchRegularExpression),
						Name:  "Foo",
						Value: "(bar|baz)",
					},
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Empty(t, route.Spec.Paths)
				assert.Empty(t, route.Spec.Methods)
				require.NotNil(t, route.Spec.Headers)
				assert.Equal(t, []string{"Bearer token"}, route.Spec.Headers["Authorization"])
				assert.Equal(t, []string{"application/json"}, route.Spec.Headers["Content-Type"])
				assert.Equal(t, []string{"~*(bar|baz)"}, route.Spec.Headers["Foo"])
			},
		},
		{
			name: "with multiple headers same name",
			match: gwtypes.HTTPRouteMatch{
				Headers: []gatewayv1.HTTPHeaderMatch{
					{
						Type:  new(gatewayv1.HeaderMatchExact),
						Name:  "Accept",
						Value: "application/json",
					},
					{
						Type:  new(gatewayv1.HeaderMatchExact),
						Name:  "Accept",
						Value: "text/plain",
					},
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				require.NotNil(t, route.Spec.Headers)
				assert.Equal(t, []string{"application/json", "text/plain"}, route.Spec.Headers["Accept"])
			},
		},
		{
			name: "complete match",
			match: gwtypes.HTTPRouteMatch{
				Path: &gatewayv1.HTTPPathMatch{
					Type:  &pathType,
					Value: &pathValue,
				},
				Method: &method,
				Headers: []gatewayv1.HTTPHeaderMatch{
					{
						Type:  new(gatewayv1.HeaderMatchExact),
						Name:  "Authorization",
						Value: "Bearer token",
					},
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Equal(t, []string{"~/api$", "/api/"}, route.Spec.Paths)
				assert.Nil(t, route.Spec.RegexPriority)
				assert.Equal(t, []string{"GET"}, route.Spec.Methods)
				require.NotNil(t, route.Spec.Headers)
				assert.Equal(t, []string{"Bearer token"}, route.Spec.Headers["Authorization"])
			},
		},
		{
			name: "nil path value",
			match: gwtypes.HTTPRouteMatch{
				Path: &gatewayv1.HTTPPathMatch{
					Type:  &pathType,
					Value: nil,
				},
			},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Empty(t, route.Spec.Paths)
			},
		},
		{
			name:  "empty match",
			match: gwtypes.HTTPRouteMatch{},
			validate: func(t *testing.T, route configurationv1alpha1.KongRoute) {
				assert.Empty(t, route.Spec.Paths)
				assert.Empty(t, route.Spec.Methods)
				assert.Nil(t, route.Spec.Headers)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := NewKongRoute().WithHTTPRouteMatch(tt.match, tt.setCaptureGroup)

			route, err := builder.Build()
			require.NoError(t, err)
			tt.validate(t, route)
		})
	}
}

func TestGenerateKongRoutePathFromHTTPRouteMatch(t *testing.T) {
	shortPrefixPaths := GenerateKongRoutePathFromHTTPRouteMatch(
		&gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchPathPrefix),
			Value: new("/match"),
		},
		false,
	)
	longPrefixPaths := GenerateKongRoutePathFromHTTPRouteMatch(
		&gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchPathPrefix),
			Value: new("/match/prefix/one"),
		},
		false,
	)
	exactPaths := GenerateKongRoutePathFromHTTPRouteMatch(
		&gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchExact),
			Value: new("/match"),
		},
		false,
	)
	exactMetacharacterPaths := GenerateKongRoutePathFromHTTPRouteMatch(
		&gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchExact),
			Value: new("/a.b+c(d)"),
		},
		false,
	)
	prefixMetacharacterPaths := GenerateKongRoutePathFromHTTPRouteMatch(
		&gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchPathPrefix),
			Value: new("/a.b"),
		},
		false,
	)
	prefixMetacharacterCapturePaths := GenerateKongRoutePathFromHTTPRouteMatch(
		&gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchPathPrefix),
			Value: new("/a.b"),
		},
		true,
	)
	regexPaths := GenerateKongRoutePathFromHTTPRouteMatch(
		&gatewayv1.HTTPPathMatch{
			Type:  new(gatewayv1.PathMatchRegularExpression),
			Value: new("/a.b"),
		},
		false,
	)

	require.Equal(t, []string{"~/match$", "/match/"}, shortPrefixPaths)
	require.Equal(t, []string{"~/match/prefix/one$", "/match/prefix/one/"}, longPrefixPaths)
	require.Equal(t, []string{"~/match$"}, exactPaths)
	require.Equal(t, []string{`~/a\.b\+c\(d\)$`}, exactMetacharacterPaths)
	require.Equal(t, []string{`~/a\.b$`, "/a.b/"}, prefixMetacharacterPaths)
	require.Equal(t, []string{`~/a\.b$`, `~/a\.b(/.*)`}, prefixMetacharacterCapturePaths)
	require.Equal(t, []string{"~/a.b"}, regexPaths)
}

func TestKongRouteBuilder_WithKongService(t *testing.T) {
	tests := []struct {
		name     string
		service  string
		expected *configurationv1alpha1.ServiceRef
	}{
		{
			name:    "with service name",
			service: "test-service",
			expected: &configurationv1alpha1.ServiceRef{
				Type: configurationv1alpha1.ServiceRefNamespacedRef,
				NamespacedRef: &commonv1alpha1.NamespacedRef{
					Name: "test-service",
				},
			},
		},
		{
			name:     "empty service name",
			service:  "",
			expected: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := NewKongRoute().WithKongService(tt.service)

			route, err := builder.Build()
			require.NoError(t, err)
			assert.Equal(t, tt.expected, route.Spec.ServiceRef)
		})
	}
}

func TestKongRouteBuilder_WithSpecName(t *testing.T) {
	tests := []struct {
		name     string
		specName string
		expected *string
	}{
		{
			name:     "with spec name",
			specName: "test-route-spec",
			expected: new("test-route-spec"),
		},
		{
			name:     "empty spec name",
			specName: "",
			expected: new(""),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := NewKongRoute().WithSpecName(tt.specName)

			route, err := builder.Build()
			require.NoError(t, err)
			assert.Equal(t, tt.expected, route.Spec.Name)
		})
	}
}

func TestKongRouteBuilder_WithStripPath(t *testing.T) {
	tests := []struct {
		name      string
		stripPath bool
		expected  *bool
	}{
		{
			name:      "strip path true",
			stripPath: true,
			expected:  new(true),
		},
		{
			name:      "strip path false",
			stripPath: false,
			expected:  &[]bool{false}[0],
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := NewKongRoute().WithStripPath(tt.stripPath)

			route, err := builder.Build()
			require.NoError(t, err)
			assert.Equal(t, tt.expected, route.Spec.StripPath)
		})
	}
}

func TestKongRouteBuilder_WithName(t *testing.T) {
	builder := NewKongRoute().WithName("test-route")

	route, err := builder.Build()
	require.NoError(t, err)
	assert.Equal(t, "test-route", route.Name)
}

func TestKongRouteBuilder_WithNamespace(t *testing.T) {
	builder := NewKongRoute().WithNamespace("test-namespace")

	route, err := builder.Build()
	require.NoError(t, err)
	assert.Equal(t, "test-namespace", route.Namespace)
}

func TestKongRouteBuilder_WithOwner(t *testing.T) {
	httpRoute := &gwtypes.HTTPRoute{
		Name:      "test-http-route",
		Namespace: "test-namespace",
		UID:       "test-uid",
	}

	t.Run("valid owner", func(t *testing.T) {
		builder := NewKongRoute().
			WithNamespace("test-namespace").
			WithOwner(httpRoute)

		route, err := builder.Build()
		require.NoError(t, err)

		require.Len(t, route.OwnerReferences, 1)
		ownerRef := route.OwnerReferences[0]
		assert.Equal(t, "test-http-route", ownerRef.Name)
		assert.Equal(t, "test-uid", string(ownerRef.UID))
		assert.True(t, *ownerRef.BlockOwnerDeletion)
	})

	t.Run("nil owner", func(t *testing.T) {
		builder := NewKongRoute().WithOwner(nil)

		_, err := builder.Build()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "owner cannot be nil")
	})

	t.Run("owner reference error", func(t *testing.T) {
		httpRouteWithoutTypeMeta := &gwtypes.HTTPRoute{
			Name:      "test-http-route",
			Namespace: "test-namespace",
			UID:       "test-uid",
		}

		builder := NewKongRoute().WithOwner(httpRouteWithoutTypeMeta)

		_, err := builder.Build()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to set owner reference")
	})
}

func TestKongRouteBuilder_WithLabels(t *testing.T) {
	httpRoute := newHTTPRouteMetadataFixture()
	parentRef := newParentRefMetadataFixture()

	builder := NewKongRoute().WithLabels(httpRoute, parentRef)

	route, err := builder.Build()
	require.NoError(t, err)

	assert.Equal(t, wantHTTPRouteLabels(), route.Labels)
}

func TestKongRouteBuilder_WithAnnotations(t *testing.T) {
	httpRoute := newHTTPRouteMetadataFixture()
	parentRef := newParentRefMetadataFixture()

	builder := NewKongRoute().WithAnnotations(httpRoute, parentRef)

	route, err := builder.Build()
	require.NoError(t, err)

	assert.Equal(t, wantHTTPRouteAnnotations(), route.Annotations)
}

func TestKongRouteBuilder_Build(t *testing.T) {
	t.Run("successful build", func(t *testing.T) {
		builder := NewKongRoute().
			WithName("test-route").
			WithNamespace("test-namespace").
			WithHosts([]string{"example.com"})

		route, err := builder.Build()
		require.NoError(t, err)
		assert.Equal(t, "test-route", route.Name)
		assert.Equal(t, "test-namespace", route.Namespace)
		assert.Equal(t, []string{"example.com"}, route.Spec.Hosts)
	})

	t.Run("build with errors", func(t *testing.T) {
		builder := NewKongRoute().WithOwner(nil)

		_, err := builder.Build()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "owner cannot be nil")
	})
}

func TestKongRouteBuilder_MustBuild(t *testing.T) {
	t.Run("successful must build", func(t *testing.T) {
		builder := NewKongRoute().WithName("test-route")

		route := builder.MustBuild()
		assert.Equal(t, "test-route", route.Name)
	})

	t.Run("must build with errors panics", func(t *testing.T) {
		builder := NewKongRoute().WithOwner(nil)

		assert.Panics(t, func() {
			builder.MustBuild()
		})
	})
}

func TestKongRouteBuilder_Chaining(t *testing.T) {
	httpRoute := &gwtypes.HTTPRoute{
		Name:      "test-http-route",
		Namespace: "test-namespace",
		UID:       "test-uid",
	}

	pathType := gatewayv1.PathMatchPathPrefix
	pathValue := "/api"
	method := gatewayv1.HTTPMethodGet

	match := gwtypes.HTTPRouteMatch{
		Path: &gatewayv1.HTTPPathMatch{
			Type:  &pathType,
			Value: &pathValue,
		},
		Method: &method,
	}

	parentRef := &gwtypes.ParentReference{
		Name: "test-gateway",
	}

	route := NewKongRoute().
		WithName("test-route").
		WithNamespace("test-namespace").
		WithSpecName("test-spec").
		WithStripPath(true).
		WithHosts([]string{"example.com"}).
		WithHTTPRouteMatch(match, false).
		WithKongService("test-service").
		WithOwner(httpRoute).
		WithLabels(httpRoute, parentRef).
		WithAnnotations(httpRoute, parentRef).
		MustBuild()

	assert.Equal(t, "test-route", route.Name)
	assert.Equal(t, "test-namespace", route.Namespace)
	assert.Equal(t, "test-spec", *route.Spec.Name)
	assert.True(t, *route.Spec.StripPath)
	assert.Equal(t, []string{"example.com"}, route.Spec.Hosts)
	assert.Equal(t, []string{"~/api$", "/api/"}, route.Spec.Paths)
	assert.Equal(t, []string{"GET"}, route.Spec.Methods)
	assert.Equal(t, "test-service", route.Spec.ServiceRef.NamespacedRef.Name)
	assert.Len(t, route.OwnerReferences, 1)
	assert.NotNil(t, route.Labels)
	assert.NotNil(t, route.Annotations)
}

func TestKongRouteBuilder_MultipleErrors(t *testing.T) {
	builder := NewKongRoute()

	builder.WithOwner(nil)
	builder.errors = append(builder.errors, assert.AnError)

	_, err := builder.Build()
	require.Error(t, err)

	assert.Contains(t, err.Error(), "owner cannot be nil")
	assert.Contains(t, err.Error(), assert.AnError.Error())
}

func TestKongRouteBuilder_WithSpecTags(t *testing.T) {
	t.Run("nil leaves tags unset", func(t *testing.T) {
		route := NewKongRoute().WithSpecTags(nil).MustBuild()
		assert.Nil(t, route.Spec.Tags)
	})
	t.Run("empty leaves tags unset", func(t *testing.T) {
		route := NewKongRoute().WithSpecTags([]string{}).MustBuild()
		assert.Nil(t, route.Spec.Tags)
	})
	t.Run("sets tags", func(t *testing.T) {
		route := NewKongRoute().WithSpecTags([]string{"foo", "bar"}).MustBuild()
		assert.Equal(t, commonv1alpha1.Tags{"foo", "bar"}, route.Spec.Tags)
	})
	t.Run("drops tags with reserved prefixes", func(t *testing.T) {
		route := NewKongRoute().WithSpecTags([]string{"foo", "k8s-uid:1234", "managed-by:someone-else"}).MustBuild()
		assert.Equal(t, commonv1alpha1.Tags{"foo"}, route.Spec.Tags)
	})
	t.Run("only reserved tags leave tags unset", func(t *testing.T) {
		route := NewKongRoute().WithSpecTags([]string{"k8s-name:other"}).MustBuild()
		assert.Nil(t, route.Spec.Tags)
	})
}

func TestGenerateKongRoutePathFromGRPCMethodMatch(t *testing.T) {
	exact := gatewayv1.GRPCMethodMatchExact
	regex := gatewayv1.GRPCMethodMatchRegularExpression

	tests := []struct {
		name     string
		method   *gatewayv1.GRPCMethodMatch
		expected []string
	}{
		{
			name:     "nil method matches every service and method",
			method:   nil,
			expected: []string{KongGRPCRouteCatchAllPath},
		},
		{
			name: "exact service and method",
			method: &gatewayv1.GRPCMethodMatch{
				Type:    &exact,
				Service: new("foo.bar.v1.Service"),
				Method:  new("DoThing"),
			},
			// "." in the service name is regexp.QuoteMeta-escaped so it matches a literal dot,
			// not "any character" — see GenerateKongRoutePathFromGRPCMethodMatch's doc comment.
			expected: []string{`~/foo\.bar\.v1\.Service/DoThing$`},
		},
		{
			name: "service only matches any method of that service",
			method: &gatewayv1.GRPCMethodMatch{
				Type:    &exact,
				Service: new("foo.bar.v1.Service"),
			},
			expected: []string{`~/foo\.bar\.v1\.Service/[^/]+$`},
		},
		{
			name: "method only matches that method on any service",
			method: &gatewayv1.GRPCMethodMatch{
				Type:   &exact,
				Method: new("DoThing"),
			},
			expected: []string{"~/[^/]+/DoThing$"},
		},
		{
			name: "regular expression is not anchored",
			method: &gatewayv1.GRPCMethodMatch{
				Type:    &regex,
				Service: new("foo.*"),
				Method:  new("Do.*"),
			},
			expected: []string{"~/foo.*/Do.*"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, GenerateKongRoutePathFromGRPCMethodMatch(tt.method))
		})
	}
}

// TestGenerateKongRoutePathFromGRPCMethodMatch_ExactDotsAreLiteral is a regression test for an
// unescaped-regex-metacharacter bug: an Exact GRPCMethodMatch's Service/Method are literal
// strings, but gRPC service names always contain "." (e.g. "foo.bar.Service"). Without
// [regexp.QuoteMeta] escaping, "." compiles as "any character" in the generated Kong regex path,
// so an Exact match for "foo.bar.Service" would incorrectly also match an unrelated
// "fooXbarXService". This proves the compiled path matches only the literal service/method.
func TestGenerateKongRoutePathFromGRPCMethodMatch_ExactDotsAreLiteral(t *testing.T) {
	exact := gatewayv1.GRPCMethodMatchExact
	paths := GenerateKongRoutePathFromGRPCMethodMatch(&gatewayv1.GRPCMethodMatch{
		Type:    &exact,
		Service: new("foo.bar.v1.Service"),
		Method:  new("DoThing"),
	})
	require.Len(t, paths, 1)

	// Strip the Kong regex-path prefix ("~") before compiling as a Go regexp.
	re, err := regexp.Compile(paths[0][1:])
	require.NoError(t, err)

	assert.True(t, re.MatchString("/foo.bar.v1.Service/DoThing"), "must match the literal service/method")
	assert.False(t, re.MatchString("/fooXbarXv1XService/DoThing"), "dots must not act as regex wildcards")
}

func TestKongRouteBuilder_WithGRPCRouteMatch(t *testing.T) {
	exact := gatewayv1.GRPCMethodMatchExact
	regexHeader := gatewayv1.GRPCHeaderMatchRegularExpression

	route := NewKongRoute().WithGRPCRouteMatch(gatewayv1.GRPCRouteMatch{
		Method: &gatewayv1.GRPCMethodMatch{
			Type:    &exact,
			Service: new("foo.bar.v1.Service"),
			Method:  new("DoThing"),
		},
		Headers: []gatewayv1.GRPCHeaderMatch{
			{Name: "version", Value: "v1"},
			{Name: "color", Type: &regexHeader, Value: "^blue$"},
		},
	}).MustBuild()

	assert.Equal(t, []string{`~/foo\.bar\.v1\.Service/DoThing$`}, route.Spec.Paths)
	assert.Equal(t, map[string][]string{
		"version": {"v1"},
		"color":   {KongHeaderRegexPrefix + "^blue$"},
	}, route.Spec.Headers)
}

// TestKongRouteBuilder_WithGRPCRouteMatch_NoMethod covers a GRPCRouteMatch with no Method matcher
// at all (headers-only), which per Gateway API must match every service/method: WithGRPCRouteMatch
// falls back to KongGRPCRouteCatchAllPath in that case (see GenerateKongRoutePathFromGRPCMethodMatch's
// nil-method behavior, exercised at this builder layer rather than only indirectly via
// kongroute.RoutesForGRPCRouteRule's tests).
func TestKongRouteBuilder_WithGRPCRouteMatch_NoMethod(t *testing.T) {
	route := NewKongRoute().WithGRPCRouteMatch(gatewayv1.GRPCRouteMatch{
		Headers: []gatewayv1.GRPCHeaderMatch{
			{Name: "version", Value: "v1"},
		},
	}).MustBuild()

	assert.Equal(t, []string{KongGRPCRouteCatchAllPath}, route.Spec.Paths)
	assert.Equal(t, map[string][]string{
		"version": {"v1"},
	}, route.Spec.Headers)
}

func TestKongRouteBuilder_WithPreserveHost(t *testing.T) {
	tests := []struct {
		name  string
		value *bool
		want  *bool
	}{
		{name: "nil is a no-op", value: nil, want: nil},
		{name: "true", value: new(true), want: new(true)},
		{name: "false", value: new(false), want: new(false)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route, err := NewKongRoute().WithPreserveHost(tt.value).Build()
			require.NoError(t, err)
			assert.Equal(t, tt.want, route.Spec.PreserveHost)
		})
	}
}

func TestKongRouteBuilder_WithRequestBuffering(t *testing.T) {
	tests := []struct {
		name  string
		value *bool
		want  *bool
	}{
		{name: "nil is a no-op", value: nil, want: nil},
		{name: "true", value: new(true), want: new(true)},
		{name: "false", value: new(false), want: new(false)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route, err := NewKongRoute().WithRequestBuffering(tt.value).Build()
			require.NoError(t, err)
			assert.Equal(t, tt.want, route.Spec.RequestBuffering)
		})
	}
}

func TestKongRouteBuilder_WithResponseBuffering(t *testing.T) {
	tests := []struct {
		name  string
		value *bool
		want  *bool
	}{
		{name: "nil is a no-op", value: nil, want: nil},
		{name: "true", value: new(true), want: new(true)},
		{name: "false", value: new(false), want: new(false)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route, err := NewKongRoute().WithResponseBuffering(tt.value).Build()
			require.NoError(t, err)
			assert.Equal(t, tt.want, route.Spec.ResponseBuffering)
		})
	}
}

func TestKongRouteBuilder_WithHTTPSRedirectStatusCode(t *testing.T) {
	tests := []struct {
		name  string
		value *int64
		want  *sdkkonnectcomp.HTTPSRedirectStatusCode
	}{
		{name: "nil is a no-op", value: nil, want: nil},
		{name: "308", value: new(int64(308)), want: new(sdkkonnectcomp.HTTPSRedirectStatusCodeThreeHundredAndEight)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route, err := NewKongRoute().WithHTTPSRedirectStatusCode(tt.value).Build()
			require.NoError(t, err)
			assert.Equal(t, tt.want, route.Spec.HTTPSRedirectStatusCode)
		})
	}
}

func TestKongRouteBuilder_WithPathHandling(t *testing.T) {
	tests := []struct {
		name  string
		value *string
		want  *sdkkonnectcomp.PathHandling
	}{
		{name: "nil is a no-op", value: nil, want: nil},
		{name: "v1", value: new("v1"), want: new(sdkkonnectcomp.PathHandlingV1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route, err := NewKongRoute().WithPathHandling(tt.value).Build()
			require.NoError(t, err)
			assert.Equal(t, tt.want, route.Spec.PathHandling)
		})
	}
}
