package generator

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"text/template"
	"unicode"

	"github.com/gobuffalo/flect"

	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/config"
	"github.com/kong/kong-operator/v2/crd-from-oas/pkg/parser"
)

// watchTemplate generates watch options for a single entity.
const watchTemplate = sharedGeneratedFilePreamble + `

package konnect

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
{{- if or .HasSecretRefs .HasConfigMapRefs}}
	corev1 "k8s.io/api/core/v1"
{{- end}}
	"sigs.k8s.io/controller-runtime/pkg/client"
{{- if .ReverseRefs}}
	"sigs.k8s.io/controller-runtime/pkg/builder"
{{- end}}
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

{{- if .NeedsSeparateAPIAuthImport}}
	{{.APIAuthPackageAlias}} "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	{{.APIGroupPackageAlias}} "{{.APIGroupPackagePath}}"
{{- else}}
	{{.APIGroupPackageAlias}} "{{.APIGroupPackagePath}}"
{{- end}}
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// {{.EntityName}}ReconciliationWatchOptions returns the watch options for
// the {{.EntityName}}.
func {{.EntityName}}ReconciliationWatchOptions(
	cl client.Client,
) []func(*ctrl.Builder) *ctrl.Builder {
	return []func(*ctrl.Builder) *ctrl.Builder{
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.For(&{{.APIGroupPackageAlias}}.{{.EntityName}}{})
		},
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&{{.APIAuthPackageAlias}}.KonnectAPIAuthConfiguration{},
				handler.EnqueueRequestsFromMapFunc(
					enqueue{{.EntityName}}ForKonnectAPIAuthConfiguration(cl),
				),
			)
		},
		{{- range .CrossRefs}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&{{$.APIGroupPackageAlias}}.{{.RefKind}}{},
				handler.EnqueueRequestsFromMapFunc(
					enqueue{{$.EntityName}}For{{.RefKind}}(cl),
				),
			)
		},
		{{- end}}
		{{- range .ReverseRefs}}
		// {{.Referrer}} objects reference {{$.EntityName}} (reverseWatch):
		// re-reconcile the ones {{.Referrer}} objects use whenever their spec
		// changes, they are created or deleted, or their Programmed condition
		// changes, but not on their other status writes (see referrerChanged).
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&{{$.APIGroupPackageAlias}}.{{.Referrer}}{},
				handler.EnqueueRequestsFromMapFunc(
					enqueue{{$.EntityName}}For{{.Referrer}}(cl),
				),
				builder.WithPredicates(referrerChanged()),
			)
		},
		{{- end}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&configurationv1alpha1.KongReferenceGrant{},
				handler.EnqueueRequestsFromMapFunc(
					enqueueObjectsForKongReferenceGrant[{{.APIGroupPackageAlias}}.{{.EntityName}}List](cl),
				),
			)
		},
{{- if .HasSecretRefs}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&corev1.Secret{},
				handler.EnqueueRequestsFromMapFunc(
					enqueueObjectsForSecretRef[{{.APIGroupPackageAlias}}.{{.EntityName}}List](cl, index.IndexField{{.EntityName}}OnSecretRef),
				),
			)
		},
{{- end}}
{{- if .HasConfigMapRefs}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&corev1.ConfigMap{},
				handler.EnqueueRequestsFromMapFunc(
					enqueueObjectsForConfigMapRef[{{.APIGroupPackageAlias}}.{{.EntityName}}List](cl),
				),
			)
		},
{{- end}}
	}
}

func enqueue{{.EntityName}}ForKonnectAPIAuthConfiguration(
	cl client.Client,
) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		auth, ok := obj.(*{{.APIAuthPackageAlias}}.KonnectAPIAuthConfiguration)
		if !ok {
			return nil
		}
		var l {{.APIGroupPackageAlias}}.{{.EntityName}}List
		if err := cl.List(ctx, &l, client.MatchingFields{
			index.IndexField{{.EntityName}}OnAPIAuthConfiguration: auth.Namespace + "/" + auth.Name,
		}); err != nil {
			return nil
		}
		return objectListToReconcileRequests(l.Items)
	}
}
{{range .CrossRefs}}
func enqueue{{$.EntityName}}For{{.RefKind}}(
	cl client.Client,
) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		ref, ok := obj.(*{{$.APIGroupPackageAlias}}.{{.RefKind}})
		if !ok {
			return nil
		}
		var l {{$.APIGroupPackageAlias}}.{{$.EntityName}}List
		if err := cl.List(ctx, &l, client.MatchingFields{
			index.IndexField{{$.EntityName}}On{{.RefKind}}Ref: client.ObjectKeyFromObject(ref).String(),
		}); err != nil {
			return nil
		}
{{- if .ReverseSelf}}
		reqs := objectListToReconcileRequests(l.Items)
		for _, key := range {{$.APIGroupPackageAlias}}.{{$.EntityName}}RefsTo{{.RefKind}}(ref) {
			reqs = append(reqs, reconcile.Request{NamespacedName: key})
		}
		return reqs
{{- else if .LiteralTargets}}
		reqs := objectListToReconcileRequests(l.Items)
{{- range .LiteralTargets}}
		// {{$.EntityName}} objects can also set {{.GoField}} literally to the
		// referenced object's Konnect key: find them through the index.
		if gatewayID, value := ref.GetGatewayID(), ref.{{.KonnectGetter}}(); gatewayID != "" && value != "" {
			var literal {{$.APIGroupPackageAlias}}.{{$.EntityName}}List
			if err := cl.List(ctx, &literal, client.MatchingFields{
				index.IndexField{{$.EntityName}}On{{.GoField}}: gatewayID + "/" + value,
			}); err != nil {
				return nil
			}
			reqs = append(reqs, objectListToReconcileRequests(literal.Items)...)
		}
{{- end}}
		return reqs
{{- else}}
		return objectListToReconcileRequests(l.Items)
{{- end}}
	}
}
{{end}}
{{- range .ReverseRefs}}
// enqueue{{$.EntityName}}For{{.Referrer}} enqueues the {{$.EntityName}} objects
// {{.Referrer}} objects use.
func enqueue{{$.EntityName}}For{{.Referrer}}(
	cl client.Client,
) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		referrer, ok := obj.(*{{$.APIGroupPackageAlias}}.{{.Referrer}})
		if !ok {
			return nil
		}
		var reqs []reconcile.Request
		// References name their targets: no lookup needed.
		for _, key := range {{$.APIGroupPackageAlias}}.{{.Referrer}}RefsTo{{$.EntityName}}(referrer) {
			reqs = append(reqs, reconcile.Request{NamespacedName: key})
		}
{{- if .LiteralGoField}}
		// {{.Referrer}} objects can also set {{.LiteralGoField}} literally to the
		// Konnect key of {{$.EntityName}} objects: find them through the index.
		value, gatewayID := referrer.Spec.APISpec.{{.LiteralGoField}}, referrer.GetGatewayID()
		if value == "" || gatewayID == "" {
			return reqs
		}
		var l {{$.APIGroupPackageAlias}}.{{$.EntityName}}List
		if err := cl.List(ctx, &l, client.MatchingFields{
			index.IndexField{{$.EntityName}}On{{.KonnectKeySuffix}}: gatewayID + "/" + value,
		}); err != nil {
			return reqs
		}
		return append(reqs, objectListToReconcileRequests(l.Items)...)
{{- else}}
		return reqs
{{- end}}
	}
}
{{end}}`

