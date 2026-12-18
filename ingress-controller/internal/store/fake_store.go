package store

import (
	"bytes"
	"fmt"
	"reflect"

	"github.com/go-logr/zapr"
	"github.com/samber/lo"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	netv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/cli-runtime/pkg/printers"
	"k8s.io/client-go/tools/cache"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"
	gatewayv1beta1 "sigs.k8s.io/gateway-api/apis/v1beta1"
	"sigs.k8s.io/yaml"

	configurationv1 "github.com/kong/kong-operator/v2/api/configuration/v1"
	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	configurationv1beta1 "github.com/kong/kong-operator/v2/api/configuration/v1beta1"
	incubatorv1alpha1 "github.com/kong/kong-operator/v2/api/incubator/v1alpha1"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/annotations"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
)

// FakeObjects can be used to populate a fake Store.
type FakeObjects struct {
	IngressesV1        []*netv1.Ingress
	IngressClassesV1   []*netv1.IngressClass
	HTTPRoutes         []*gwtypes.HTTPRoute
	UDPRoutes          []*gwtypes.UDPRoute
	TCPRoutes          []*gwtypes.TCPRoute
	TLSRoutes          []*gwtypes.TLSRoute
	GRPCRoutes         []*gwtypes.GRPCRoute
	ReferenceGrants    []*gwtypes.ReferenceGrant
	Gateways           []*gwtypes.Gateway
	ListenerSets       []*gwtypes.ListenerSet
	GatewayClasses     []*gwtypes.GatewayClass
	BackendTLSPolicies []*gwtypes.BackendTLSPolicy

	IngressClassParametersV1alpha1 []*configurationv1alpha1.IngressClassParameters
	Services                       []*corev1.Service
	EndpointSlices                 []*discoveryv1.EndpointSlice
	Namespaces                     []*corev1.Namespace
	Secrets                        []*corev1.Secret
	ConfigMaps                     []*corev1.ConfigMap
	KongPlugins                    []*configurationv1.KongPlugin
	KongClusterPlugins             []*configurationv1.KongClusterPlugin

	KongConsumers        []*configurationv1.KongConsumer
	KongConsumerGroups   []*configurationv1beta1.KongConsumerGroup
	KongUpstreamPolicies []*configurationv1beta1.KongUpstreamPolicy
	KongServiceFacades   []*incubatorv1alpha1.KongServiceFacade
	KongVaults           []*configurationv1alpha1.KongVault
	KongCustomEntities   []*configurationv1alpha1.KongCustomEntity

	KongServicesV1Alpha1      []*configurationv1alpha1.KongService
	KongRoutesV1Alpha1        []*configurationv1alpha1.KongRoute
	KongUpstreamsV1Alpha1     []*configurationv1alpha1.KongUpstream
	KongTargetsV1Alpha1       []*configurationv1alpha1.KongTarget
	KongCertificatesV1Alpha1  []*configurationv1alpha1.KongCertificate
	KongCACertificatesV1Alpha1 []*configurationv1alpha1.KongCACertificate
	KongSNIsV1Alpha1          []*configurationv1alpha1.KongSNI
	KongPluginBindingsV1Alpha1 []*configurationv1alpha1.KongPluginBinding
}

