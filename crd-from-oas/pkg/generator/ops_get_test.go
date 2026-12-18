package generator

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

// getTestSchema returns the schema of an Event Gateway listener, with
// GET /v1/event-gateways/{gatewayId}/listeners/{eventGatewayListenerId}.
func getTestSchema() *parser.Schema {
	return &parser.Schema{
		OperationID:        "create-event-gateway-listener",
		Tags:               []string{"Event Gateway Listeners"},
		SuccessResponseRef: "EventGatewayListener",
		Dependencies: []*parser.Dependency{
			{ParamName: "gatewayId", EntityName: "Gateway"},
		},
		GetOperationID:        "get-event-gateway-listener",
		GetTags:               []string{"Event Gateway Listeners"},
		GetPathParams:         []string{"gatewayId", "eventGatewayListenerId"},
		GetSuccessResponseRef: "EventGatewayListener",
	}
}

func getTestOpsConfig() *config.EntityOpsConfig {
	return &config.EntityOpsConfig{
		Ops: map[string]*config.OpConfig{
			"create": {Path: "github.com/Kong/sdk-konnect-go/models/components.CreateEventGatewayListenerRequest"},
			"get":    {},
		},
	}
}

func TestGenerateOpsGet(t *testing.T) {
	t.Run("emitted with the GET of the item path, fail closed", func(t *testing.T) {
		g := skipUnchangedEventGatewayTestGenerator()
		res, err := g.generateEntityOpsFile("EventGatewayListener", getTestSchema(), getTestOpsConfig())
		require.NoError(t, err)
		require.NotNil(t, res.File)
		content := res.File.Content

		assert.Contains(t, content, "func getEventGatewayListener(")
		assert.Contains(t, content, "sdk sdkkonnectgo.EventGatewayListenersSDK,")
		assert.Contains(t, content, ") (*sdkkonnectcomp.EventGatewayListener, error) {")
		assert.Contains(t, content, "resp, err := sdk.GetEventGatewayListener(ctx, parentID, id)")
		assert.Contains(t, content, "if ErrIsNotFound(err) {\n\t\t\treturn nil, nil\n\t\t}", "only a 404 tells Konnect holds none")
		assert.Contains(t, content, "if resp == nil || resp.EventGatewayListener == nil {", "an empty response is an error")
		assert.Contains(t, content, `sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"`)
		assert.Contains(t, content, `"sigs.k8s.io/controller-runtime/pkg/client"`)
	})

	t.Run("emitted with the request type of an entity with two parents", func(t *testing.T) {
		g := skipUnchangedEventGatewayTestGenerator()
		g.config.ReconcilerConfig["EventGatewayVirtualClusterProducePolicy"] = &config.ReconcilerConfig{IsRoot: new(false)}
		schema := &parser.Schema{
			OperationID:        "create-event-gateway-virtual-cluster-produce-policy",
			Tags:               []string{"Event Gateway Virtual Cluster Produce Policies"},
			SuccessResponseRef: "EventGatewayPolicy",
			Dependencies: []*parser.Dependency{
				{ParamName: "gatewayId", EntityName: "Gateway"},
				{ParamName: "virtualClusterId", EntityName: "VirtualCluster"},
			},
			GetOperationID:        "get-event-gateway-virtual-cluster-produce-policy",
			GetTags:               []string{"Event Gateway Virtual Cluster Produce Policies"},
			GetPathParams:         []string{"gatewayId", "virtualClusterId", "policyId"},
			GetSuccessResponseRef: "EventGatewayPolicy",
		}
		opsConfig := &config.EntityOpsConfig{Ops: map[string]*config.OpConfig{"get": {}}}
		res, err := g.generateEntityOpsFile("EventGatewayVirtualClusterProducePolicy", schema, opsConfig)
		require.NoError(t, err)
		require.NotNil(t, res.File)
		content := res.File.Content

		assert.Contains(t, content, "gatewayID := obj.GetGatewayID()")
		assert.Contains(t, content, "virtualClusterID := obj.GetVirtualClusterID()")
		assert.Contains(t, content, "resp, err := sdk.GetEventGatewayVirtualClusterProducePolicy(ctx, sdkkonnectops.GetEventGatewayVirtualClusterProducePolicyRequest{\n"+
			"\t\tGatewayID: gatewayID,\n\t\tVirtualClusterID: virtualClusterID,\n\t\tPolicyID: id,\n\t})", "formatted later by gofmt")
		assert.Contains(t, content, `sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"`)
	})

	t.Run("not emitted without ops.get", func(t *testing.T) {
		g := skipUnchangedEventGatewayTestGenerator()
		opsConfig := getTestOpsConfig()
		delete(opsConfig.Ops, "get")
		res, err := g.generateEntityOpsFile("EventGatewayListener", getTestSchema(), opsConfig)
		require.NoError(t, err)
		require.NotNil(t, res.File)
		assert.NotContains(t, res.File.Content, "func getEventGatewayListener(")
	})

	t.Run("no request conversion for the get op", func(t *testing.T) {
		names, err := buildSDKOpsMethodNames(getTestOpsConfig())
		require.NoError(t, err)
		assert.NotContains(t, names, "get")
	})

	for name, tc := range map[string]struct {
		mutate        func(*parser.Schema)
		expectedError string
	}{
		"no GET": {
			mutate:        func(s *parser.Schema) { s.GetOperationID = "" },
			expectedError: "ops.get requires a GET operation on the item path",
		},
		"no tags": {
			mutate:        func(s *parser.Schema) { s.GetTags = nil },
			expectedError: "missing OpenAPI tags for get op",
		},
		"not keyed by parent and entity ID": {
			mutate:        func(s *parser.Schema) { s.GetPathParams = []string{"gatewayId"} },
			expectedError: "ops.get requires a GET keyed by parent and entity ID",
		},
		"no named response": {
			mutate:        func(s *parser.Schema) { s.GetSuccessResponseRef = "" },
			expectedError: "ops.get requires the GET operation to return a named schema",
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := skipUnchangedEventGatewayTestGenerator()
			schema := getTestSchema()
			tc.mutate(schema)
			_, err := g.generateEntityOpsFile("EventGatewayListener", schema, getTestOpsConfig())
			require.ErrorContains(t, err, tc.expectedError)
		})
	}
}
