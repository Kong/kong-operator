package index

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
)

func TestConsumePolicyChainIndexes(t *testing.T) {
	t.Parallel()
	chain := &configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChain{
		Name: "chain", Namespace: "ns",
		Spec: configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChainSpec{
			EventGatewayVirtualClusterRef: configurationv1alpha1.EventGatewayObjectRef{
				Type:          configurationv1alpha1.EventGatewayObjectRefTypeNamespacedRef,
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: "vc", Namespace: new("")},
			},
			APISpec: configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyChainAPISpec{
				Policies: []configurationv1alpha1.EventGatewayVirtualClusterConsumePolicyRef{
					{Name: "parent"},
					{Name: "child", Kind: "EventGatewayVirtualClusterConsumePolicy", Namespace: "ns"},
					{Name: "foreign", Namespace: "other"},
					{Name: "wrong-kind", Kind: "EventGatewayVirtualClusterProducePolicy"},
				},
			},
		},
	}
	assert.Equal(t, []string{"ns/vc"}, eventGatewayVirtualClusterConsumePolicyChainOnEventGatewayVirtualClusterRef(chain))
	assert.Equal(t, []string{"ns/parent", "ns/child", "other/foreign"}, eventGatewayVirtualClusterConsumePolicyChainOnEventGatewayVirtualClusterConsumePolicyRef(chain))
	assert.Nil(t, eventGatewayVirtualClusterConsumePolicyChainOnEventGatewayVirtualClusterRef(&configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain{}))
	assert.Nil(t, eventGatewayVirtualClusterConsumePolicyChainOnEventGatewayVirtualClusterConsumePolicyRef(&configurationv1alpha1.EventGatewayVirtualClusterProducePolicyChain{}))
}

