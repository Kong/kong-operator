package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/google/uuid"
	"github.com/samber/mo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/controllers"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/util/builder"
	gwtypes "github.com/kong/kong-operator/v2/internal/types"
	"github.com/kong/kong-operator/v2/pkg/clientset/scheme"
)

func TestGetParentStatuses(t *testing.T) {
	t.Run("HTTPRoute", func(t *testing.T) {
		tests := []struct {
			name  string
			route *gwtypes.HTTPRoute
			want  map[string]*gwtypes.RouteParentStatus
		}{
			{
				name: "basic",
				route: &gwtypes.HTTPRoute{
					Name:      uuid.NewString(),
					Namespace: uuid.NewString(),
					Status: gwtypes.HTTPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("group").
										Kind("kind").
										Namespace("namespace").
										Name("name").
										SectionName("section1").
										Build(),
								},
							},
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"kind/namespace/name/section1": {
						ParentRef: builder.NewParentReference().
							Group("group").
							Kind("kind").
							Namespace("namespace").
							Name("name").
							SectionName("section1").
							Build(),
					},
				},
			},
			{
				name: "nil namespace",
				route: &gwtypes.HTTPRoute{
					Name:      uuid.NewString(),
					Namespace: "object-namespace",
					Status: gwtypes.HTTPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("group").
										Kind("kind").
										Name("name").
										SectionName("section1").
										Build(),
								},
							},
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"kind/object-namespace/name/section1": {
						ParentRef: builder.NewParentReference().
							Group("group").
							Kind("kind").
							Name("name").
							SectionName("section1").
							Build(),
					},
				},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assert.Equal(t, tt.want, getParentStatuses(tt.route, tt.route.Status.Parents))
			})
		}
	})

	t.Run("UDPRoute", func(t *testing.T) {
		tests := []struct {
			name  string
			route *gwtypes.UDPRoute
			want  map[string]*gwtypes.RouteParentStatus
		}{
			{
				name: "basic",
				route: &gwtypes.UDPRoute{
					Name:      uuid.NewString(),
					Namespace: uuid.NewString(),
					Status: gwtypes.UDPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("group").
										Kind("kind").
										Namespace("namespace").
										Name("name").
										Build(),
								},
							},
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"kind/namespace/name": {
						ParentRef: builder.NewParentReference().
							Group("group").
							Kind("kind").
							Namespace("namespace").
							Name("name").
							Build(),
					},
				},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assert.Equal(t, tt.want, getParentStatuses(tt.route, tt.route.Status.Parents))
			})
		}
	})

	t.Run("TCPRoute", func(t *testing.T) {
		tests := []struct {
			name  string
			route *gwtypes.TCPRoute
			want  map[string]*gwtypes.RouteParentStatus
		}{
			{
				name: "basic",
				route: &gwtypes.TCPRoute{
					Name:      uuid.NewString(),
					Namespace: uuid.NewString(),
					Status: gwtypes.TCPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("group").
										Kind("kind").
										Namespace("namespace").
										Name("name").
										Build(),
								},
							},
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"kind/namespace/name": {
						ParentRef: builder.NewParentReference().
							Group("group").
							Kind("kind").
							Namespace("namespace").
							Name("name").
							Build(),
					},
				},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assert.Equal(t, tt.want, getParentStatuses(tt.route, tt.route.Status.Parents))
			})
		}
	})

	t.Run("TLSRoute", func(t *testing.T) {
		tests := []struct {
			name  string
			route *gwtypes.TLSRoute
			want  map[string]*gwtypes.RouteParentStatus
		}{
			{
				name: "basic",
				route: &gwtypes.TLSRoute{
					Name:      uuid.NewString(),
					Namespace: uuid.NewString(),
					Status: gwtypes.TLSRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("group").
										Kind("kind").
										Namespace("namespace").
										Name("name").
										Build(),
								},
							},
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"kind/namespace/name/": {
						ParentRef: builder.NewParentReference().
							Group("group").
							Kind("kind").
							Namespace("namespace").
							Name("name").
							Build(),
					},
				},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				assert.Equal(t, tt.want, getParentStatuses(tt.route, tt.route.Status.Parents))
			})
		}
	})
}