// indexTemplate generates cache index for auth ref queries.
// secretRefIndexTemplates holds the index of the Secrets an entity reads
// through its sensitive data sources (GetSensitiveDataSecretRefs), by
// "<namespace>/<name>": the index and child index templates render it for
// the entities that have such sources, so that a change to a Secret finds the
// entities reading it.
//
//nolint:gosec // A template, not a credential.
const secretRefIndexTemplates = `
{{- define "secretRefIndexField"}}
	{{- if .HasSecretRefs}}
	// IndexField{{.EntityName}}OnSecretRef is the index field for {{.EntityName}} -> the Secrets it reads.
	IndexField{{.EntityName}}OnSecretRef = "{{.EntityNameLowerCamel}}OnSecretRef"
	{{- end}}
{{- end}}
{{- define "secretRefIndexOption"}}
		{{- if .HasSecretRefs}}
		{
			Object:         &{{.APIGroupPackageAlias}}.{{.EntityName}}{},
			Field:          IndexField{{.EntityName}}OnSecretRef,
			ExtractValueFn: {{.EntityNameLowerCamel}}OnSecretRef,
		},
		{{- end}}
{{- end}}
{{- define "secretRefIndexFunc"}}
{{- if .HasSecretRefs}}
func {{.EntityNameLowerCamel}}OnSecretRef(object client.Object) []string {
	ent, ok := object.(*{{.APIGroupPackageAlias}}.{{.EntityName}})
	if !ok {
		return nil
	}
	refs := ent.GetSensitiveDataSecretRefs()
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		ns := ent.GetNamespace()
		if ref.Namespace != nil && *ref.Namespace != "" {
			ns = *ref.Namespace
		}
		out = append(out, ns+"/"+ref.Name)
	}
	return out
}
{{end}}
{{- end}}`

const indexTemplate = sharedGeneratedFilePreamble + `

package index

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	{{.APIGroupPackageAlias}} "{{.APIGroupPackagePath}}"
{{- if .NeedsObjectRefImport}}
	{{.ObjectRefImportAlias}} "{{.ObjectRefImportPath}}"
{{- end}}
)

const (
	// IndexField{{.EntityName}}OnAPIAuthConfiguration is the index field for {{.EntityName}} -> APIAuthConfiguration.
	IndexField{{.EntityName}}OnAPIAuthConfiguration = "{{.EntityNameLowerCamel}}APIAuthConfigurationRef"
	{{- range .CrossRefs}}
	// IndexField{{$.EntityName}}On{{.RefKind}}Ref is the index field for {{$.EntityName}} -> {{.RefKind}}.
	IndexField{{$.EntityName}}On{{.RefKind}}Ref = "{{$.EntityNameLowerCamel}}On{{.RefKind}}Ref"
	{{- end}}
	{{- template "secretRefIndexField" .}}
)

// OptionsFor{{.EntityName}} returns required Index options for {{.EntityName}} reconciler.
func OptionsFor{{.EntityName}}() []Option {
	return []Option{
		{
			Object:         &{{.APIGroupPackageAlias}}.{{.EntityName}}{},
			Field:          IndexField{{.EntityName}}OnAPIAuthConfiguration,
			ExtractValueFn: {{.EntityNameLowerCamel}}APIAuthConfigurationRef,
		},
		{{- range .CrossRefs}}
		{
			Object:         &{{$.APIGroupPackageAlias}}.{{$.EntityName}}{},
			Field:          IndexField{{$.EntityName}}On{{.RefKind}}Ref,
			ExtractValueFn: {{$.EntityNameLowerCamel}}On{{.RefKind}}Ref,
		},
		{{- end}}
		{{- template "secretRefIndexOption" .}}
	}
}

func {{.EntityNameLowerCamel}}APIAuthConfigurationRef(object client.Object) []string {
	ent, ok := object.(*{{.APIGroupPackageAlias}}.{{.EntityName}})
	if !ok {
		return nil
	}
	if ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Name == "" {
		return nil
	}

	namespace := ent.GetNamespace()
	if ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Namespace != nil &&
		*ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Namespace != "" {
		namespace = *ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Namespace
	}

	return []string{namespace + "/" + ent.Spec.KonnectConfiguration.APIAuthConfigurationRef.Name}
}
{{range .CrossRefs}}
func {{$.EntityNameLowerCamel}}On{{.RefKind}}Ref(object client.Object) []string {
	ent, ok := object.(*{{$.APIGroupPackageAlias}}.{{$.EntityName}})
	if !ok {
		return nil
	}
	var out []string
	{{- $cr := .}}
	{{- if .RefsToFunc}}
	for _, key := range {{.RefsToFunc}}(ent) {
		out = append(out, key.String())
	}
	{{- else if .ObjectRefField}}
	{{- range .AccessorExprs}}
	if ref := {{.Expr}}; ref != nil && ref.Type == {{$.ObjectRefTypePrefix}}ObjectRefTypeNamespacedRef && ref.NamespacedRef != nil {
		ns := ent.GetNamespace()
		if ref.NamespacedRef.Namespace != nil && *ref.NamespacedRef.Namespace != "" {
			ns = *ref.NamespacedRef.Namespace
		}
		out = append(out, ns+"/"+ref.NamespacedRef.Name)
	}
	{{- end}}
	{{- else}}
	{{- range .AccessorExprs}}
	{{- if .List}}
	for _, refs := range {{.Expr}} {
		for _, ref := range refs {
	{{- else}}
	for _, ref := range {{.Expr}} {
	{{- end}}
{{- if $cr.MultiKind}}
		if ref.Kind != "{{$cr.RefKind}}" {
			continue
		}
{{- else}}
		if ref.Kind != "" && ref.Kind != "{{$cr.RefKind}}" {
			continue
		}
{{- end}}
		ns := ref.Namespace
		if ns == "" {
			ns = ent.GetNamespace()
		}
		out = append(out, ns+"/"+ref.Name)
		{{- if .List}}
		}
		{{- end}}
	}
	{{- end}}
	{{- end}}
	return out
}
{{end}}{{- template "secretRefIndexFunc" .}}
`

// rbacEntity holds the data needed to generate RBAC markers for a single entity.
type rbacEntity struct {
	APIGroup     string
	ResourceName string
}