// TestEventGatewayEntitiesKonnectEventGatewayIndex verifies that the entities
// directly under an Event Gateway are indexed by their KonnectEventGateway
// whether they reference it through spec.parentRef or the deprecated
// spec.gatewayRef, and by their OnPremEventGateway otherwise.
func TestEventGatewayEntitiesKonnectEventGatewayIndex(t *testing.T) {
	meta := metav1.ObjectMeta{Name: "obj", Namespace: "ns"}

	entities := []struct {
		name          string
		extract       func(client.Object) []string
		extractOnPrem func(client.Object) []string
		newEntity     func(*commonv1alpha1.GatewayRef, commonv1alpha1.ObjectRef) client.Object
	}{
		{
			name:          "EventGatewayBackendCluster",
			extract:       eventGatewayBackendClusterOnKonnectEventGatewayRef,
			extractOnPrem: eventGatewayBackendClusterOnOnPremEventGatewayRef,
			newEntity: func(p *commonv1alpha1.GatewayRef, g commonv1alpha1.ObjectRef) client.Object {
				return &configurationv1alpha1.EventGatewayBackendCluster{ObjectMeta: meta, Spec: configurationv1alpha1.EventGatewayBackendClusterSpec{ParentRef: p, GatewayRef: g}}
			},
		},
		{
			name:          "EventGatewayDataPlaneCertificate",
			extract:       eventGatewayDataPlaneCertificateOnKonnectEventGatewayRef,
			extractOnPrem: eventGatewayDataPlaneCertificateOnOnPremEventGatewayRef,
			newEntity: func(p *commonv1alpha1.GatewayRef, g commonv1alpha1.ObjectRef) client.Object {
				return &configurationv1alpha1.EventGatewayDataPlaneCertificate{ObjectMeta: meta, Spec: configurationv1alpha1.EventGatewayDataPlaneCertificateSpec{ParentRef: p, GatewayRef: g}}
			},
		},
		{
			name:          "EventGatewayListener",
			extract:       eventGatewayListenerOnKonnectEventGatewayRef,
			extractOnPrem: eventGatewayListenerOnOnPremEventGatewayRef,
			newEntity: func(p *commonv1alpha1.GatewayRef, g commonv1alpha1.ObjectRef) client.Object {
				return &configurationv1alpha1.EventGatewayListener{ObjectMeta: meta, Spec: configurationv1alpha1.EventGatewayListenerSpec{ParentRef: p, GatewayRef: g}}
			},
		},
		{
			name:          "EventGatewaySchemaRegistry",
			extract:       eventGatewaySchemaRegistryOnKonnectEventGatewayRef,
			extractOnPrem: eventGatewaySchemaRegistryOnOnPremEventGatewayRef,
			newEntity: func(p *commonv1alpha1.GatewayRef, g commonv1alpha1.ObjectRef) client.Object {
				return &configurationv1alpha1.EventGatewaySchemaRegistry{ObjectMeta: meta, Spec: configurationv1alpha1.EventGatewaySchemaRegistrySpec{ParentRef: p, GatewayRef: g}}
			},
		},
		{
			name:          "EventGatewayStaticKey",
			extract:       eventGatewayStaticKeyOnKonnectEventGatewayRef,
			extractOnPrem: eventGatewayStaticKeyOnOnPremEventGatewayRef,
			newEntity: func(p *commonv1alpha1.GatewayRef, g commonv1alpha1.ObjectRef) client.Object {
				return &configurationv1alpha1.EventGatewayStaticKey{ObjectMeta: meta, Spec: configurationv1alpha1.EventGatewayStaticKeySpec{ParentRef: p, GatewayRef: g}}
			},
		},
		{
			name:          "EventGatewayTLSTrustBundle",
			extract:       eventGatewayTLSTrustBundleOnKonnectEventGatewayRef,
			extractOnPrem: eventGatewayTLSTrustBundleOnOnPremEventGatewayRef,
			newEntity: func(p *commonv1alpha1.GatewayRef, g commonv1alpha1.ObjectRef) client.Object {
				return &configurationv1alpha1.EventGatewayTLSTrustBundle{ObjectMeta: meta, Spec: configurationv1alpha1.EventGatewayTLSTrustBundleSpec{ParentRef: p, GatewayRef: g}}
			},
		},
	}

	const (
		group = "konnect.konghq.com"
		kind  = "KonnectEventGateway"
	)
	refs := []struct {
		name       string
		parentRef  *commonv1alpha1.GatewayRef
		gatewayRef commonv1alpha1.ObjectRef
		want       []string
		wantOnPrem []string
	}{
		{
			name: "deprecated gatewayRef",
			gatewayRef: commonv1alpha1.ObjectRef{
				Type:          commonv1alpha1.ObjectRefTypeNamespacedRef,
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: "gw"},
			},
			want: []string{"ns/gw"},
		},
		{
			name: "deprecated gatewayRef in another namespace",
			gatewayRef: commonv1alpha1.ObjectRef{
				Type:          commonv1alpha1.ObjectRefTypeNamespacedRef,
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: "gw", Namespace: new("other")},
			},
			want: []string{"other/gw"},
		},
		{
			name: "deprecated gatewayRef with konnectID is not indexed",
			gatewayRef: commonv1alpha1.ObjectRef{
				Type:      commonv1alpha1.ObjectRefTypeKonnectID,
				KonnectID: new("8ae65120-cdec-4310-84c1-4b19caf67967"),
			},
		},
		{
			name:      "parentRef",
			parentRef: &commonv1alpha1.GatewayRef{Group: group, Kind: kind, Name: "gw"},
			want:      []string{"ns/gw"},
		},
		{
			name:      "parentRef in another namespace",
			parentRef: &commonv1alpha1.GatewayRef{Group: group, Kind: kind, Name: "gw", Namespace: new("other")},
			want:      []string{"other/gw"},
		},
		{
			name:       "on-prem parentRef is only in the on-prem index",
			parentRef:  &commonv1alpha1.GatewayRef{Group: "eventgateway.konghq.com", Kind: "OnPremEventGateway", Name: "gw"},
			wantOnPrem: []string{"ns/gw"},
		},
		{
			name:       "on-prem parentRef in another namespace",
			parentRef:  &commonv1alpha1.GatewayRef{Group: "eventgateway.konghq.com", Kind: "OnPremEventGateway", Name: "gw", Namespace: new("other")},
			wantOnPrem: []string{"other/gw"},
		},
		{
			name:       "on-prem parentRef with an empty namespace",
			parentRef:  &commonv1alpha1.GatewayRef{Group: "eventgateway.konghq.com", Kind: "OnPremEventGateway", Name: "gw", Namespace: new("")},
			wantOnPrem: []string{"ns/gw"},
		},
		{
			name: "no reference is not indexed",
		},
	}

	for _, e := range entities {
		t.Run(e.name, func(t *testing.T) {
			for _, r := range refs {
				t.Run(r.name, func(t *testing.T) {
					obj := e.newEntity(r.parentRef, r.gatewayRef)
					assert.Equal(t, r.want, e.extract(obj), "KonnectEventGateway index")
					assert.Equal(t, r.wantOnPrem, e.extractOnPrem(obj), "OnPremEventGateway index")
				})
			}
		})
	}
}
