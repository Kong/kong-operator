package generator

import (
	"fmt"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

// opsGetFuncData is the data of the get<Entity> function an entity opting into
// ops.get has: it reads the entity Konnect holds for the object.
type opsGetFuncData struct {
	Entity       string
	APIAlias     string
	SDKInterface string
	SDKMethod    string
	// RespField is both the field of the SDK operations response holding the
	// entity and the name of its SDK components type.
	RespField string
	Parent    parentInfo
}

// generateOpsGetFuncBody returns the data of the get<Entity> function, or nil
// when the entity doesn't opt into ops.get. It supports a GET keyed by a
// single parent and the entity ID, as the update and delete of such entities.
func (g *Generator) generateOpsGetFuncBody(
	entityName string,
	schema *parser.Schema,
	opsConfig *config.EntityOpsConfig,
) (*opsGetFuncData, error) {
	if opsConfig == nil {
		return nil, nil
	}
	if getOp, ok := opsConfig.Ops["get"]; !ok || getOp == nil {
		return nil, nil
	}
	switch {
	case schema.GetOperationID == "":
		return nil, fmt.Errorf("entity %q: ops.get requires a GET operation on the item path", entityName)
	case len(schema.GetTags) == 0:
		return nil, fmt.Errorf("entity %q: missing OpenAPI tags for get op", entityName)
	case len(schema.GetPathParams) != 2:
		return nil, fmt.Errorf("entity %q: ops.get requires a GET keyed by parent and entity ID, got path params %v",
			entityName, schema.GetPathParams)
	case schema.GetSuccessResponseRef == "":
		return nil, fmt.Errorf("entity %q: ops.get requires the GET operation to return a named schema", entityName)
	}
	parents, err := g.resolveParents(entityName, schema)
	if err != nil {
		return nil, err
	}
	if len(parents) != 1 {
		return nil, fmt.Errorf("entity %q: ops.get requires a single parent, got %d", entityName, len(parents))
	}
	sdkInterface, err := resolveSDKInterfaceTypeName(opsConfig, pascalFromKebab(schema.GetTags[0])+"SDK")
	if err != nil {
		return nil, fmt.Errorf("entity %q: resolve get SDK interface: %w", entityName, err)
	}
	return &opsGetFuncData{
		Entity:       entityName,
		APIAlias:     g.config.APIGroupPackageAlias,
		SDKInterface: sdkInterface,
		SDKMethod:    pascalFromKebab(schema.GetOperationID),
		RespField:    schema.GetSuccessResponseRef,
		Parent:       parents[0],
	}, nil
}

// opsGetFuncTemplate is the get<Entity> function. It is fail closed: only a
// 404 tells Konnect holds none of the entity, and a response without the
// entity is an error, not "none".
const opsGetFuncTemplate = `
// get{{.Entity}} returns the entity Konnect holds for obj, or nil when Konnect
// holds none of it. obj must have a Konnect ID.
func get{{.Entity}}(
	ctx context.Context,
	sdk sdkkonnectgo.{{.SDKInterface}},
	obj *{{.APIAlias}}.{{.Entity}},
) (*sdkkonnectcomp.{{.RespField}}, error) {
	{{.Parent.VarName}} := obj.{{.Parent.IDGetter}}()
	if {{.Parent.VarName}} == "" {
		return nil, CantPerformOperationWithoutParentIDError{Entity: obj, Parent: "{{.Parent.EntityName}}", Op: GetOp}
	}
	id := obj.GetKonnectStatus().GetKonnectID()
	if id == "" {
		return nil, fmt.Errorf("can't get %s %s from Konnect: it has no Konnect ID", obj.GetTypeName(), client.ObjectKeyFromObject(obj))
	}
	resp, err := sdk.{{.SDKMethod}}(ctx, {{.Parent.VarName}}, id)
	if err != nil {
		if ErrIsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	if resp == nil || resp.{{.RespField}} == nil {
		return nil, fmt.Errorf("can't get %s %s from Konnect: the response holds no entity", obj.GetTypeName(), client.ObjectKeyFromObject(obj))
	}
	return resp.{{.RespField}}, nil
}
`