// allNamespacesLookup is a ParentLookup that watches every namespace and
// resolves no object. Tests that only exercise the namespace scope use it.
type allNamespacesLookup struct{}

func (allNamespacesLookup) Gateway(string, string) (*gwtypes.Gateway, error) { return nil, nil }

func (allNamespacesLookup) ListenerSet(string, string) (*gwtypes.ListenerSet, error) {
	return nil, nil
}

func (allNamespacesLookup) Namespace(string) (*corev1.Namespace, error) { return nil, nil }

func (allNamespacesLookup) WatchesNamespace(string) bool { return true }

func TestParentStatusesForRoute(t *testing.T) {
	t.Run("HTTPRoute", func(t *testing.T) {
		tests := []struct {
			name     string
			route    *gwtypes.HTTPRoute
			statuses []gwtypes.RouteParentStatus
			gateways []supportedGatewayWithCondition
			want     map[string]*gwtypes.RouteParentStatus
			changed  bool
		}{
			{
				name: "no Programmed condition on a route, update and return true",
				route: &gwtypes.HTTPRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.HTTPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										SectionName("section1").
										Build(),
									ControllerName: GetControllerName(),
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
						listenerName: "section1",
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1/section1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							SectionName("section1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: true,
			},
			{
				name: "Programmed condition is as exptected on a route, don't update and return false",
				route: &gwtypes.HTTPRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.HTTPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										SectionName("section1").
										Build(),
									ControllerName: GetControllerName(),
									Conditions: []metav1.Condition{
										newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
									},
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
						listenerName: "section1",
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1/section1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							SectionName("section1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, changed, err := parentStatusesForRoute(tt.route, tt.route.Status.Parents, nil, controllers.OptionalNamespacedName{}, tt.gateways...)
				require.NoError(t, err)
				ignoreLastTransitionTime := cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")
				if !cmp.Equal(tt.want, got, ignoreLastTransitionTime) {
					assert.Equal(t, tt.want, got)
				}
				assert.Equal(t, tt.changed, changed)
			})
		}
	})

	t.Run("UDPRoute", func(t *testing.T) {
		tests := []struct {
			name     string
			route    *gwtypes.UDPRoute
			statuses []gwtypes.RouteParentStatus
			gateways []supportedGatewayWithCondition
			want     map[string]*gwtypes.RouteParentStatus
			changed  bool
		}{
			{
				name: "no Programmed condition on a route, update and return true",
				route: &gwtypes.UDPRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.UDPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										Build(),
									ControllerName: GetControllerName(),
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: true,
			},
			{
				name: "Programmed condition is as exptected on a route, don't update and return false",
				route: &gwtypes.UDPRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.UDPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										Build(),
									ControllerName: GetControllerName(),
									Conditions: []metav1.Condition{
										newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
									},
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, changed, err := parentStatusesForRoute(tt.route, tt.route.Status.Parents, nil, controllers.OptionalNamespacedName{}, tt.gateways...)
				require.NoError(t, err)
				ignoreLastTransitionTime := cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")
				if !cmp.Equal(tt.want, got, ignoreLastTransitionTime) {
					assert.Equal(t, tt.want, got)
				}
				assert.Equal(t, tt.changed, changed)
			})
		}
	})

	t.Run("TCPRoute", func(t *testing.T) {
		tests := []struct {
			name     string
			route    *gwtypes.TCPRoute
			statuses []gwtypes.RouteParentStatus
			gateways []supportedGatewayWithCondition
			want     map[string]*gwtypes.RouteParentStatus
			changed  bool
		}{
			{
				name: "no Programmed condition on a route, update and return true",
				route: &gwtypes.TCPRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.TCPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										Build(),
									ControllerName: GetControllerName(),
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: true,
			},
			{
				name: "Programmed condition is as exptected on a route, don't update and return false",
				route: &gwtypes.TCPRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.TCPRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										Build(),
									ControllerName: GetControllerName(),
									Conditions: []metav1.Condition{
										newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
									},
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, changed, err := parentStatusesForRoute(tt.route, tt.route.Status.Parents, nil, controllers.OptionalNamespacedName{}, tt.gateways...)
				require.NoError(t, err)
				ignoreLastTransitionTime := cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")
				if !cmp.Equal(tt.want, got, ignoreLastTransitionTime) {
					assert.Equal(t, tt.want, got)
				}
				assert.Equal(t, tt.changed, changed)
			})
		}
	})

	t.Run("TLSRoute", func(t *testing.T) {
		tests := []struct {
			name     string
			route    *gwtypes.TLSRoute
			statuses []gwtypes.RouteParentStatus
			gateways []supportedGatewayWithCondition
			want     map[string]*gwtypes.RouteParentStatus
			changed  bool
		}{
			{
				name: "no Programmed condition on a route, update and return true",
				route: &gwtypes.TLSRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.TLSRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										Build(),
									ControllerName: GetControllerName(),
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1/": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: true,
			},
			{
				name: "Programmed condition is as exptected on a route, don't update and return false",
				route: &gwtypes.TLSRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.TLSRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										Build(),
									ControllerName: GetControllerName(),
									Conditions: []metav1.Condition{
										newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
									},
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1/": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, changed, err := parentStatusesForRoute(tt.route, tt.route.Status.Parents, nil, controllers.OptionalNamespacedName{}, tt.gateways...)
				require.NoError(t, err)
				ignoreLastTransitionTime := cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")
				if !cmp.Equal(tt.want, got, ignoreLastTransitionTime) {
					assert.Equal(t, tt.want, got)
				}
				assert.Equal(t, tt.changed, changed)
			})
		}
	})

	t.Run("GRPCRoute", func(t *testing.T) {
		tests := []struct {
			name     string
			route    *gwtypes.GRPCRoute
			statuses []gwtypes.RouteParentStatus
			gateways []supportedGatewayWithCondition
			want     map[string]*gwtypes.RouteParentStatus
			changed  bool
		}{
			{
				name: "no Programmed condition on a route, update and return true",
				route: &gwtypes.GRPCRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.GRPCRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										SectionName("section1").
										Build(),
									ControllerName: GetControllerName(),
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
						listenerName: "section1",
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1/section1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							SectionName("section1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: true,
			},
			{
				name: "Programmed condition is as exptected on a route, don't update and return false",
				route: &gwtypes.GRPCRoute{
					Name:       uuid.NewString(),
					Namespace:  uuid.NewString(),
					Generation: 7,
					Status: gwtypes.GRPCRouteStatus{
						RouteStatus: gwtypes.RouteStatus{
							Parents: []gwtypes.RouteParentStatus{
								{
									ParentRef: builder.NewParentReference().
										Group("gateway.networking.k8s.io").
										Kind("Gateway").
										Namespace("namespace").
										Name("gateway1").
										SectionName("section1").
										Build(),
									ControllerName: GetControllerName(),
									Conditions: []metav1.Condition{
										newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
									},
								},
							},
						},
					},
				},
				gateways: []supportedGatewayWithCondition{
					{
						gateway: &gwtypes.Gateway{
							Name:      "gateway1",
							Namespace: "namespace",
						},
						condition: metav1.Condition{
							Type:   "Ready",
							Status: metav1.ConditionTrue,
							Reason: "Ready",
						},
						listenerName: "section1",
					},
				},
				want: map[string]*gwtypes.RouteParentStatus{
					"Gateway/namespace/gateway1/section1": {
						ParentRef: builder.NewParentReference().
							Group("gateway.networking.k8s.io").
							Kind("Gateway").
							Namespace("namespace").
							Name("gateway1").
							SectionName("section1").
							Build(),
						ControllerName: GetControllerName(),
						Conditions: []metav1.Condition{
							newCondition("Ready", metav1.ConditionTrue, "Ready", 7),
						},
					},
				},
				changed: false,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, changed, err := parentStatusesForRoute(tt.route, tt.route.Status.Parents, nil, controllers.OptionalNamespacedName{}, tt.gateways...)
				require.NoError(t, err)
				ignoreLastTransitionTime := cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")
				if !cmp.Equal(tt.want, got, ignoreLastTransitionTime) {
					assert.Equal(t, tt.want, got)
				}
				assert.Equal(t, tt.changed, changed)
			})
		}
	})
}

