package generator

import (
	"fmt"
	"strings"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

// OpsDeleteFileInfo is metadata returned from generateEntityOpsFile so the
// caller (e.g. run.go) can assemble the cross-group delete dispatcher.
type OpsDeleteFileInfo struct {
	Entity         string
	APIAlias       string
	APIPackagePath string
	SDKGetter      string
}

// deleteArg is one positional argument of a non-wrapped SDK delete call.
type deleteArg struct {
	// Expr is the argument expression in the generated ops function: a parent
	// variable such as "parentID", or "id" for the entity's own Konnect ID.
	Expr string
	// IsID is true for the entity's own Konnect ID argument. Generated tests
	// call obj.GetKonnectStatus().GetKonnectID() instead of the local variable.
	IsID bool
}

// opsDeleteFuncData holds template data for a single delete<Entity> function.
type opsDeleteFuncData struct {
	Entity             string
	APIAlias           string
	DeleteSDKInterface string
	DeleteSDKMethod    string
	DeleteAsUpdate     bool
	// Parents holds metadata for each parent dependency (outermost first).
	Parents []parentInfo
	// DeleteFullyWrapped is true for multi-parent entities. The SDK delete method
	// takes a single operations.DeleteXxxRequest struct rather than positional args.
	DeleteFullyWrapped bool
	// DeleteWrappedType is the SDK operations struct type name for fully-wrapped
	// delete, e.g. "DeleteEventGatewayListenerPolicyRequest".
	DeleteWrappedType string
	// DeleteEntityIDField is the SDK request field name for the entity's own ID,
	// e.g. "PolicyID". Used only when DeleteFullyWrapped is true.
	DeleteEntityIDField string
	// DeleteRequestFields holds constant assignments applied to the wrapped delete
	// request struct, e.g. the `force` query parameter on config store deletion.
	// Used only when DeleteFullyWrapped is true.
	DeleteRequestFields []config.RequestFieldConfig
	// DeleteNilArgs holds one entry per optional query parameter on the DELETE
	// operation. The SDK codegen promotes query params to positional args before
	// the variadic opts; we pass nil for each since they are all optional.
	// Only used when DeleteFullyWrapped is false.
	DeleteNilArgs []struct{}
	// DeleteArgs holds the positional arguments of a non-wrapped SDK delete
	// call, in the order of the SDK method signature. The SDK codegen follows
	// the OAS declaration order of the path parameters, which can differ from
	// the URL order, e.g. DeletePortalTeam(ctx, teamID, portalID) for
	// /v3/portals/{portalId}/teams/{teamId}.
	// Used only when DeleteFullyWrapped is false.
	DeleteArgs []deleteArg
	// DeleteOmitsEntityID is true for parent-scoped singleton resources whose
	// DELETE path contains only parent path params and no entity-specific ID (e.g.
	// DELETE /portals/{portalId}/email-config). The SDK method takes the parent ID
	// directly; no entity ID local variable or argument is emitted.
	DeleteOmitsEntityID bool
	// DeletePutReqImportPath is the Go import path for the SDK type used when
	// delete is implemented via the update/PUT operation.
	DeletePutReqImportPath string
	// DeletePutReqQualifiedType is the fully qualified SDK type used for the empty
	// request body (or fully wrapped request) when delete is implemented via PUT.
	DeletePutReqQualifiedType string
	// DeletePutWrapped mirrors the update op's wrapped-request call shape.
	DeletePutWrapped bool
	// DeletePutFullyWrapped mirrors the update op's fully-wrapped request shape.
	DeletePutFullyWrapped bool
	// DeletePutOmitsEntityID mirrors the update op's parent-scoped singleton shape.
	DeletePutOmitsEntityID bool
	// DeletePutParentIDField is the parent ID field on the synthetic operations
	// request struct for single-parent wrapped PUT calls.
	DeletePutParentIDField string
	// DeletePutEntityIDField is the entity ID field on wrapped PUT calls.
	DeletePutEntityIDField string
	// DeletePutBodyField is the request body field on the synthetic operations
	// request struct for single-parent wrapped PUT calls.
	DeletePutBodyField string
	// DeletePutReqBodyPointer indicates whether the update/PUT SDK method expects
	// the request body by pointer.
	DeletePutReqBodyPointer bool
	// OwnershipGetMethod is set for a singleton reset that must first verify
	// the UID label on the stored settings. The GET is keyed by the parent ID.
	OwnershipGetMethod    string
	OwnershipGetRespField string
	OwnershipGetNilArgs   []struct{}
	// SupportsMirror is true when the entity opted into Origin+Mirror. The
	// generated delete function then early-returns a no-op for Mirror entities.
	SupportsMirror bool
}

// generateOpsDeleteFuncBody renders the delete<Entity> function body (no file header).
func (g *Generator) generateOpsDeleteFuncBody(
	entityName string,
	schema *parser.Schema,
	opsConfig *config.EntityOpsConfig,
) (*opsDeleteFuncData, error) {
	deleteOp, ok := opsConfig.Ops["delete"]
	if !ok || deleteOp == nil {
		return nil, nil
	}
	if deleteOp.RequireMatchingUID && !deleteOp.AsPUT {
		return nil, fmt.Errorf("entity %q: ops.delete.requireMatchingUID requires ops.delete.asPUT", entityName)
	}
	if deleteOp.AsPUT {
		callShape, err := g.resolveUpdateOpCallShape(entityName, schema, opsConfig)
		if err != nil {
			return nil, err
		}
		if callShape == nil {
			return nil, fmt.Errorf("entity %q: ops.delete.asPUT requires update op", entityName)
		}
		data := &opsDeleteFuncData{
			Entity:                    entityName,
			APIAlias:                  g.config.APIGroupPackageAlias,
			DeleteSDKInterface:        callShape.SDKInterface,
			DeleteSDKMethod:           callShape.SDKMethod,
			DeleteAsUpdate:            true,
			Parents:                   callShape.Parents,
			DeletePutReqImportPath:    callShape.ReqImportPath,
			DeletePutReqQualifiedType: callShape.ReqQualifiedType,
			DeletePutWrapped:          callShape.Wrapped,
			DeletePutFullyWrapped:     callShape.FullyWrapped,
			DeletePutOmitsEntityID:    callShape.OmitsEntityID,
			DeletePutParentIDField:    callShape.ParentIDField,
			DeletePutEntityIDField:    callShape.EntityIDField,
			DeletePutBodyField:        callShape.BodyField,
			DeletePutReqBodyPointer:   callShape.ReqBodyPointer,
			SupportsMirror:            g.entitySupportsMirror(entityName),
		}
		if deleteOp.RequireMatchingUID {
			if !isSingletonNoID(schema) || len(callShape.Parents) != 1 || callShape.Wrapped || !callShape.OmitsEntityID {
				return nil, fmt.Errorf("entity %q: ops.delete.requireMatchingUID requires a singleton PUT keyed by a single parent ID", entityName)
			}
			if schema.ListOperationID == "" || schema.ListSuccessResponseRef == "" {
				return nil, fmt.Errorf("entity %q: ops.delete.requireMatchingUID requires a GET operation with a response schema on the singleton path", entityName)
			}
			method, n, err := singletonGetSDKCall(schema, callShape.SDKInterface)
			if err != nil {
				return nil, fmt.Errorf("entity %q: ops.delete.requireMatchingUID: inspect GET SDK method: %w", entityName, err)
			}
			data.OwnershipGetMethod = method
			data.OwnershipGetRespField = schema.ListSuccessResponseRef
			data.OwnershipGetNilArgs = make([]struct{}, n)
		}
		return data, nil
	}
	if schema.DeleteOperationID == "" {
		return nil, fmt.Errorf("entity %q: missing OpenAPI operationId for delete op (no DELETE found)", entityName)
	}
	if len(schema.DeleteTags) == 0 {
		return nil, fmt.Errorf("entity %q: missing OpenAPI tags for delete op", entityName)
	}

	sdkMethod := pascalFromKebab(schema.DeleteOperationID)
	sdkInterface := pascalFromKebab(schema.DeleteTags[0]) + "SDK"
	sdkInterface, err := resolveSDKInterfaceTypeName(opsConfig, sdkInterface)
	if err != nil {
		return nil, fmt.Errorf("entity %q: resolve delete SDK interface: %w", entityName, err)
	}

	parents, err := g.resolveParents(entityName, schema)
	if err != nil {
		return nil, err
	}

	// Multi-parent entities always use a fully-wrapped delete request struct.
	// Single-parent entities whose SDK delete method takes one too opt in by
	// configuring ops.delete.path, mirroring how the update op resolves its call
	// shape from the configured request type.
	deleteFullyWrapped := len(parents) >= 2
	var configuredWrappedType string
	if deleteOp.Path != "" {
		importPath, typeName, err := ParseSDKTypePath(deleteOp.Path)
		if err != nil {
			return nil, fmt.Errorf("entity %q: %w", entityName, err)
		}
		if !strings.HasSuffix(importPath, "/operations") {
			return nil, fmt.Errorf(
				"entity %q: ops.delete.path must reference a type in the SDK operations package, got %q",
				entityName, importPath,
			)
		}
		deleteFullyWrapped = true
		configuredWrappedType = typeName
	}
	if len(deleteOp.RequestFields) > 0 && !deleteFullyWrapped {
		return nil, fmt.Errorf("entity %q: ops.delete.requestFields requires the wrapped call shape (set ops.delete.path)", entityName)
	}
	// deleteOmitsEntityID is true for parent-scoped singletons: the DELETE path
	// contains only parent path params (no entity-specific ID). The SDK method
	// takes the parent ID positionally; no entity ID is emitted.
	deleteOmitsEntityID := !deleteFullyWrapped && len(parents) > 0 && len(schema.DeletePathParams) <= len(parents)

	var deleteWrappedType, deleteEntityIDField string
	if deleteFullyWrapped {
		// The wrapped request type name follows the SDK convention:
		// "<PascalCaseDeleteMethod>Request", e.g. "DeleteEventGatewayListenerPolicyRequest".
		deleteWrappedType = sdkMethod + "Request"
		if configuredWrappedType != "" {
			deleteWrappedType = configuredWrappedType
		}
		// Entity ID field is derived from the last delete path param.
		if len(schema.DeletePathParams) > 0 {
			deleteEntityIDField = pathParamToFieldName(schema.DeletePathParams[len(schema.DeletePathParams)-1])
		}
	}

	nilArgs := make([]struct{}, schema.DeleteQueryParamCount)

	var deleteArgs []deleteArg
	if !deleteFullyWrapped {
		deleteArgs, err = buildDeleteArgs(parents, schema.DeletePathParamOrder, deleteOmitsEntityID)
		if err != nil {
			return nil, fmt.Errorf("entity %q: %w", entityName, err)
		}
	}

	return &opsDeleteFuncData{
		Entity:              entityName,
		APIAlias:            g.config.APIGroupPackageAlias,
		DeleteSDKInterface:  sdkInterface,
		DeleteSDKMethod:     sdkMethod,
		Parents:             parents,
		DeleteFullyWrapped:  deleteFullyWrapped,
		DeleteWrappedType:   deleteWrappedType,
		DeleteEntityIDField: deleteEntityIDField,
		DeleteRequestFields: deleteOp.RequestFields,
		DeleteNilArgs:       nilArgs,
		DeleteArgs:          deleteArgs,
		DeleteOmitsEntityID: deleteOmitsEntityID,
		SupportsMirror:      g.entitySupportsMirror(entityName),
	}, nil
}

// buildDeleteArgs orders the positional delete arguments to match the SDK
// method signature, which follows the OAS declaration order of the path
// parameters (declared) rather than their URL order.
//
// When declared is empty, as for schemas built without parser output, it falls
// back to the URL order: parents first, then the entity ID. A declared order
// that does not map one to one onto the parents plus the entity ID is an
// error, because the SDK argument positions are unknown then and a swapped
// call of two string arguments still compiles.
func buildDeleteArgs(parents []parentInfo, declared []string, omitsEntityID bool) ([]deleteArg, error) {
	if len(declared) == 0 {
		if omitsEntityID {
			return []deleteArg{{Expr: parents[0].VarName}}, nil
		}
		if len(parents) == 0 {
			return []deleteArg{{Expr: "id", IsID: true}}, nil
		}
		args := make([]deleteArg, 0, len(parents)+1)
		for _, p := range parents {
			args = append(args, deleteArg{Expr: p.VarName})
		}
		return append(args, deleteArg{Expr: "id", IsID: true}), nil
	}

	byParam := make(map[string]string, len(parents))
	for _, p := range parents {
		byParam[p.ParamName] = p.VarName
	}

	args := make([]deleteArg, 0, len(declared))
	matchedParents := 0
	idUsed := false
	for _, name := range declared {
		if expr, ok := byParam[name]; ok {
			args = append(args, deleteArg{Expr: expr})
			matchedParents++
			continue
		}
		if !omitsEntityID && !idUsed {
			args = append(args, deleteArg{Expr: "id", IsID: true})
			idUsed = true
			continue
		}
		return nil, fmt.Errorf(
			"delete path parameter %q in order %v does not map to a parent or the entity ID",
			name, declared,
		)
	}
	if matchedParents != len(parents) {
		return nil, fmt.Errorf("delete path parameter order %v does not cover every parent", declared)
	}
	if !omitsEntityID && !idUsed {
		return nil, fmt.Errorf("delete path parameter order %v does not contain the entity ID", declared)
	}
	return args, nil
}

// GenerateOpsDeleteDispatcher emits zz_generated_ops_delete.go with
// DeleteGeneratedOps[T,TEnt]. Call after all per-group generation has finished.
func GenerateOpsDeleteDispatcher(infos []*OpsDeleteFileInfo) (*GeneratedFile, error) {
	flat := make([]flatInfo, 0, len(infos))
	for _, info := range infos {
		flat = append(flat, flatInfo{
			Entity:         info.Entity,
			APIAlias:       info.APIAlias,
			APIPackagePath: info.APIPackagePath,
			SDKGetter:      info.SDKGetter,
		})
	}
	return buildDispatcherFile("zz_generated_ops_delete.go", opsDeleteDispatcherTemplate, "controller/konnect/ops", flat)
}