// NewFakeStore creates a store backed by the objects passed in as arguments.
func NewFakeStore(
	objects FakeObjects,
) (Storer, error) {
	var s Storer

	ingressV1Store := cache.NewStore(namespacedKeyFunc)
	for _, ingress := range objects.IngressesV1 {
		err := ingressV1Store.Add(ingress)
		if err != nil {
			return nil, err
		}
	}
	ingressClassV1Store := cache.NewStore(clusterWideKeyFunc)
	for _, ingress := range objects.IngressClassesV1 {
		err := ingressClassV1Store.Add(ingress)
		if err != nil {
			return nil, err
		}
	}
	IngressClassParametersV1alpha1Store := cache.NewStore(clusterWideKeyFunc)
	for _, IngressClassParametersV1alpha1 := range objects.IngressClassParametersV1alpha1 {
		err := IngressClassParametersV1alpha1Store.Add(IngressClassParametersV1alpha1)
		if err != nil {
			return nil, err
		}
	}
	httprouteStore := cache.NewStore(namespacedKeyFunc)
	for _, httproute := range objects.HTTPRoutes {
		if err := httprouteStore.Add(httproute); err != nil {
			return nil, err
		}
	}
	udprouteStore := cache.NewStore(namespacedKeyFunc)
	for _, udproute := range objects.UDPRoutes {
		if err := udprouteStore.Add(udproute); err != nil {
			return nil, err
		}
	}
	tcprouteStore := cache.NewStore(namespacedKeyFunc)
	for _, tcproute := range objects.TCPRoutes {
		if err := tcprouteStore.Add(tcproute); err != nil {
			return nil, err
		}
	}
	tlsrouteStore := cache.NewStore(namespacedKeyFunc)
	for _, tlsroute := range objects.TLSRoutes {
		if err := tlsrouteStore.Add(tlsroute); err != nil {
			return nil, err
		}
	}
	grpcrouteStore := cache.NewStore(namespacedKeyFunc)
	for _, grpcroute := range objects.GRPCRoutes {
		if err := grpcrouteStore.Add(grpcroute); err != nil {
			return nil, err
		}
	}
	referencegrantStore := cache.NewStore(namespacedKeyFunc)
	for _, referencegrant := range objects.ReferenceGrants {
		if err := referencegrantStore.Add(referencegrant); err != nil {
			return nil, err
		}
	}
	gatewayStore := cache.NewStore(namespacedKeyFunc)
	for _, gw := range objects.Gateways {
		if err := gatewayStore.Add(gw); err != nil {
			return nil, err
		}
	}
	listenerSetStore := cache.NewStore(namespacedKeyFunc)
	for _, ls := range objects.ListenerSets {
		if err := listenerSetStore.Add(ls); err != nil {
			return nil, err
		}
	}
	gatewayClassStore := cache.NewStore(clusterWideKeyFunc)
	for _, gwc := range objects.GatewayClasses {
		if err := gatewayClassStore.Add(gwc); err != nil {
			return nil, err
		}
	}
	backendTLSPolicyStore := cache.NewStore(namespacedKeyFunc)
	for _, policy := range objects.BackendTLSPolicies {
		if err := backendTLSPolicyStore.Add(policy); err != nil {
			return nil, err
		}
	}

	serviceStore := cache.NewStore(namespacedKeyFunc)
	for _, s := range objects.Services {
		err := serviceStore.Add(s)
		if err != nil {
			return nil, err
		}
	}
	secretsStore := cache.NewStore(namespacedKeyFunc)
	for _, s := range objects.Secrets {
		err := secretsStore.Add(s)
		if err != nil {
			return nil, err
		}
	}
	configMapStore := cache.NewStore(namespacedKeyFunc)
	for _, s := range objects.ConfigMaps {
		if err := configMapStore.Add(s); err != nil {
			return nil, err
		}
	}
	endpointSliceStore := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.EndpointSlices {
		err := endpointSliceStore.Add(e)
		if err != nil {
			return nil, err
		}
	}
	namespaceStore := cache.NewStore(clusterWideKeyFunc)
	for _, n := range objects.Namespaces {
		if err := namespaceStore.Add(n); err != nil {
			return nil, err
		}
	}

	consumerStore := cache.NewStore(namespacedKeyFunc)
	for _, c := range objects.KongConsumers {
		err := consumerStore.Add(c)
		if err != nil {
			return nil, err
		}
	}
	consumerGroupStore := cache.NewStore(namespacedKeyFunc)
	for _, c := range objects.KongConsumerGroups {
		err := consumerGroupStore.Add(c)
		if err != nil {
			return nil, err
		}
	}
	kongPluginsStore := cache.NewStore(namespacedKeyFunc)
	for _, p := range objects.KongPlugins {
		err := kongPluginsStore.Add(p)
		if err != nil {
			return nil, err
		}
	}
	kongClusterPluginsStore := cache.NewStore(clusterWideKeyFunc)
	for _, p := range objects.KongClusterPlugins {
		err := kongClusterPluginsStore.Add(p)
		if err != nil {
			return nil, err
		}
	}
	kongUpstreamPolicyStore := cache.NewStore(namespacedKeyFunc)
	for _, p := range objects.KongUpstreamPolicies {
		err := kongUpstreamPolicyStore.Add(p)
		if err != nil {
			return nil, err
		}
	}
	kongServiceFacade := cache.NewStore(namespacedKeyFunc)
	for _, s := range objects.KongServiceFacades {
		err := kongServiceFacade.Add(s)
		if err != nil {
			return nil, err
		}
	}
	kongVaultStore := cache.NewStore(clusterWideKeyFunc)
	for _, v := range objects.KongVaults {
		err := kongVaultStore.Add(v)
		if err != nil {
			return nil, err
		}
	}
	kongCustomEntityStore := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongCustomEntities {
		if err := kongCustomEntityStore.Add(e); err != nil {
			return nil, err
		}
	}
	kongServiceV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongServicesV1Alpha1 {
		if err := kongServiceV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}
	kongRouteV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongRoutesV1Alpha1 {
		if err := kongRouteV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}
	kongUpstreamV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongUpstreamsV1Alpha1 {
		if err := kongUpstreamV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}
	kongTargetV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongTargetsV1Alpha1 {
		if err := kongTargetV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}
	kongCertificateV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongCertificatesV1Alpha1 {
		if err := kongCertificateV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}
	kongCACertificateV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongCACertificatesV1Alpha1 {
		if err := kongCACertificateV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}
	kongSNIV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongSNIsV1Alpha1 {
		if err := kongSNIV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}
	kongPluginBindingV1Alpha1Store := cache.NewStore(namespacedKeyFunc)
	for _, e := range objects.KongPluginBindingsV1Alpha1 {
		if err := kongPluginBindingV1Alpha1Store.Add(e); err != nil {
			return nil, err
		}
	}

	s = &Store{
		stores: CacheStores{
			IngressV1:        ingressV1Store,
			IngressClassV1:   ingressClassV1Store,
			HTTPRoute:        httprouteStore,
			UDPRoute:         udprouteStore,
			TCPRoute:         tcprouteStore,
			TLSRoute:         tlsrouteStore,
			GRPCRoute:        grpcrouteStore,
			ReferenceGrant:   referencegrantStore,
			Gateway:          gatewayStore,
			ListenerSet:      listenerSetStore,
			GatewayClass:     gatewayClassStore,
			BackendTLSPolicy: backendTLSPolicyStore,

			Service:       serviceStore,
			EndpointSlice: endpointSliceStore,
			Namespace:     namespaceStore,
			Secret:        secretsStore,
			ConfigMap:     configMapStore,
			Plugin:        kongPluginsStore,
			ClusterPlugin: kongClusterPluginsStore,
			Consumer:      consumerStore,
			ConsumerGroup: consumerGroupStore,

			IngressClassParametersV1alpha1: IngressClassParametersV1alpha1Store,
			KongUpstreamPolicy:             kongUpstreamPolicyStore,
			KongServiceFacade:              kongServiceFacade,
			KongVault:                      kongVaultStore,
			KongCustomEntity:               kongCustomEntityStore,
			KongServiceV1Alpha1:            kongServiceV1Alpha1Store,
			KongRouteV1Alpha1:              kongRouteV1Alpha1Store,
			KongUpstreamV1Alpha1:           kongUpstreamV1Alpha1Store,
			KongTargetV1Alpha1:             kongTargetV1Alpha1Store,
			KongCertificateV1Alpha1:        kongCertificateV1Alpha1Store,
			KongCACertificateV1Alpha1:      kongCACertificateV1Alpha1Store,
			KongSNIV1Alpha1:                kongSNIV1Alpha1Store,
			KongPluginBindingV1Alpha1:      kongPluginBindingV1Alpha1Store,
		},
		ingressClass:          annotations.DefaultIngressClass,
		isValidIngressClass:   annotations.IngressClassValidatorFuncFromObjectMeta(annotations.DefaultIngressClass),
		isValidIngressV1Class: annotations.IngressClassValidatorFuncFromV1Ingress(annotations.DefaultIngressClass),
		ingressClassMatching:  annotations.ExactClassMatch,
		logger:                zapr.NewLogger(zap.NewNop()),
	}
	return s, nil
}