func TestInitializeParentStatusesWithProgrammedCondition(t *testing.T) {
	foreignParentStatus := gwtypes.RouteParentStatus{
		ParentRef: builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("Gateway").
			Namespace("namespace").
			Name("unmanaged-gateway").
			Build(),
		ControllerName: "gateway.networking.k8s.io/stale-controller",
		Conditions: []metav1.Condition{
			newCondition(string(gwtypes.RouteConditionAccepted), metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted), 7),
		},
	}
	ownParentStatus := gwtypes.RouteParentStatus{
		ParentRef: builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("Gateway").
			Namespace("namespace").
			Name("gateway1").
			Build(),
		ControllerName: GetControllerName(),
	}

	t.Run("foreign parent status entries are not modified", func(t *testing.T) {
		route := &gwtypes.HTTPRoute{
			Name:       uuid.NewString(),
			Namespace:  "namespace",
			Generation: 7,
		}
		foreign := foreignParentStatus
		parentStatuses := map[string]*gwtypes.RouteParentStatus{
			"namespace/unmanaged-gateway": &foreign,
			"namespace/gateway1":          &ownParentStatus,
		}

		changed := initializeParentStatusesWithProgrammedCondition(route, parentStatuses)

		assert.True(t, changed)
		// The foreign entry must be left exactly as seeded.
		assert.Equal(t, foreignParentStatus, foreign)
		// Our own entry gets the Programmed=Unknown condition.
		assert.Len(t, ownParentStatus.Conditions, 1)
		assert.Equal(t, string(ConditionTypeProgrammed), ownParentStatus.Conditions[0].Type)
		assert.Equal(t, metav1.ConditionUnknown, ownParentStatus.Conditions[0].Status)
	})

	t.Run("no changes when only a foreign parent status entry exists", func(t *testing.T) {
		route := &gwtypes.HTTPRoute{
			Name:       uuid.NewString(),
			Namespace:  "namespace",
			Generation: 7,
		}
		foreign := foreignParentStatus
		parentStatuses := map[string]*gwtypes.RouteParentStatus{
			"namespace/unmanaged-gateway": &foreign,
		}

		changed := initializeParentStatusesWithProgrammedCondition(route, parentStatuses)

		assert.False(t, changed)
		assert.Equal(t, foreignParentStatus, foreign)
	})
}