// generateRBAC generates a Go file containing +kubebuilder:rbac marker comments
// for the given entities. The file is placed in the controller/konnect package
// so that controller-gen picks up the markers when generating RBAC manifests.
func (g *Generator) generateRBAC(entityNames []string) (string, error) {
	entities := make([]rbacEntity, 0, len(entityNames))
	for _, entityName := range entityNames {
		entities = append(entities, rbacEntity{
			APIGroup:     g.config.APIGroup,
			ResourceName: g.resourceNameForKind(entityName),
		})
	}

	tmpl := template.Must(template.New("rbac").Parse(rbacTemplate))

	var buf strings.Builder
	data := struct {
		Entities []rbacEntity
	}{
		Entities: entities,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (g *Generator) resourceNameForKind(kind string) string {
	// Pluralize like controller-gen does when it generates the CRDs, so RBAC
	// rules name the resources the CRDs actually serve (e.g.
	// "eventgatewaystatickeys", where meta.UnsafeGuessKindToResource would
	// guess "eventgatewaystatickeies").
	return strings.ToLower(flect.Pluralize(kind))
}

const childWatchTemplate = sharedGeneratedFilePreamble + `

package konnect

import (
	"context"

	ctrl "sigs.k8s.io/controller-runtime"
{{- if or .HasSecretRefs .HasConfigMapRefs}}
	corev1 "k8s.io/api/core/v1"
{{- end}}
{{- if or .ParentRefSupportsOnPremAIGateway .SkipsKonnectReconciliation .ReverseRefs}}
	"sigs.k8s.io/controller-runtime/pkg/builder"
{{- end}}
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
{{- if or .ParentRefSupportsOnPremAIGateway .SkipsKonnectReconciliation}}
	"sigs.k8s.io/controller-runtime/pkg/predicate"
{{- end}}
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
{{- if .WatchSameParent}}
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
{{- end}}

	{{.APIGroupPackageAlias}} "{{.APIGroupPackagePath}}"
	{{- if .NeedsSeparateParentImport}}
	{{.ParentAPIGroupPackageAlias}} "{{.ParentAPIGroupPackagePath}}"
	{{- end}}
	{{- if ne .APIGroupPackagePath "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"}}
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	{{- end}}
	"github.com/kong/kong-operator/v2/internal/utils/index"
)

// {{.EntityName}}ReconciliationWatchOptions returns the watch options for
// the {{.EntityName}}.
func {{.EntityName}}ReconciliationWatchOptions(
	cl client.Client,
) []func(*ctrl.Builder) *ctrl.Builder {
	return []func(*ctrl.Builder) *ctrl.Builder{
		func(b *ctrl.Builder) *ctrl.Builder {
{{- if .ParentRefSupportsOnPremAIGateway}}
			// Entities whose AIGatewayRef targets an OnPremAIGateway are not
			// managed by the Konnect reconciler and must never be enqueued into
			// it: they are handled by the on-prem controllers where supported,
			// or rejected at admission when the entity restricts its parent
			// kinds.
			return b.For(
				&{{.APIGroupPackageAlias}}.{{.EntityName}}{},
				builder.WithPredicates(
					predicate.NewPredicateFuncs(func(object client.Object) bool {
						ent, ok := object.(*{{.APIGroupPackageAlias}}.{{.EntityName}})
						if !ok {
							return true
						}
						return !ent.SkipKonnectReconciliation()
					}),
				),
			)
{{- else if .SkipsKonnectReconciliation}}
			// Entities referencing a gateway other than a {{.GatewayRef.KonnectKind}} are
			// not managed by the Konnect reconciler and must never be enqueued
			// into it.
			return b.For(
				&{{.APIGroupPackageAlias}}.{{.EntityName}}{},
				builder.WithPredicates(
					predicate.NewPredicateFuncs(func(object client.Object) bool {
						ent, ok := object.(*{{.APIGroupPackageAlias}}.{{.EntityName}})
						if !ok {
							return true
						}
						return !ent.SkipKonnectReconciliation()
					}),
				),
			)
{{- else}}
			return b.For(&{{.APIGroupPackageAlias}}.{{.EntityName}}{})
{{- end}}
		},
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&{{.ParentAPIGroupPackageAlias}}.{{.ParentEntityName}}{},
				handler.EnqueueRequestsFromMapFunc(
					enqueue{{.EntityName}}For{{.ParentEntityName}}(cl),
				),
			)
		},
		{{- range .CrossRefs}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&{{$.APIGroupPackageAlias}}.{{.RefKind}}{},
				handler.EnqueueRequestsFromMapFunc(
					enqueue{{$.EntityName}}For{{.RefKind}}(cl),
				),
			)
		},
		{{- end}}
		{{- range .ReverseRefs}}
		// {{.Referrer}} objects reference {{$.EntityName}} (reverseWatch):
		// re-reconcile the ones {{.Referrer}} objects use whenever their spec
		// changes, they are created or deleted, or their Programmed condition
		// changes, but not on their other status writes (see referrerChanged).
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&{{$.APIGroupPackageAlias}}.{{.Referrer}}{},
				handler.EnqueueRequestsFromMapFunc(
					enqueue{{$.EntityName}}For{{.Referrer}}(cl),
				),
				builder.WithPredicates(referrerChanged()),
			)
		},
		{{- end}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&configurationv1alpha1.KongReferenceGrant{},
				handler.EnqueueRequestsFromMapFunc(
					enqueueObjectsForKongReferenceGrant[{{.APIGroupPackageAlias}}.{{.EntityName}}List](cl),
				),
			)
		},
{{- if .HasSecretRefs}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&corev1.Secret{},
				handler.EnqueueRequestsFromMapFunc(
					enqueueObjectsForSecretRef[{{.APIGroupPackageAlias}}.{{.EntityName}}List](cl, index.IndexField{{.EntityName}}OnSecretRef),
				),
			)
		},
{{- end}}
{{- if .HasConfigMapRefs}}
		func(b *ctrl.Builder) *ctrl.Builder {
			return b.Watches(
				&corev1.ConfigMap{},
				handler.EnqueueRequestsFromMapFunc(
					enqueueObjectsForConfigMapRef[{{.APIGroupPackageAlias}}.{{.EntityName}}List](cl),
				),
			)
		},
{{- end}}
	}
}

func enqueue{{.EntityName}}For{{.ParentEntityName}}(
	cl client.Client,
) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		parent, ok := obj.(*{{.ParentAPIGroupPackageAlias}}.{{.ParentEntityName}})
		if !ok {
			return nil
		}
		var l {{.APIGroupPackageAlias}}.{{.EntityName}}List
		if err := cl.List(ctx, &l, client.MatchingFields{
			index.IndexField{{.EntityName}}On{{.ParentEntityName}}Ref: client.ObjectKeyFromObject(parent).String(),
		}); err != nil {
			return nil
		}
		return objectListToReconcileRequests(l.Items)
	}
}
{{range .CrossRefs}}
func enqueue{{$.EntityName}}For{{.RefKind}}(
	cl client.Client,
) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		ref, ok := obj.(*{{$.APIGroupPackageAlias}}.{{.RefKind}})
		if !ok {
			return nil
		}
		var l {{$.APIGroupPackageAlias}}.{{$.EntityName}}List
		if err := cl.List(ctx, &l, client.MatchingFields{
			index.IndexField{{$.EntityName}}On{{.RefKind}}Ref: client.ObjectKeyFromObject(ref).String(),
		}); err != nil {
			return nil
		}
{{- if or .ReverseSelf .WatchSameParent .LiteralTargets}}
		reqs := objectListToReconcileRequests(l.Items)
{{- if .ReverseSelf}}
		for _, key := range {{$.APIGroupPackageAlias}}.{{$.EntityName}}RefsTo{{.RefKind}}(ref) {
			reqs = append(reqs, reconcile.Request{NamespacedName: key})
		}
{{- end}}
{{- if .WatchSameParent}}
		parent := ref.GetParentRef()
		if parent.Type == commonv1alpha1.ObjectRefTypeNamespacedRef && parent.NamespacedRef != nil && parent.NamespacedRef.Name != "" {
			ns := ref.GetNamespace()
			if parent.NamespacedRef.Namespace != nil && *parent.NamespacedRef.Namespace != "" {
				ns = *parent.NamespacedRef.Namespace
			}
			var scoped {{$.APIGroupPackageAlias}}.{{$.EntityName}}List
			if err := cl.List(ctx, &scoped, client.MatchingFields{
				index.IndexField{{$.EntityName}}On{{$.ParentEntityName}}Ref: ns + "/" + parent.NamespacedRef.Name,
			}); err != nil {
				ctrllog.FromContext(ctx).Error(err, "listing declarations for changed policy scope")
				return reqs
			}
			reqs = append(reqs, objectListToReconcileRequests(scoped.Items)...)
		}
{{- end}}
{{- range .LiteralTargets}}
		// {{$.EntityName}} objects can also set {{.GoField}} literally to the
		// referenced object's Konnect key: find them through the index.
		if gatewayID, value := ref.GetGatewayID(), ref.{{.KonnectGetter}}(); gatewayID != "" && value != "" {
			var literal {{$.APIGroupPackageAlias}}.{{$.EntityName}}List
			if err := cl.List(ctx, &literal, client.MatchingFields{
				index.IndexField{{$.EntityName}}On{{.GoField}}: gatewayID + "/" + value,
			}); err != nil {
				return nil
			}
			reqs = append(reqs, objectListToReconcileRequests(literal.Items)...)
		}
{{- end}}
		return reqs
{{- else}}
		return objectListToReconcileRequests(l.Items)
{{- end}}
	}
}
{{end}}
{{- range .ReverseRefs}}
// enqueue{{$.EntityName}}For{{.Referrer}} enqueues the {{$.EntityName}} objects
// {{.Referrer}} objects use.
func enqueue{{$.EntityName}}For{{.Referrer}}(
	cl client.Client,
) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		referrer, ok := obj.(*{{$.APIGroupPackageAlias}}.{{.Referrer}})
		if !ok {
			return nil
		}
		var reqs []reconcile.Request
		// References name their targets: no lookup needed.
		for _, key := range {{$.APIGroupPackageAlias}}.{{.Referrer}}RefsTo{{$.EntityName}}(referrer) {
			reqs = append(reqs, reconcile.Request{NamespacedName: key})
		}
{{- if .LiteralGoField}}
		// {{.Referrer}} objects can also set {{.LiteralGoField}} literally to the
		// Konnect key of {{$.EntityName}} objects: find them through the index.
		value, gatewayID := referrer.Spec.APISpec.{{.LiteralGoField}}, referrer.GetGatewayID()
		if value == "" || gatewayID == "" {
			return reqs
		}
		var l {{$.APIGroupPackageAlias}}.{{$.EntityName}}List
		if err := cl.List(ctx, &l, client.MatchingFields{
			index.IndexField{{$.EntityName}}On{{.KonnectKeySuffix}}: gatewayID + "/" + value,
		}); err != nil {
			return reqs
		}
		return append(reqs, objectListToReconcileRequests(l.Items)...)
{{- else}}
		return reqs
{{- end}}
	}
}
{{end}}`

const childIndexTemplate = sharedGeneratedFilePreamble + `

package index

import (
	"sigs.k8s.io/controller-runtime/pkg/client"

	{{.APIGroupPackageAlias}} "{{.APIGroupPackagePath}}"
{{- if .NeedsObjectRefImport}}
	{{.ObjectRefImportAlias}} "{{.ObjectRefImportPath}}"
{{- end}}
)

const (
	// IndexField{{.EntityName}}On{{.ParentEntityName}}Ref is the index field for {{.EntityName}} -> {{.ParentEntityName}}.
	IndexField{{.EntityName}}On{{.ParentEntityName}}Ref = "{{.EntityNameLowerCamel}}On{{.ParentEntityName}}Ref"
	{{- if .ParentRefSupportsOnPremAIGateway}}
	// IndexField{{.EntityName}}OnOnPremAIGatewayRef is the index field for {{.EntityName}} -> OnPremAIGateway.
	IndexField{{.EntityName}}OnOnPremAIGatewayRef = "{{.EntityNameLowerCamel}}OnOnPremAIGatewayRef"
	{{- end}}
	{{- if .GatewayRef}}
	{{- range .GatewayRef.AdditionalKinds}}
	// IndexField{{$.EntityName}}On{{.Kind}}Ref is the index field for {{$.EntityName}} -> {{.Kind}}.
	IndexField{{$.EntityName}}On{{.Kind}}Ref = "{{$.EntityNameLowerCamel}}On{{.Kind}}Ref"
	{{- end}}
	{{- end}}
	{{- range .CrossRefs}}
	// IndexField{{$.EntityName}}On{{.RefKind}}Ref is the index field for {{$.EntityName}} -> {{.RefKind}}.
	IndexField{{$.EntityName}}On{{.RefKind}}Ref = "{{$.EntityNameLowerCamel}}On{{.RefKind}}Ref"
	{{- end}}
	{{- range .KonnectKeyIndexes}}
	// IndexField{{$.EntityName}}On{{.Suffix}} is the index field for {{$.EntityName}} by
	// "<gatewayID>/<Konnect key>", used to find the objects referrers name literally (reverseWatch).
	IndexField{{$.EntityName}}On{{.Suffix}} = "{{$.EntityNameLowerCamel}}On{{.Suffix}}"
	{{- end}}
	{{- range .LiteralTargetIndexes}}
	// IndexField{{$.EntityName}}On{{.}} is the index field for {{$.EntityName}} by
	// "<gatewayID>/<{{.}}>", used to find the objects naming a referenced object literally (injectInto).
	IndexField{{$.EntityName}}On{{.}} = "{{$.EntityNameLowerCamel}}On{{.}}"
	{{- end}}
	{{- template "secretRefIndexField" .}}
)

// OptionsFor{{.EntityName}} returns required Index options for {{.EntityName}} reconciler.
func OptionsFor{{.EntityName}}() []Option {
	return []Option{
		{
			Object:         &{{.APIGroupPackageAlias}}.{{.EntityName}}{},
			Field:          IndexField{{.EntityName}}On{{.ParentEntityName}}Ref,
			ExtractValueFn: {{.EntityNameLowerCamel}}On{{.ParentEntityName}}Ref,
		},
		{{- if .ParentRefSupportsOnPremAIGateway}}
		{
			Object:         &{{.APIGroupPackageAlias}}.{{.EntityName}}{},
			Field:          IndexField{{.EntityName}}OnOnPremAIGatewayRef,
			ExtractValueFn: {{.EntityNameLowerCamel}}OnOnPremAIGatewayRef,
		},
		{{- end}}
		{{- if .GatewayRef}}
		{{- range .GatewayRef.AdditionalKinds}}
		{
			Object:         &{{$.APIGroupPackageAlias}}.{{$.EntityName}}{},
			Field:          IndexField{{$.EntityName}}On{{.Kind}}Ref,
			ExtractValueFn: {{$.EntityNameLowerCamel}}On{{.Kind}}Ref,
		},
		{{- end}}
		{{- end}}
		{{- range .CrossRefs}}
		{
			Object:         &{{$.APIGroupPackageAlias}}.{{$.EntityName}}{},
			Field:          IndexField{{$.EntityName}}On{{.RefKind}}Ref,
			ExtractValueFn: {{$.EntityNameLowerCamel}}On{{.RefKind}}Ref,
		},
		{{- end}}
		{{- range .KonnectKeyIndexes}}
		{
			Object:         &{{$.APIGroupPackageAlias}}.{{$.EntityName}}{},
			Field:          IndexField{{$.EntityName}}On{{.Suffix}},
			ExtractValueFn: {{$.EntityNameLowerCamel}}On{{.Suffix}},
		},
		{{- end}}
		{{- range .LiteralTargetIndexes}}
		{
			Object:         &{{$.APIGroupPackageAlias}}.{{$.EntityName}}{},
			Field:          IndexField{{$.EntityName}}On{{.}},
			ExtractValueFn: {{$.EntityNameLowerCamel}}On{{.}},
		},
		{{- end}}
		{{- template "secretRefIndexOption" .}}
	}
}

{{- if or .GatewayRef (and .ParentRefCustomTypeName (not .ParentRefSupportsOnPremAIGateway))}}

func {{.EntityNameLowerCamel}}On{{.ParentEntityName}}Ref(object client.Object) []string {
	ent, ok := object.(*{{.APIGroupPackageAlias}}.{{.EntityName}})
	if !ok {
		return nil
	}
{{- if .GatewayRef}}
{{- if .GatewayRef.AdditionalKinds}}
	// Only entities referencing a {{.GatewayRef.KonnectKind}} are visible to the Konnect
	// reconciler: the others are indexed separately.
	if ent.SkipKonnectReconciliation() {
		return nil
	}
{{- end}}
	// The reference comes from spec.{{.GatewayRef.JSONFieldName}} or the deprecated spec.{{.GatewayRef.LegacyJSONFieldName}}.
{{- end}}
	ref := ent.GetParentRef()
	if ref.NamespacedRef == nil {
		return nil
	}

	refNamespace := ent.GetNamespace()
	if ref.NamespacedRef.Namespace != nil && *ref.NamespacedRef.Namespace != "" {
		refNamespace = *ref.NamespacedRef.Namespace
	}

	return []string{refNamespace + "/" + ref.NamespacedRef.Name}
}
{{- if .GatewayRef}}
{{- range .GatewayRef.AdditionalKinds}}

func {{$.EntityNameLowerCamel}}On{{.Kind}}Ref(object client.Object) []string {
	ent, ok := object.(*{{$.APIGroupPackageAlias}}.{{$.EntityName}})
	if !ok {
		return nil
	}
	ref := ent.Spec.{{$.GatewayRef.GoFieldName}}
	if ref == nil || !ref.IsGroupKind("{{.Group}}", "{{.Kind}}") {
		return nil
	}

	refNamespace := ent.GetNamespace()
	if ref.Namespace != nil && *ref.Namespace != "" {
		refNamespace = *ref.Namespace
	}

	return []string{refNamespace + "/" + ref.Name}
}
{{- end}}
{{- end}}
{{- else}}

func {{.EntityNameLowerCamel}}On{{.ParentEntityName}}Ref(object client.Object) []string {
	ent, ok := object.(*{{.APIGroupPackageAlias}}.{{.EntityName}})
	if !ok {
		return nil
	}
	if ent.Spec.{{.ParentRefFieldName}}.NamespacedRef == nil {
		return nil
	}
	{{- if .ParentRefCustomTypeName}}
	// Only entities targeting a KonnectAIGateway are visible to the Konnect
	// reconciler: on-prem-targeted ones are indexed separately.
	if !ent.Spec.{{.ParentRefFieldName}}.TargetsKonnectAIGateway() {
		return nil
	}
	{{- end}}

	refNamespace := ent.GetNamespace()
	if ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Namespace != nil && *ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Namespace != "" {
		refNamespace = *ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Namespace
	}

	return []string{refNamespace + "/" + ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Name}
}
{{- if .ParentRefCustomTypeName}}
func {{.EntityNameLowerCamel}}OnOnPremAIGatewayRef(object client.Object) []string {
	ent, ok := object.(*{{.APIGroupPackageAlias}}.{{.EntityName}})
	if !ok {
		return nil
	}
	if ent.Spec.{{.ParentRefFieldName}}.NamespacedRef == nil {
		return nil
	}
	// Only entities targeting an OnPremAIGateway are visible to the on-prem
	// reconciler: Konnect-targeted ones stay in the KonnectAIGateway index.
	if !ent.Spec.{{.ParentRefFieldName}}.TargetsOnPremAIGateway() {
		return nil
	}

	refNamespace := ent.GetNamespace()
	if ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Namespace != nil && *ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Namespace != "" {
		refNamespace = *ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Namespace
	}

	return []string{refNamespace + "/" + ent.Spec.{{.ParentRefFieldName}}.NamespacedRef.Name}
}
{{- end}}
{{- end}}
{{range .CrossRefs}}
func {{$.EntityNameLowerCamel}}On{{.RefKind}}Ref(object client.Object) []string {
	ent, ok := object.(*{{$.APIGroupPackageAlias}}.{{$.EntityName}})
	if !ok {
		return nil
	}
	var out []string
	{{- $cr := .}}
	{{- if .RefsToFunc}}
	for _, key := range {{.RefsToFunc}}(ent) {
		out = append(out, key.String())
	}
	{{- else if .ObjectRefField}}
	{{- range .AccessorExprs}}
	if ref := {{.Expr}}; ref != nil && ref.Type == {{$.ObjectRefTypePrefix}}ObjectRefTypeNamespacedRef && ref.NamespacedRef != nil {
		ns := ent.GetNamespace()
		if ref.NamespacedRef.Namespace != nil && *ref.NamespacedRef.Namespace != "" {
			ns = *ref.NamespacedRef.Namespace
		}
		out = append(out, ns+"/"+ref.NamespacedRef.Name)
	}
	{{- end}}
	{{- else}}
	{{- range .AccessorExprs}}
	{{- if .List}}
	for _, refs := range {{.Expr}} {
		for _, ref := range refs {
	{{- else}}
	for _, ref := range {{.Expr}} {
	{{- end}}
{{- if $cr.MultiKind}}
		if ref.Kind != "{{$cr.RefKind}}" {
			continue
		}
{{- else}}
		if ref.Kind != "" && ref.Kind != "{{$cr.RefKind}}" {
			continue
		}
{{- end}}
		ns := ref.Namespace
		if ns == "" {
			ns = ent.GetNamespace()
		}
		out = append(out, ns+"/"+ref.Name)
		{{- if .List}}
		}
		{{- end}}
	}
	{{- end}}
	{{- end}}
	return out
}
{{end}}
{{- range .KonnectKeyIndexes}}
func {{$.EntityNameLowerCamel}}On{{.Suffix}}(object client.Object) []string {
	ent, ok := object.(*{{$.APIGroupPackageAlias}}.{{$.EntityName}})
	if !ok {
		return nil
	}
	gatewayID, value := ent.GetGatewayID(), ent.{{.Getter}}()
	if gatewayID == "" || value == "" {
		return nil
	}
	return []string{gatewayID + "/" + value}
}
{{end}}
{{- range .LiteralTargetIndexes}}
func {{$.EntityNameLowerCamel}}On{{.}}(object client.Object) []string {
	ent, ok := object.(*{{$.APIGroupPackageAlias}}.{{$.EntityName}})
	if !ok {
		return nil
	}
	gatewayID, value := ent.GetGatewayID(), ent.Spec.APISpec.{{.}}
	if gatewayID == "" || value == "" {
		return nil
	}
	return []string{gatewayID + "/" + value}
}
{{end}}{{- template "secretRefIndexFunc" .}}
`

const reconcilerConditionsTemplate = sharedGeneratedFilePreamble + `

package {{.APIVersion}}

const (
{{ range $i, $group := .ConditionGroups }}{{ if $i }}
{{ end }}	// {{$group.Prefix}}RefValidConditionType is the type of the condition that indicates
	// whether the {{$group.Prefix}} reference is valid and points to an existing
	// {{$group.ReferencedEntityName}}.
	{{$group.Prefix}}RefValidConditionType = "{{$group.Prefix}}RefValid"

	// {{$group.Prefix}}RefReasonValid is the reason used with the {{$group.Prefix}}RefValid
	// condition type indicating that the {{$group.Prefix}} reference is valid.
	{{$group.Prefix}}RefReasonValid = "Valid"
	// {{$group.Prefix}}RefReasonInvalid is the reason used with the {{$group.Prefix}}RefValid
	// condition type indicating that the {{$group.Prefix}} reference is invalid.
	{{$group.Prefix}}RefReasonInvalid = "Invalid"
	// {{$group.Prefix}}RefReasonNotProgrammed is the reason used with the {{$group.Prefix}}RefValid
	// condition type indicating that the referenced {{$group.ReferencedEntityName}} exists but is not
	// yet programmed in Konnect.
	{{$group.Prefix}}RefReasonNotProgrammed = "NotProgrammed"
{{ end }})
`

// crossRefWatchData holds per-referenced-kind metadata for watch/index
// templates. Entries are grouped by RefKind so that two reference fields
// pointing at the same kind (e.g. ACL allow and deny both referencing
// AIGatewayConsumer) share a single watch, index field and extractor rather
// than emitting duplicate declarations.
type crossRefWatchData struct {
	// RefKind is the referenced entity kind, e.g. "AIGatewayConsumer".
	RefKind string
	// AccessorExprs are the Go expressions yielding the ref slices to scan for
	// this kind, evaluated against a receiver named "ent". Top-level
	// references use direct field access ("ent.Spec.APISpec.Policies"); nested
	// references use the exported, nil-guarded accessor from the API package
	// ("konnectv1alpha1.RefsAtAIGatewayAgentAccessAclsAllowAllow(ent)"). The
	// extractor unions the refs of the matching kind across all expressions.
	AccessorExprs []crossRefAccessorExpr
	// MultiKind is true when any contributing reference may point to more than
	// one kind, in which case Kind is required and always populated on each ref.
	MultiKind bool
	// LiteralTargets are the InjectInto targets of the references to RefKind:
	// the entity may set them literally to a RefKind object's Konnect key
	// instead of using the reference, so the watch also finds the entities
	// naming the object that way.
	LiteralTargets []crossRefLiteralTarget
	// ObjectRefField is true when the contributing references are ObjectRef
	// fields (single *commonv1alpha1.ObjectRef, e.g. "parentPageIDRef") rather
	// than []<RefType> slices. The extractor then reads the namespacedRef arm
	// of each single ObjectRef instead of ranging a slice.
	ObjectRefField bool
	// ReverseSelf also enqueues this object's references for a same-kind
	// reverse watch, without registering a duplicate watch/map function.
	ReverseSelf bool
	// RefsToFunc is the <Entity>RefsTo<Kind> accessor of the API package
	// (e.g. "configurationv1alpha1.EventGatewayListenerPolicyRefsToEventGatewayVirtualCluster")
	// yielding the keys of exactly the refs the extractor scans, set when
	// every contributing reference is a single-kind reverseWatch []<RefType>
	// reference. The extractor then indexes those keys instead of scanning
	// the refs itself.
	RefsToFunc string
	// WatchSameParent includes declarations sharing the referenced object's parent.
	WatchSameParent bool
}

// crossRefLiteralTarget is an InjectInto target field an entity may set
// literally to a referenced object's Konnect key.
type crossRefLiteralTarget struct {
	// GoField is the target's Go field on the entity's APISpec, e.g. "Type".
	// The entity is indexed on it (IndexField<Entity>On<GoField>).
	GoField string
	// KonnectGetter returns the referenced object's Konnect key the target is
	// set to, following the reference's resolvesTo: "GetKonnectName" or
	// "GetKonnectID".
	KonnectGetter string
}

// crossRefAccessorExpr is one accessor expression contributing refs to a
// crossRefWatchData extractor.
type crossRefAccessorExpr struct {
	// Expr is the Go expression, evaluated against a receiver named "ent",
	// yielding a []<RefType> — or a [][]<RefType> when List is true (one ref
	// list per element of an enclosing array, e.g. per-tool ACLs).
	Expr string
	// List is true when Expr yields [][]<RefType>, so the extractor ranges the
	// outer slice and then each element's ref list.
	List bool
}

type reconcilerEntityMetadata struct {
	EntityName           string
	EntityNameLowerCamel string
	ParentEntityName     string
	ParentEntityVersion  string
	ParentRefFieldName   string
	// GatewayRef is set when the entity carries a GatewayRef typed parent
	// reference field next to the OpenAPI-derived one.
	GatewayRef                 *gatewayRefTemplateData
	APIGroupPackagePath        string
	APIGroupPackageAlias       string
	ParentAPIGroupPackagePath  string
	ParentAPIGroupPackageAlias string
	// HasSecretRefs is true when the entity has at least one configured
	// dataSources entry (string-valued or dedicated-type), so the
	// generated watch file should also watch corev1.Secret.
	HasSecretRefs bool
	// HasConfigMapRefs is true when the entity has at least one configured
	// dataSource of type ConfigMap. Used to emit a ConfigMap watch.
	HasConfigMapRefs bool
}

type reconcilerConditionGroup struct {
	Prefix               string
	ReferencedEntityName string
}

// generateReconcilerFiles generates all reconciler wiring files for the given entities.
func (g *Generator) generateReconcilerFiles(entityNames []string, entitySchemas map[string]*parser.Schema) ([]GeneratedFile, error) {
	var files []GeneratedFile

	// Generate RBAC markers file for all reconciler entities.
	rbacContent, err := g.generateRBAC(entityNames)
	if err != nil {
		return nil, fmt.Errorf("failed to generate RBAC for reconciler entities: %w", err)
	}
	files = append(files, GeneratedFile{
		Name:        "zz_generated_reconciler_generic_rbac_" + g.config.APIGroupPackageAlias + ".go",
		Content:     rbacContent,
		RelativeDir: "controller/konnect",
	})

	// Generate per-entity watch and index files
	for _, entityName := range entityNames {
		rc := g.config.ReconcilerConfig[entityName]
		schema, ok := entitySchemas[entityName]
		if !ok {
			return nil, fmt.Errorf("missing schema for reconciler entity %s", entityName)
		}

		metadata, err := g.reconcilerEntityMetadata(entityName, schema, rc)
		if err != nil {
			return nil, fmt.Errorf("failed to build reconciler metadata for %s: %w", entityName, err)
		}

		// Watch file → controller/konnect/
		watchContent, err := g.generateWatch(metadata, rc)
		if err != nil {
			return nil, fmt.Errorf("failed to generate watch for %s: %w", entityName, err)
		}
		files = append(files, GeneratedFile{
			Name:        "zz_generated_watch_" + EntityFilePrefix(entityName) + ".go",
			Content:     watchContent,
			RelativeDir: "controller/konnect",
		})
		info := &WatchFileInfo{
			Entity:                 entityName,
			APIAlias:               g.config.APIGroupPackageAlias,
			APIPackagePath:         g.config.APIGroupPackagePath,
			IsRoot:                 rc.GetIsRoot(),
			Group:                  g.config.APIGroup,
			SkipOnPremEventGateway: rc.SkipOnPremEventGateway,
		}
		if dep := rootRefDependency(schema); dep != nil {
			info.ParentKind = rc.ParentEntityKind()
			if info.ParentKind == "" {
				info.ParentKind = refConditionEntityName(dep)
			}
			info.ParentGroup = rc.ParentEntityGroup(g.config.APIGroup)
		}
		if rc.GatewayRef != nil {
			info.GatewayKinds = rc.GatewayRef.AdditionalKinds
		}
		g.watchInfos = append(g.watchInfos, info)

		// Index file → internal/utils/index/
		indexContent, err := g.generateIndex(metadata, rc)
		if err != nil {
			return nil, fmt.Errorf("failed to generate index for %s: %w", entityName, err)
		}
		files = append(files, GeneratedFile{
			Name:        "zz_generated_" + EntityFilePrefix(entityName) + ".go",
			Content:     indexContent,
			RelativeDir: "internal/utils/index",
		})
	}

	return files, nil
}

// generateReconcilerConditions emits shared ref condition constants for
// non-root reconciler entities, deduplicated by generated ref prefix.
func (g *Generator) generateReconcilerConditions(parsed *parser.ParsedSpec) (*GeneratedFile, error) {
	if len(g.config.ReconcilerConfig) == 0 {
		return nil, nil
	}

	groupMap := make(map[string]reconcilerConditionGroup)
	requestBodyNames := make([]string, 0, len(parsed.RequestBodies))
	for name := range parsed.RequestBodies {
		requestBodyNames = append(requestBodyNames, name)
	}
	sort.Strings(requestBodyNames)

	for _, name := range requestBodyNames {
		schema := parsed.RequestBodies[name]
		entityName := parser.GetEntityNameFromType(name)

		rc, ok := g.config.ReconcilerConfig[entityName]
		if !ok || (rc.IsRoot != nil && *rc.IsRoot) {
			continue
		}

		metadata, err := g.reconcilerEntityMetadata(entityName, schema, rc)
		if err != nil {
			return nil, fmt.Errorf("failed to build reconciler metadata for %s: %w", entityName, err)
		}

		parentDep := rootRefDependency(schema)
		if parentDep == nil {
			return nil, fmt.Errorf("non-root entity %s has no parent dependency", entityName)
		}
		prefix := refConditionEntityName(parentDep)
		// ControlPlaneRef conditions are part of the hand-written Konnect API
		// contract and are shared by generated entities that reference a
		// KonnectGatewayControlPlane. Do not emit a duplicate declaration.
		if prefix == "ControlPlane" {
			continue
		}
		// When parentRef overrides the immediate parent, use the configured
		// parent entity kind as the condition prefix so that condition constants
		// reflect the actual referenced type (e.g. EventGatewayBackendCluster)
		// rather than the OpenAPI-derived ancestor (e.g. EventGateway).
		if rc.ParentRef != nil && rc.ParentEntityKind() != "" {
			prefix = rc.ParentEntityKind()
		}
		if prefix == "" {
			return nil, fmt.Errorf("failed to derive condition prefix for %s", entityName)
		}

		group := reconcilerConditionGroup{
			Prefix:               prefix,
			ReferencedEntityName: metadata.ParentEntityName,
		}
		if existing, ok := groupMap[prefix]; ok {
			if existing.ReferencedEntityName != group.ReferencedEntityName {
				return nil, fmt.Errorf(
					"condition prefix %q maps to both %q and %q",
					prefix,
					existing.ReferencedEntityName,
					group.ReferencedEntityName,
				)
			}
			continue
		}
		groupMap[prefix] = group
	}

	// Also add condition groups for cross-reference kinds (references: config).
	// Each unique referenced kind gets its own condition prefix.
	for entityName, refs := range g.config.References {
		_ = entityName
		for _, ref := range refs {
			for _, kind := range ref.Kinds {
				if existing, ok := groupMap[kind]; ok {
					if existing.ReferencedEntityName != kind {
						return nil, fmt.Errorf(
							"cross-reference condition prefix %q maps to both %q and %q",
							kind,
							existing.ReferencedEntityName,
							kind,
						)
					}
					continue
				}
				groupMap[kind] = reconcilerConditionGroup{
					Prefix:               kind,
					ReferencedEntityName: kind,
				}
			}
		}
	}

	if len(groupMap) == 0 {
		return nil, nil
	}

	// Sort prefixes to keep generated output deterministic while preserving the
	// map-based deduplication above.
	prefixes := make([]string, 0, len(groupMap))
	for prefix := range groupMap {
		prefixes = append(prefixes, prefix)
	}
	sort.Strings(prefixes)

	conditionGroups := make([]reconcilerConditionGroup, 0, len(prefixes))
	for _, prefix := range prefixes {
		conditionGroups = append(conditionGroups, groupMap[prefix])
	}

	tmpl := template.Must(template.New("reconcilerConditions").Parse(reconcilerConditionsTemplate))
	var buf strings.Builder
	data := struct {
		APIVersion      string
		ConditionGroups []reconcilerConditionGroup
	}{
		APIVersion:      g.config.APIVersion,
		ConditionGroups: conditionGroups,
	}
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, err
	}

	return &GeneratedFile{
		Name:    "zz_generated_reconciler_conditions.go",
		Content: buf.String(),
	}, nil
}

func (g *Generator) generateWatch(metadata reconcilerEntityMetadata, rc *config.ReconcilerConfig) (string, error) {
	tmpl := template.Must(template.New("watch").Parse(watchTemplate))
	if !rc.GetIsRoot() {
		tmpl = template.Must(template.New("childWatch").Parse(childWatchTemplate))
	}

	const konnectAPIAuthPackagePath = "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"

	apiAuthPackageAlias := g.config.APIGroupPackageAlias
	needsSeparateAPIAuthImport := g.config.APIGroupPackagePath != konnectAPIAuthPackagePath
	if needsSeparateAPIAuthImport {
		apiAuthPackageAlias = "konnectapiauthv1alpha1"
	}

	crossRefs := g.buildCrossRefWatchData(metadata.EntityName)
	watchSameParent := false
	for _, ref := range g.config.References[metadata.EntityName] {
		if !ref.WatchSameParent {
			continue
		}
		if len(ref.Kinds) != 1 {
			return "", fmt.Errorf("reference %q: watchSameParent requires exactly one kind", ref.Path)
		}
		target := g.config.ReconcilerConfig[ref.Kinds[0]]
		if rc == nil || target == nil || rc.GetIsRoot() || target.GetIsRoot() ||
			rc.ParentRef == nil || target.ParentRef == nil || rc.ParentRef.SupportsOnPremAIGateway || target.ParentRef.SupportsOnPremAIGateway ||
			rc.GatewayRef != nil || target.GatewayRef != nil || rc.ParentEntityKind() == "" ||
			rc.ParentEntityKind() != target.ParentEntityKind() ||
			rc.ParentEntityGroup(g.config.APIGroup) != target.ParentEntityGroup(g.config.APIGroup) ||
			rc.ParentEntityVersion(g.config.APIVersion) != target.ParentEntityVersion(g.config.APIVersion) {
			return "", fmt.Errorf("reference %q: watchSameParent requires matching configured parent GVKs and parent refs resolving to a single parent kind", ref.Path)
		}
		for i := range crossRefs {
			if crossRefs[i].RefKind == ref.Kinds[0] {
				crossRefs[i].WatchSameParent = true
			}
		}
		watchSameParent = true
	}

	// Referring entities whose reverseWatch references target this entity:
	// its controller watches them (enqueue<Entity>For<Referrer>), which must
	// not collide with a forward enqueue function for the same kind.
	reverseRefs := g.reverseWatchReferrers(metadata.EntityName)
	reverseRefs = slices.DeleteFunc(reverseRefs, func(rw reverseWatchReferrer) bool {
		if rw.Referrer != metadata.EntityName {
			return false
		}
		for i := range crossRefs {
			if crossRefs[i].RefKind == rw.Referrer {
				crossRefs[i].ReverseSelf = true
			}
		}
		return true
	})
	for _, rw := range reverseRefs {
		for _, cr := range crossRefs {
			if cr.RefKind == rw.Referrer {
				return "", fmt.Errorf("entity %q: reverseWatch from %q collides with its own reference to %q", metadata.EntityName, rw.Referrer, rw.Referrer)
			}
		}
	}

	var buf strings.Builder
	data := struct {
		EntityName              string
		EntityNameLowerCamel    string
		ParentEntityName        string
		ParentEntityVersion     string
		ParentRefFieldName      string
		ParentRefCustomTypeName string
		// ParentRefSupportsOnPremAIGateway is true when the custom parent ref
		// type can also target an OnPremAIGateway.
		ParentRefSupportsOnPremAIGateway bool
		GatewayRef                       *gatewayRefTemplateData
		// SkipsKonnectReconciliation is true when the entity's GatewayRef
		// field can reference gateways the Konnect reconciler does not manage.
		SkipsKonnectReconciliation bool
		APIAuthPackageAlias        string
		NeedsSeparateAPIAuthImport bool
		APIGroupPackagePath        string
		APIGroupPackageAlias       string
		NeedsSeparateParentImport  bool
		ParentAPIGroupPackagePath  string
		ParentAPIGroupPackageAlias string
		CrossRefs                  []crossRefWatchData
		ReverseRefs                []reverseWatchReferrer
		HasSecretRefs              bool
		HasConfigMapRefs           bool
		WatchSameParent            bool
	}{
		EntityName:           metadata.EntityName,
		EntityNameLowerCamel: metadata.EntityNameLowerCamel,
		ParentEntityName:     metadata.ParentEntityName,
		ParentEntityVersion:  metadata.ParentEntityVersion,
		ParentRefFieldName:   metadata.ParentRefFieldName,
		GatewayRef:           metadata.GatewayRef,
		ParentRefCustomTypeName: func() string {
			if rc != nil && rc.ParentRef != nil {
				return rc.ParentRef.TypeName
			}
			return ""
		}(),
		ParentRefSupportsOnPremAIGateway: rc != nil && rc.ParentRef != nil && rc.ParentRef.SupportsOnPremAIGateway,
		SkipsKonnectReconciliation:       metadata.GatewayRef != nil && len(metadata.GatewayRef.AdditionalKinds) > 0,
		APIAuthPackageAlias:              apiAuthPackageAlias,
		NeedsSeparateAPIAuthImport:       needsSeparateAPIAuthImport,
		APIGroupPackagePath:              metadata.APIGroupPackagePath,
		APIGroupPackageAlias:             metadata.APIGroupPackageAlias,
		NeedsSeparateParentImport:        metadata.ParentAPIGroupPackagePath != metadata.APIGroupPackagePath,
		ParentAPIGroupPackagePath:        metadata.ParentAPIGroupPackagePath,
		ParentAPIGroupPackageAlias:       metadata.ParentAPIGroupPackageAlias,
		CrossRefs:                        crossRefs,
		ReverseRefs:                      reverseRefs,
		HasSecretRefs:                    metadata.HasSecretRefs,
		HasConfigMapRefs:                 metadata.HasConfigMapRefs,
		WatchSameParent:                  watchSameParent,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func (g *Generator) generateIndex(metadata reconcilerEntityMetadata, rc *config.ReconcilerConfig) (string, error) {
	tmpl := template.Must(template.New("index").Parse(indexTemplate + secretRefIndexTemplates))
	if !rc.GetIsRoot() {
		tmpl = template.Must(template.New("childIndex").Parse(childIndexTemplate + secretRefIndexTemplates))
	}

	crossRefs := g.buildCrossRefWatchData(metadata.EntityName)

	// ObjectRefField extractors switch on the ObjectRefType* constants. When
	// the ObjectRef type is imported from a common package, that package must
	// be imported here too; otherwise the constants live in the API package
	// (already imported) and are qualified with its alias.
	objectRefTypePrefix := ""
	needsObjectRefImport := false
	objectRefImportPath := ""
	objectRefImportAlias := ""
	for _, cr := range crossRefs {
		if !cr.ObjectRefField {
			continue
		}
		if g.objectRefImported() {
			imp := g.config.CommonTypes.ObjectRef.Import
			objectRefTypePrefix = importQualifier(imp)
			needsObjectRefImport = true
			objectRefImportPath = imp.Path
			objectRefImportAlias = imp.Alias
		} else {
			objectRefTypePrefix = metadata.APIGroupPackageAlias + "."
		}
		break
	}

	// Indexes backing InjectInto references: on the referrer's InjectInto
	// target, and (reverseWatch) on the referenced entity's Konnect key.
	konnectKeyIndexes := g.konnectKeyIndexes(metadata.EntityName)
	literalTargetIndexes := g.literalTargetIndexes(metadata.EntityName)
	if rc.GetIsRoot() && (len(konnectKeyIndexes) > 0 || len(literalTargetIndexes) > 0) {
		return "", fmt.Errorf("entity %q: injectInto indexes are not supported for root entities", metadata.EntityName)
	}

	var buf strings.Builder
	data := struct {
		EntityName              string
		EntityNameLowerCamel    string
		ParentEntityName        string
		ParentRefFieldName      string
		ParentRefCustomTypeName string
		// ParentRefSupportsOnPremAIGateway is true when the custom parent ref
		// type can also target an OnPremAIGateway.
		ParentRefSupportsOnPremAIGateway bool
		GatewayRef                       *gatewayRefTemplateData
		APIGroupPackagePath              string
		APIGroupPackageAlias             string
		CrossRefs                        []crossRefWatchData
		KonnectKeyIndexes                []konnectKeyIndex
		LiteralTargetIndexes             []string
		HasSecretRefs                    bool
		ObjectRefTypePrefix              string
		NeedsObjectRefImport             bool
		ObjectRefImportPath              string
		ObjectRefImportAlias             string
	}{
		EntityName:           metadata.EntityName,
		EntityNameLowerCamel: metadata.EntityNameLowerCamel,
		ParentEntityName:     metadata.ParentEntityName,
		ParentRefFieldName:   metadata.ParentRefFieldName,
		GatewayRef:           metadata.GatewayRef,
		ParentRefCustomTypeName: func() string {
			if rc != nil && rc.ParentRef != nil {
				return rc.ParentRef.TypeName
			}
			return ""
		}(),
		ParentRefSupportsOnPremAIGateway: rc != nil && rc.ParentRef != nil && rc.ParentRef.SupportsOnPremAIGateway,
		APIGroupPackagePath:              metadata.APIGroupPackagePath,
		APIGroupPackageAlias:             metadata.APIGroupPackageAlias,
		CrossRefs:                        crossRefs,
		KonnectKeyIndexes:                konnectKeyIndexes,
		LiteralTargetIndexes:             literalTargetIndexes,
		HasSecretRefs:                    g.hasSecretRefs(metadata.EntityName),
		ObjectRefTypePrefix:              objectRefTypePrefix,
		NeedsObjectRefImport:             needsObjectRefImport,
		ObjectRefImportPath:              objectRefImportPath,
		ObjectRefImportAlias:             objectRefImportAlias,
	}

	if err := tmpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// buildCrossRefWatchData builds crossRefWatchData entries for an entity's
// references, grouped by referenced kind. Two reference fields sharing a kind
// contribute their accessor expressions to the same entry so exactly one watch,
// index field and extractor is emitted per distinct kind.
func (g *Generator) buildCrossRefWatchData(entityName string) []crossRefWatchData {
	refs := g.templateReferences(entityName)
	if len(refs) == 0 {
		return nil
	}
	byKind := make(map[string]*crossRefWatchData)
	// refsToKind is false for a kind one of whose references the
	// <Entity>RefsTo<Kind> accessor doesn't cover (see RefsToFunc).
	refsToKind := make(map[string]bool)
	var order []string
	for _, ref := range refs {
		// The extractor scans a []<RefType> slice for each contributing
		// reference. Nested references cross intermediate (possibly nil)
		// pointers, so they source their slice from the exported, nil-guarded
		// accessor in the API package; top-level array-typed references access
		// the spec field directly; a top-level scalar reference (e.g.
		// AIGatewaySNI's single "certificate" field) is wrapped in a
		// one-element slice literal so it scans the same way.
		var expr string
		switch {
		case ref.NestedRef, ref.OptionalRef:
			expr = fmt.Sprintf("%s.RefsAt%s%s(ent)", g.config.APIGroupPackageAlias, entityName, ref.GoResolverName)
		case ref.DirectScalarRef:
			expr = fmt.Sprintf("[]%s.%s{ent.Spec.APISpec.%s}", g.config.APIGroupPackageAlias, ref.TypeName(), ref.GoFieldName)
		default:
			expr = "ent.Spec.APISpec." + ref.GoFieldName
		}
		multiKind := len(ref.Kinds) > 1
		for _, kind := range ref.Kinds {
			cr, ok := byKind[kind]
			if !ok {
				cr = &crossRefWatchData{RefKind: kind}
				byKind[kind] = cr
				order = append(order, kind)
				refsToKind[kind] = true
			}
			if !ref.ReverseWatch || multiKind || ref.ObjectRefField || ref.NestedArrayList {
				refsToKind[kind] = false
			}
			if multiKind {
				cr.MultiKind = true
			}
			if ref.ObjectRefField {
				cr.ObjectRefField = true
			}
			cr.AccessorExprs = append(cr.AccessorExprs, crossRefAccessorExpr{Expr: expr, List: ref.NestedArrayList})
			if ref.InjectIntoGoFieldName != "" && !g.hasRootUnionEntity(entityName) {
				target := crossRefLiteralTarget{GoField: ref.InjectIntoGoFieldName, KonnectGetter: "GetKonnectID"}
				if ref.ResolvesToName {
					target.KonnectGetter = "GetKonnectName"
				}
				if !slices.Contains(cr.LiteralTargets, target) {
					cr.LiteralTargets = append(cr.LiteralTargets, target)
				}
			}
		}
	}
	result := make([]crossRefWatchData, 0, len(order))
	for _, kind := range order {
		if refsToKind[kind] {
			byKind[kind].RefsToFunc = fmt.Sprintf("%s.%sRefsTo%s", g.config.APIGroupPackageAlias, entityName, kind)
		}
		result = append(result, *byKind[kind])
	}
	return result
}

func (g *Generator) reconcilerEntityMetadata(
	entityName string,
	schema *parser.Schema,
	rc *config.ReconcilerConfig,
) (reconcilerEntityMetadata, error) {
	metadata := reconcilerEntityMetadata{
		EntityName:                 entityName,
		EntityNameLowerCamel:       toLowerCamel(entityName),
		APIGroupPackagePath:        g.config.APIGroupPackagePath,
		APIGroupPackageAlias:       g.config.APIGroupPackageAlias,
		ParentAPIGroupPackagePath:  g.config.APIGroupPackagePath,
		ParentAPIGroupPackageAlias: g.config.APIGroupPackageAlias,
		HasSecretRefs:              g.hasSecretRefs(entityName),
		HasConfigMapRefs:           g.hasConfigMapRefs(entityName),
	}

	if rc.GetIsRoot() {
		return metadata, nil
	}
	if len(schema.Dependencies) == 0 {
		return reconcilerEntityMetadata{}, fmt.Errorf("non-root entity %s has no parent dependency", entityName)
	}

	parentDep := schema.Dependencies[len(schema.Dependencies)-1]
	metadata.ParentRefFieldName = parentDep.FieldName
	metadata.ParentEntityName = parentDep.EntityName
	if rc.ParentEntityKind() != "" {
		metadata.ParentEntityName = rc.ParentEntityKind()
	}
	parentGroup := rc.ParentEntityGroup(g.config.APIGroup)
	metadata.ParentEntityVersion = rc.ParentEntityVersion(g.config.APIVersion)
	if parentGroup != g.config.APIGroup || metadata.ParentEntityVersion != g.config.APIVersion {
		metadata.ParentAPIGroupPackagePath, metadata.ParentAPIGroupPackageAlias = apiGroupPackagePathAndAlias(parentGroup, metadata.ParentEntityVersion)
	}
	if rc.ParentRef != nil {
		metadata.ParentRefFieldName = goFieldName(rc.ParentRef.FieldName)
	}
	metadata.GatewayRef = g.gatewayRefData(rc, parentDep)

	return metadata, nil
}

func apiGroupPackagePathAndAlias(apiGroup, apiVersion string) (string, string) {
	groupPrefix, _, _ := strings.Cut(apiGroup, ".")
	return fmt.Sprintf("github.com/kong/kong-operator/v2/api/%s/%s", groupPrefix, apiVersion),
		strings.ReplaceAll(groupPrefix, "-", "") + apiVersion
}

// toLowerCamel converts a PascalCase name to lowerCamelCase.
// e.g. "Portal" → "portal", "KonnectEventGateway" → "konnectEventControlPlane".
func toLowerCamel(s string) string {
	if s == "" {
		return s
	}
	// Find the boundary: lowercase the leading uppercase run.
	// For "KonnectEventGateway" → "konnectEventControlPlane"
	runes := []rune(s)
	i := 0
	for i < len(runes) && unicode.IsUpper(runes[i]) {
		i++
	}
	if i == 0 {
		return s
	}
	// If all chars are uppercase, lowercase all
	if i == len(runes) {
		return strings.ToLower(s)
	}
	// If more than one leading uppercase, lowercase all but the last
	// (the last starts the next word)
	if i > 1 {
		result := strings.ToLower(string(runes[:i-1])) + string(runes[i-1:])
		return result
	}
	// Single leading uppercase
	return strings.ToLower(string(runes[0])) + string(runes[1:])
}