// NewFakeStoreEmpty creates a store with no objects.
func NewFakeStoreEmpty() Storer {
	s, err := NewFakeStore(FakeObjects{})
	if err != nil {
		panic("NewEmptyFakeStore returns error - bug in the code: " + err.Error())
	}
	return s
}

// MarshalToYAML marshals the contents of every object in the store as YAML, separated by "---".
// This is useful for debugging.
func (objects FakeObjects) MarshalToYAML() ([]byte, error) {
	// In many cases objects we'd like to dump do not have their GVK set, so we need to set it manually based on
	// their known type - otherwise the YAML dump will not work.
	typeToGVK := map[reflect.Type]schema.GroupVersionKind{
		reflect.TypeFor[*netv1.Ingress]():                                netv1.SchemeGroupVersion.WithKind("Ingress"),
		reflect.TypeFor[*netv1.IngressClass]():                           netv1.SchemeGroupVersion.WithKind("IngressClass"),
		reflect.TypeFor[*gwtypes.HTTPRoute]():                            schema.GroupVersion(gatewayv1.GroupVersion).WithKind("HTTPRoute"),
		reflect.TypeFor[*gwtypes.UDPRoute]():                             schema.GroupVersion(gatewayv1.GroupVersion).WithKind("UDPRoute"),
		reflect.TypeFor[*gwtypes.TCPRoute]():                             schema.GroupVersion(gatewayv1.GroupVersion).WithKind("TCPRoute"),
		reflect.TypeFor[*gwtypes.TLSRoute]():                             schema.GroupVersion(gatewayv1.GroupVersion).WithKind("TLSRoute"),
		reflect.TypeFor[*gwtypes.GRPCRoute]():                            schema.GroupVersion(gatewayv1.GroupVersion).WithKind("GRPCRoute"),
		reflect.TypeFor[*gwtypes.ReferenceGrant]():                       schema.GroupVersion(gatewayv1beta1.GroupVersion).WithKind("ReferenceGrant"),
		reflect.TypeFor[*gwtypes.Gateway]():                              schema.GroupVersion(gatewayv1.GroupVersion).WithKind("Gateway"),
		reflect.TypeFor[*gwtypes.ListenerSet]():                          schema.GroupVersion(gatewayv1.GroupVersion).WithKind("ListenerSet"),
		reflect.TypeFor[*gwtypes.GatewayClass]():                         schema.GroupVersion(gatewayv1.GroupVersion).WithKind("GatewayClass"),
		reflect.TypeFor[*gwtypes.BackendTLSPolicy]():                     schema.GroupVersion(gatewayv1.GroupVersion).WithKind("BackendTLSPolicy"),
		reflect.TypeFor[*configurationv1alpha1.IngressClassParameters](): configurationv1alpha1.SchemeGroupVersion.WithKind("IngressClassParameters"),
		reflect.TypeFor[*corev1.Service]():                               corev1.SchemeGroupVersion.WithKind("Service"),
		reflect.TypeFor[*discoveryv1.EndpointSlice]():                    discoveryv1.SchemeGroupVersion.WithKind("EndpointSlice"),
		reflect.TypeFor[*corev1.Namespace]():                             corev1.SchemeGroupVersion.WithKind("Namespace"),
		reflect.TypeFor[*corev1.Secret]():                                corev1.SchemeGroupVersion.WithKind("Secret"),
		reflect.TypeFor[*configurationv1.KongPlugin]():                   configurationv1.GroupVersion.WithKind("KongPlugin"),
		reflect.TypeFor[*configurationv1.KongClusterPlugin]():            configurationv1.GroupVersion.WithKind("KongClusterPlugin"),
		reflect.TypeFor[*configurationv1.KongConsumer]():                 configurationv1.GroupVersion.WithKind("KongConsumer"),
		reflect.TypeFor[*configurationv1beta1.KongConsumerGroup]():       configurationv1beta1.GroupVersion.WithKind("KongConsumerGroup"),
		reflect.TypeFor[*configurationv1alpha1.KongVault]():              configurationv1alpha1.GroupVersion.WithKind(configurationv1alpha1.KongVaultKind),
		reflect.TypeFor[*configurationv1alpha1.KongCustomEntity]():       configurationv1alpha1.GroupVersion.WithKind(configurationv1alpha1.KongCustomEntityKind),
	}

	out := &bytes.Buffer{}

	// fillGVKAndAppendToBuffer is a helper function that sets the GVK of the given object and appends it to the output.
	fillGVKAndAppendToBuffer := func(obj runtime.Object) error {
		gvk, ok := typeToGVK[reflect.TypeOf(obj)]
		if !ok {
			return fmt.Errorf("unknown type: %T", obj)
		}
		obj.GetObjectKind().SetGroupVersionKind(gvk)
		b, err := marshalObjToYAML(obj)
		if err != nil {
			return err
		}
		out.WriteString("---\n")
		out.Write(b)
		return nil
	}

	// Let's gather all objects in a single generic slice.
	var allObjects []any
	allObjects = append(allObjects, lo.ToAnySlice(objects.IngressesV1)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.IngressClassesV1)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.HTTPRoutes)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.UDPRoutes)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.TCPRoutes)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.TLSRoutes)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.GRPCRoutes)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.ReferenceGrants)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.Gateways)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.ListenerSets)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.GatewayClasses)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.BackendTLSPolicies)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.IngressClassParametersV1alpha1)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.Services)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.EndpointSlices)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.Namespaces)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.Secrets)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.KongPlugins)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.KongClusterPlugins)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.KongConsumers)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.KongConsumerGroups)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.KongVaults)...)
	allObjects = append(allObjects, lo.ToAnySlice(objects.KongCustomEntities)...)

	for _, obj := range allObjects {
		if err := fillGVKAndAppendToBuffer(obj.(runtime.Object)); err != nil {
			return nil, err
		}
	}

	return out.Bytes(), nil
}

// marshalObjToYAML marshals the given object as YAML.
// It uses the JSON printer to dump the object as JSON, and then converts the JSON to YAML because some of the objects
// we want to dump do not have YAML tags.
func marshalObjToYAML(obj runtime.Object) ([]byte, error) {
	buff := bytes.Buffer{}
	printer := printers.JSONPrinter{}
	err := printer.PrintObj(obj, &buff)
	if err != nil {
		return nil, err
	}

	return yaml.JSONToYAML(buff.Bytes())
}