func TestGatewayParentStatusForRoutePropagatesConditionMessage(t *testing.T) {
	route := &gwtypes.HTTPRoute{
		Name:       "route",
		Namespace:  "namespace",
		Generation: 7,
	}
	message := "rules[0].retry.codes is unsupported: Kong Gateway cannot retry on HTTP response status codes"
	parentStatus := gatewayParentStatusForRoute(route, supportedGatewayWithCondition{
		gateway: &gwtypes.Gateway{
			Name:      "gateway",
			Namespace: "namespace",
		},
		condition: metav1.Condition{
			Type:    string(gwtypes.RouteConditionAccepted),
			Status:  metav1.ConditionFalse,
			Reason:  string(gwtypes.RouteReasonUnsupportedValue),
			Message: message,
		},
	})

	if assert.Len(t, parentStatus.Conditions, 1) {
		assert.Equal(t, message, parentStatus.Conditions[0].Message)
	}
}

func TestRouteParentStatusKey_DistinguishesKinds(t *testing.T) {
	gatewayParent := supportedGatewayWithCondition{
		gateway: &gwtypes.Gateway{Name: "x", Namespace: "ns"},
	}
	setParent := supportedGatewayWithCondition{
		gateway:     &gwtypes.Gateway{Name: "shared", Namespace: "infra"},
		listenerSet: &gwtypes.ListenerSet{Name: "x", Namespace: "ns"},
	}

	t.Run("HTTPRoute", func(t *testing.T) {
		route := &gwtypes.HTTPRoute{Name: "route", Namespace: "ns"}
		assert.Equal(t, "Gateway/ns/x/", routeParentStatusKey(route, gatewayParent))
		assert.Equal(t, "ListenerSet/ns/x/", routeParentStatusKey(route, setParent))
	})

	t.Run("TCPRoute", func(t *testing.T) {
		route := &gwtypes.TCPRoute{Name: "route", Namespace: "ns"}
		assert.Equal(t, "Gateway/ns/x", routeParentStatusKey(route, gatewayParent))
		assert.Equal(t, "ListenerSet/ns/x", routeParentStatusKey(route, setParent))
	})
}

func TestParentStatusesForRoute_ListenerSet(t *testing.T) {
	route := &gwtypes.HTTPRoute{
		Name:       "route",
		Namespace:  "team-a",
		Generation: 3,
	}
	setParent := supportedGatewayWithCondition{
		gateway:     &gwtypes.Gateway{Name: "shared", Namespace: "infra"},
		listenerSet: &gwtypes.ListenerSet{Name: "ls", Namespace: "team-a"},
		condition: metav1.Condition{
			Type:   string(gwtypes.RouteConditionAccepted),
			Status: metav1.ConditionTrue,
			Reason: string(gwtypes.RouteReasonAccepted),
		},
		listenerName: "ls-http",
	}

	got, changed, err := parentStatusesForRoute(route, nil, nil, controllers.OptionalNamespacedName{}, setParent)
	require.NoError(t, err)

	assert.True(t, changed)
	want := map[string]*gwtypes.RouteParentStatus{
		"ListenerSet/team-a/ls/ls-http": {
			ParentRef: builder.NewParentReference().
				Group("gateway.networking.k8s.io").
				Kind("ListenerSet").
				Namespace("team-a").
				Name("ls").
				SectionName("ls-http").
				Build(),
			ControllerName: GetControllerName(),
			Conditions: []metav1.Condition{
				newCondition(string(gwtypes.RouteConditionAccepted), metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted), 3),
			},
		},
	}
	assert.Empty(t, cmp.Diff(want, got, cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")))
}

func TestParentStatusesForRoute_PrunesUnresolvedListenerSet(t *testing.T) {
	accepted := newCondition(string(gwtypes.RouteConditionAccepted), metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted), 3)
	gatewayStatus := gwtypes.RouteParentStatus{
		ParentRef: builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("Gateway").
			Namespace("infra").
			Name("shared").
			Build(),
		ControllerName: GetControllerName(),
		Conditions:     []metav1.Condition{accepted},
	}
	ownSetStatus := gwtypes.RouteParentStatus{
		ParentRef: builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("ListenerSet").
			Namespace("team-a").
			Name("ls").
			Build(),
		ControllerName: GetControllerName(),
		Conditions:     []metav1.Condition{accepted},
	}
	foreignSetStatus := gwtypes.RouteParentStatus{
		ParentRef: builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("ListenerSet").
			Namespace("team-a").
			Name("other-ls").
			Build(),
		ControllerName: "example.com/other-controller",
		Conditions:     []metav1.Condition{accepted},
	}
	route := &gwtypes.HTTPRoute{
		Name:       "route",
		Namespace:  "team-a",
		Generation: 3,
		Status: gwtypes.HTTPRouteStatus{
			RouteStatus: gwtypes.RouteStatus{
				Parents: []gwtypes.RouteParentStatus{gatewayStatus, ownSetStatus, foreignSetStatus},
			},
		},
	}
	gatewayParent := supportedGatewayWithCondition{
		gateway: &gwtypes.Gateway{Name: "shared", Namespace: "infra"},
		condition: metav1.Condition{
			Type:   string(gwtypes.RouteConditionAccepted),
			Status: metav1.ConditionTrue,
			Reason: string(gwtypes.RouteReasonAccepted),
		},
	}

	got, changed, err := parentStatusesForRoute(route, route.Status.Parents, allNamespacesLookup{}, controllers.OptionalNamespacedName{}, gatewayParent)
	require.NoError(t, err)

	assert.True(t, changed)
	assert.Empty(t, cmp.Diff(map[string]*gwtypes.RouteParentStatus{
		"Gateway/infra/shared/":        &gatewayStatus,
		"ListenerSet/team-a/other-ls/": &foreignSetStatus,
	}, got, cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")))
}

func TestGatewayParentStatusForRoute_ParentKind(t *testing.T) {
	route := &gwtypes.HTTPRoute{Name: "route", Namespace: "team-a"}

	t.Run("Gateway parent", func(t *testing.T) {
		status := gatewayParentStatusForRoute(route, supportedGatewayWithCondition{
			gateway: &gwtypes.Gateway{Name: "shared", Namespace: "infra"},
		})
		assert.Equal(t, builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("Gateway").
			Namespace("infra").
			Name("shared").
			Build(), status.ParentRef)
	})

	t.Run("ListenerSet parent", func(t *testing.T) {
		status := gatewayParentStatusForRoute(route, supportedGatewayWithCondition{
			gateway:     &gwtypes.Gateway{Name: "shared", Namespace: "infra"},
			listenerSet: &gwtypes.ListenerSet{Name: "ls", Namespace: "team-a"},
		})
		assert.Equal(t, builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("ListenerSet").
			Namespace("team-a").
			Name("ls").
			Build(), status.ParentRef)
	})
}

func TestParentStatusesForRoute_PrunesOnlySpecifiedGatewayListenerSet(t *testing.T) {
	sharedGatewayNN := controllers.NewOptionalNamespacedName(mo.Some(k8stypes.NamespacedName{
		Namespace: "infra",
		Name:      "shared",
	}))
	accepted := newCondition(string(gwtypes.RouteConditionAccepted), metav1.ConditionTrue, string(gwtypes.RouteReasonAccepted), 3)
	setStatus := gwtypes.RouteParentStatus{
		ParentRef: builder.NewParentReference().
			Group("gateway.networking.k8s.io").
			Kind("ListenerSet").
			Namespace("team-b").
			Name("ls-b").
			Build(),
		ControllerName: GetControllerName(),
		Conditions:     []metav1.Condition{accepted},
	}
	newRoute := func() *gwtypes.HTTPRoute {
		return &gwtypes.HTTPRoute{
			Name:       "route",
			Namespace:  "team-a",
			Generation: 3,
			Status: gwtypes.HTTPRouteStatus{
				RouteStatus: gwtypes.RouteStatus{
					Parents: []gwtypes.RouteParentStatus{setStatus},
				},
			},
		}
	}
	setTargeting := func(gatewayName gwtypes.ObjectName) *gwtypes.ListenerSet {
		return &gwtypes.ListenerSet{
			Name:      "ls-b",
			Namespace: "team-b",
			Spec: gwtypes.ListenerSetSpec{
				ParentRef: gwtypes.ParentGatewayReference{
					Name:      gatewayName,
					Namespace: new(gwtypes.Namespace("infra")),
				},
			},
		}
	}
	runWith := func(t *testing.T, watched sets.Set[string], gatewayNN controllers.OptionalNamespacedName, funcs interceptor.Funcs, objects ...client.Object) (map[string]*gwtypes.RouteParentStatus, bool, error) {
		t.Helper()
		cl := fakeclient.NewClientBuilder().
			WithScheme(scheme.Scheme).
			WithObjects(objects...).
			WithInterceptorFuncs(funcs).
			Build()
		route := newRoute()
		return parentStatusesForRoute(route, route.Status.Parents, newClientParentLookup(t.Context(), cl, watched), gatewayNN)
	}
	run := func(t *testing.T, gatewayNN controllers.OptionalNamespacedName, funcs interceptor.Funcs, objects ...client.Object) (map[string]*gwtypes.RouteParentStatus, bool, error) {
		t.Helper()
		return runWith(t, nil, gatewayNN, funcs, objects...)
	}
	ignoreLastTransitionTime := cmpopts.IgnoreFields(metav1.Condition{}, "LastTransitionTime")

	t.Run("our entry for a set that targets another Gateway is kept", func(t *testing.T) {
		got, changed, err := run(t, sharedGatewayNN, interceptor.Funcs{}, setTargeting("other"))
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Empty(t, cmp.Diff(map[string]*gwtypes.RouteParentStatus{
			"ListenerSet/team-b/ls-b/": &setStatus,
		}, got, ignoreLastTransitionTime))
	})

	t.Run("our entry for a set that targets the specified Gateway is pruned", func(t *testing.T) {
		got, changed, err := run(t, sharedGatewayNN, interceptor.Funcs{}, setTargeting("shared"))
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, got)
	})

	t.Run("our entry for a missing set is pruned", func(t *testing.T) {
		got, changed, err := run(t, sharedGatewayNN, interceptor.Funcs{})
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, got)
	})

	t.Run("without a specified Gateway our entry is pruned without a lookup", func(t *testing.T) {
		got, changed, err := run(t, controllers.OptionalNamespacedName{}, interceptor.Funcs{}, setTargeting("other"))
		require.NoError(t, err)
		assert.True(t, changed)
		assert.Empty(t, got)
	})

	t.Run("our entry for a set in an unwatched namespace is kept", func(t *testing.T) {
		got, changed, err := runWith(t, sets.New("infra"), sharedGatewayNN, interceptor.Funcs{}, setTargeting("other"))
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Empty(t, cmp.Diff(map[string]*gwtypes.RouteParentStatus{
			"ListenerSet/team-b/ls-b/": &setStatus,
		}, got, ignoreLastTransitionTime))
	})

	t.Run("without a specified Gateway our entry for a set in an unwatched namespace is kept", func(t *testing.T) {
		got, changed, err := runWith(t, sets.New("infra"), controllers.OptionalNamespacedName{}, interceptor.Funcs{}, setTargeting("other"))
		require.NoError(t, err)
		assert.False(t, changed)
		assert.Empty(t, cmp.Diff(map[string]*gwtypes.RouteParentStatus{
			"ListenerSet/team-b/ls-b/": &setStatus,
		}, got, ignoreLastTransitionTime))
	})

	t.Run("a set lookup error is returned", func(t *testing.T) {
		lookupErr := errors.New("lookup failed")
		_, _, err := run(t, sharedGatewayNN, interceptor.Funcs{
			Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*gwtypes.ListenerSet); ok {
					return lookupErr
				}
				return cl.Get(ctx, key, obj, opts...)
			},
		}, setTargeting("shared"))
		require.ErrorIs(t, err, lookupErr)
	})
}

func TestParentStatusesForRoute_TLSRouteSections(t *testing.T) {
	route := &gwtypes.TLSRoute{Name: "route", Namespace: "ns", Generation: 3}
	accepted := metav1.Condition{
		Type:   string(gwtypes.RouteConditionAccepted),
		Status: metav1.ConditionTrue,
		Reason: string(gwtypes.RouteReasonAccepted),
	}
	gw := &gwtypes.Gateway{Name: "gw", Namespace: "ns"}
	termAndPass := []supportedGatewayWithCondition{
		{gateway: gw, listenerName: "term", condition: accepted},
		{gateway: gw, listenerName: "pass", condition: accepted},
	}

	got, _, err := parentStatusesForRoute(route, nil, nil, controllers.OptionalNamespacedName{}, termAndPass...)
	require.NoError(t, err)
	require.Len(t, got, 2, "a TLSRoute attached to two listeners needs one status entry per listener")
	assert.Contains(t, got, "Gateway/ns/gw/term")
	assert.Contains(t, got, "Gateway/ns/gw/pass")

	assert.Equal(t, "Gateway/ns/gw/term", routeParentStatusKey(route, parentRef{Kind: "Gateway", Name: "gw", Namespace: new("ns"), SectionName: new("term")}))
	assert.Equal(t, "Gateway/ns/gw/", routeParentStatusKey(route, parentRef{Kind: "Gateway", Name: "gw", Namespace: new("ns")}))
}
