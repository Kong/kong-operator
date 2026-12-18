package konnecteventgateway

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	sdkkonnectcomp "github.com/Kong/sdk-konnect-go/models/components"
	sdkkonnectops "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	configurationv1alpha1 "github.com/kong/kong-operator/v2/api/configuration/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/sdkmocks"
)

// TestEventGatewayACLPolicyOnPassthrough checks an ACL policy isn't created in
// Konnect while its virtual cluster has aclMode passthrough, and is once the
// virtual cluster enforces ACLs: the change of the virtual cluster brings it
// back.
func TestEventGatewayACLPolicyOnPassthrough(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())
	factory := sdkmocks.NewMockSDKFactory(t)
	envtest.StartReconcilers(ctx, t, mgr, logs,
		newKonnectEntityReconciler[configurationv1alpha1.EventGatewayVirtualClusterPolicy](factory, mgr),
	)
	cl := mgr.GetClient()
	nsClient := client.NewNamespacedClient(cl, ns.Name)
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, nsClient)
	gateway := deploy.KonnectEventGateway(t, ctx, nsClient, apiAuth)
	const gatewayID = "gateway-id"
	envtest.UpdateKonnectEventGatewayStatusWithProgrammed(t, ctx, nsClient, gateway, gatewayID)

	// The backend cluster and the virtual cluster, in Konnect: their
	// reconcilers aren't started.
	deploy.EventGatewayBackendCluster(t, ctx, nsClient, gateway, deploy.WithName("backend"))
	vc := virtualCluster(t, ns.Name, "vc", "{name: backend}")
	vc.Spec.APISpec.AclMode = "passthrough"
	require.NoError(t, cl.Create(ctx, vc))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(vc), vc)) {
			return
		}
		vc.SetKonnectID("vc-id")
		vc.SetGatewayID(gatewayID)
		vc.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(vc.GetGeneration())}
		assert.NoError(ct, cl.Status().Update(ctx, vc))
	}, consts.WaitTime, consts.TickTime)

	var (
		mu      sync.Mutex
		created []string
	)
	sdk := factory.SDK.EventGatewayVirtualClusterPoliciesSDK
	sdk.EXPECT().CreateEventGatewayVirtualClusterClusterLevelPolicy(mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, sdkkonnectops.CreateEventGatewayVirtualClusterClusterLevelPolicyRequest, ...sdkkonnectops.Option) (*sdkkonnectops.CreateEventGatewayVirtualClusterClusterLevelPolicyResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			created = append(created, "acls")
			return &sdkkonnectops.CreateEventGatewayVirtualClusterClusterLevelPolicyResponse{
				EventGatewayPolicy: &sdkkonnectcomp.EventGatewayPolicy{ID: "acls-id"},
			}, nil
		}).Maybe()
	// The lookup by UID before a create.
	sdk.EXPECT().ListEventGatewayVirtualClusterClusterLevelPolicies(mock.Anything, mock.Anything).
		RunAndReturn(func(context.Context, sdkkonnectops.ListEventGatewayVirtualClusterClusterLevelPoliciesRequest, ...sdkkonnectops.Option) (*sdkkonnectops.ListEventGatewayVirtualClusterClusterLevelPoliciesResponse, error) {
			return &sdkkonnectops.ListEventGatewayVirtualClusterClusterLevelPoliciesResponse{
				RawResponse: &http.Response{Body: io.NopCloser(bytes.NewReader([]byte("[]")))},
			}, nil
		}).Maybe()
	wasCreated := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(created) > 0
	}

	acls := objectFromYAML[configurationv1alpha1.EventGatewayVirtualClusterPolicy](t, ns.Name, `
metadata: {name: acls}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec:
    type: acls
    acls:
      name: acls
      config:
        rules:
        - action: allow
          resourceType: topic
          operations: [{name: read}]
          resourceNames: {type: stat, stat: [{match: orders}]}
`)
	require.NoError(t, cl.Create(ctx, acls))
	programmed := func(t *testing.T, status metav1.ConditionStatus, message string) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			var got configurationv1alpha1.EventGatewayVirtualClusterPolicy
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(acls), &got)) {
				return
			}
			c := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(ct, c) {
				assert.Equal(ct, status, c.Status, c.Message)
				assert.Contains(ct, c.Message, message)
				if status == metav1.ConditionFalse {
					assert.Equal(ct, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
				}
			}
		}, consts.WaitTime, consts.TickTime)
	}
	programmed(t, metav1.ConditionFalse, "it is an ACL policy, and its virtual cluster, EventGatewayVirtualCluster "+ns.Name+
		"/vc, has spec.apiSpec.aclMode passthrough")
	require.False(t, wasCreated())

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(vc), vc)) {
			return
		}
		vc.Spec.APISpec.AclMode = "enforce_on_gateway"
		assert.NoError(ct, cl.Update(ctx, vc))
	}, consts.WaitTime, consts.TickTime)
	// Not retried on its own: the change of the virtual cluster brings it back.
	programmed(t, metav1.ConditionTrue, "")
	require.True(t, wasCreated())
}

// TestEventGatewayVirtualClusterPassthroughWithACL checks a virtual cluster
// switched to aclMode passthrough isn't updated in Konnect while an ACL policy
// of it Konnect holds, and is once the policy goes: the deletion of the policy
// brings it back.
func TestEventGatewayVirtualClusterPassthroughWithACL(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())
	factory := sdkmocks.NewMockSDKFactory(t)
	envtest.StartReconcilers(ctx, t, mgr, logs,
		newKonnectEntityReconciler[configurationv1alpha1.EventGatewayVirtualCluster](factory, mgr),
	)
	cl := mgr.GetClient()
	nsClient := client.NewNamespacedClient(cl, ns.Name)
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, nsClient)
	gateway := deploy.KonnectEventGateway(t, ctx, nsClient, apiAuth)
	const gatewayID = "gateway-id"
	envtest.UpdateKonnectEventGatewayStatusWithProgrammed(t, ctx, nsClient, gateway, gatewayID)

	// The backend cluster, in Konnect: its reconciler isn't started.
	backend := deploy.EventGatewayBackendCluster(t, ctx, nsClient, gateway, deploy.WithName("backend"))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(backend), backend)) {
			return
		}
		backend.SetKonnectID("backend-id")
		backend.SetGatewayID(gatewayID)
		backend.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(backend.GetGeneration())}
		assert.NoError(ct, cl.Status().Update(ctx, backend))
	}, consts.WaitTime, consts.TickTime)

	var (
		mu      sync.Mutex
		updates int
		// heldACLMode is the aclMode Konnect holds: the one last sent.
		heldACLMode sdkkonnectcomp.VirtualClusterACLMode
	)
	sdk := factory.SDK.EventGatewayVirtualClustersSDK
	sdk.EXPECT().CreateEventGatewayVirtualCluster(mock.Anything, gatewayID, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, req *sdkkonnectcomp.CreateVirtualClusterRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.CreateEventGatewayVirtualClusterResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			heldACLMode = req.ACLMode
			return &sdkkonnectops.CreateEventGatewayVirtualClusterResponse{
				VirtualCluster: &sdkkonnectcomp.VirtualCluster{ID: "vc-id"},
			}, nil
		}).Maybe()
	sdk.EXPECT().UpdateEventGatewayVirtualCluster(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, req sdkkonnectops.UpdateEventGatewayVirtualClusterRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateEventGatewayVirtualClusterResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			updates++
			heldACLMode = req.UpdateVirtualClusterRequest.ACLMode
			return &sdkkonnectops.UpdateEventGatewayVirtualClusterResponse{}, nil
		}).Maybe()
	// What Konnect holds, read while the virtual cluster isn't Programmed for
	// its generation.
	sdk.EXPECT().GetEventGatewayVirtualCluster(mock.Anything, gatewayID, "vc-id").
		RunAndReturn(func(context.Context, string, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetEventGatewayVirtualClusterResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			return &sdkkonnectops.GetEventGatewayVirtualClusterResponse{
				VirtualCluster: &sdkkonnectcomp.VirtualCluster{ID: "vc-id", ACLMode: heldACLMode},
			}, nil
		}).Maybe()
	// The lookup by UID before a create.
	sdk.EXPECT().ListEventGatewayVirtualClusters(mock.Anything, mock.Anything).
		Return(&sdkkonnectops.ListEventGatewayVirtualClustersResponse{
			ListVirtualClustersResponse: &sdkkonnectcomp.ListVirtualClustersResponse{},
		}, nil).Maybe()
	updated := func() int {
		mu.Lock()
		defer mu.Unlock()
		return updates
	}

	vc := virtualCluster(t, ns.Name, "vc", "{name: backend}")
	require.NoError(t, cl.Create(ctx, vc))
	programmedWithin := func(t *testing.T, status metav1.ConditionStatus, message string, wait time.Duration) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			var got configurationv1alpha1.EventGatewayVirtualCluster
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(vc), &got)) {
				return
			}
			c := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(ct, c) {
				assert.Equal(ct, status, c.Status, c.Message)
				assert.Equal(ct, got.Generation, c.ObservedGeneration)
				assert.Contains(ct, c.Message, message)
				if status == metav1.ConditionFalse {
					assert.Equal(ct, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
				}
			}
		}, wait, consts.TickTime)
	}
	programmed := func(t *testing.T, status metav1.ConditionStatus, message string) {
		t.Helper()
		programmedWithin(t, status, message, consts.WaitTime)
	}
	programmed(t, metav1.ConditionTrue, "")

	// An ACL policy of it, in Konnect: its reconciler isn't started.
	acls := objectFromYAML[configurationv1alpha1.EventGatewayVirtualClusterPolicy](t, ns.Name, `
metadata: {name: acls}
spec:
  eventGatewayVirtualClusterRef: {type: namespacedRef, namespacedRef: {name: vc}}
  apiSpec:
    type: acls
    acls:
      name: acls
      config:
        rules:
        - action: allow
          resourceType: topic
          operations: [{name: read}]
          resourceNames: {type: stat, stat: [{match: orders}]}
`)
	require.NoError(t, cl.Create(ctx, acls))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(acls), acls)) {
			return
		}
		acls.SetKonnectID("acls-id")
		acls.SetVirtualClusterID("vc-id")
		acls.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(acls.GetGeneration())}
		assert.NoError(ct, cl.Status().Update(ctx, acls))
	}, consts.WaitTime, consts.TickTime)

	before := updated()
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(vc), vc)) {
			return
		}
		vc.Spec.APISpec.AclMode = "passthrough"
		assert.NoError(ct, cl.Update(ctx, vc))
	}, consts.WaitTime, consts.TickTime)
	programmed(t, metav1.ConditionFalse, "its spec.apiSpec.aclMode is passthrough, and EventGatewayVirtualClusterPolicy "+ns.Name+"/acls is an ACL policy of it")
	require.Equal(t, before, updated())

	require.NoError(t, cl.Delete(ctx, acls))
	// Not retried on its own: the deletion of the policy brings it back.
	programmedWithin(t, metav1.ConditionTrue, "", 5*time.Second)
	require.Greater(t, updated(), before)
}

// TestEventGatewayBackendClusterDisallowingAnonymous checks a backend cluster
// switched to disallow anonymous virtual clusters isn't updated in Konnect
// while an anonymous virtual cluster of it Konnect holds, and is once the
// virtual cluster goes: the deletion of the virtual cluster brings it back.
func TestEventGatewayBackendClusterDisallowingAnonymous(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))

	mgr, logs := envtest.NewManager(t, ctx, cfg, scheme.Get())
	factory := sdkmocks.NewMockSDKFactory(t)
	envtest.StartReconcilers(ctx, t, mgr, logs,
		newKonnectEntityReconciler[configurationv1alpha1.EventGatewayBackendCluster](factory, mgr),
	)
	cl := mgr.GetClient()
	nsClient := client.NewNamespacedClient(cl, ns.Name)
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, nsClient)
	gateway := deploy.KonnectEventGateway(t, ctx, nsClient, apiAuth)
	const gatewayID = "gateway-id"
	envtest.UpdateKonnectEventGatewayStatusWithProgrammed(t, ctx, nsClient, gateway, gatewayID)

	var (
		mu      sync.Mutex
		updates int
	)
	// heldAllows is whether Konnect holds the backend cluster allowing
	// anonymous virtual clusters: as last sent.
	var heldAllows *bool
	sdk := factory.SDK.EventGatewayBackendClustersSDK
	sdk.EXPECT().CreateEventGatewayBackendCluster(mock.Anything, gatewayID, mock.Anything).
		RunAndReturn(func(_ context.Context, _ string, req *sdkkonnectcomp.CreateBackendClusterRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.CreateEventGatewayBackendClusterResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			heldAllows = req.InsecureAllowAnonymousVirtualClusterAuth
			return &sdkkonnectops.CreateEventGatewayBackendClusterResponse{
				BackendCluster: &sdkkonnectcomp.BackendCluster{ID: "backend-id"},
			}, nil
		}).Maybe()
	sdk.EXPECT().UpdateEventGatewayBackendCluster(mock.Anything, mock.Anything).
		RunAndReturn(func(_ context.Context, req sdkkonnectops.UpdateEventGatewayBackendClusterRequest, _ ...sdkkonnectops.Option) (*sdkkonnectops.UpdateEventGatewayBackendClusterResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			updates++
			heldAllows = req.UpdateBackendClusterRequest.InsecureAllowAnonymousVirtualClusterAuth
			return &sdkkonnectops.UpdateEventGatewayBackendClusterResponse{}, nil
		}).Maybe()
	// What Konnect holds, read while the backend cluster isn't Programmed for
	// its generation.
	sdk.EXPECT().GetEventGatewayBackendCluster(mock.Anything, gatewayID, "backend-id").
		RunAndReturn(func(context.Context, string, string, ...sdkkonnectops.Option) (*sdkkonnectops.GetEventGatewayBackendClusterResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			return &sdkkonnectops.GetEventGatewayBackendClusterResponse{
				BackendCluster: &sdkkonnectcomp.BackendCluster{ID: "backend-id", InsecureAllowAnonymousVirtualClusterAuth: heldAllows},
			}, nil
		}).Maybe()
	// The lookup by UID before a create.
	sdk.EXPECT().ListEventGatewayBackendClusters(mock.Anything, mock.Anything).
		Return(&sdkkonnectops.ListEventGatewayBackendClustersResponse{
			ListBackendClustersResponse: &sdkkonnectcomp.ListBackendClustersResponse{},
		}, nil).Maybe()
	updated := func() int {
		mu.Lock()
		defer mu.Unlock()
		return updates
	}

	backend := deploy.EventGatewayBackendCluster(t, ctx, nsClient, gateway, deploy.WithName("backend"))
	programmedWithin := func(t *testing.T, status metav1.ConditionStatus, message string, wait time.Duration) {
		t.Helper()
		require.EventuallyWithT(t, func(ct *assert.CollectT) {
			var got configurationv1alpha1.EventGatewayBackendCluster
			if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(backend), &got)) {
				return
			}
			c := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(ct, c) {
				assert.Equal(ct, status, c.Status, c.Message)
				assert.Equal(ct, got.Generation, c.ObservedGeneration)
				assert.Contains(ct, c.Message, message)
				if status == metav1.ConditionFalse {
					assert.Equal(ct, konnectv1alpha1.KonnectEntityProgrammedReasonInvalid, c.Reason)
				}
			}
		}, wait, consts.TickTime)
	}
	programmedWithin(t, metav1.ConditionTrue, "", consts.WaitTime)

	// An anonymous virtual cluster of it, in Konnect: its reconciler isn't
	// started.
	vc := virtualCluster(t, ns.Name, "vc", "{name: backend}")
	require.NoError(t, cl.Create(ctx, vc))
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(vc), vc)) {
			return
		}
		vc.SetKonnectID("vc-id")
		vc.SetGatewayID(gatewayID)
		vc.SetEventGatewayBackendClusterID("backend-id")
		vc.Status.Conditions = []metav1.Condition{envtest.ProgrammedCondition(vc.GetGeneration())}
		assert.NoError(ct, cl.Status().Update(ctx, vc))
	}, consts.WaitTime, consts.TickTime)

	before := updated()
	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		if !assert.NoError(ct, cl.Get(ctx, client.ObjectKeyFromObject(backend), backend)) {
			return
		}
		backend.Spec.APISpec.InsecureAllowAnonymousVirtualClusterAuth = "Disabled"
		assert.NoError(ct, cl.Update(ctx, backend))
	}, consts.WaitTime, consts.TickTime)
	programmedWithin(t, metav1.ConditionFalse, "and EventGatewayVirtualCluster "+ns.Name+"/vc does", consts.WaitTime)
	require.Equal(t, before, updated())

	require.NoError(t, cl.Delete(ctx, vc))
	// Not retried on its own: the deletion of the virtual cluster brings it
	// back.
	programmedWithin(t, metav1.ConditionTrue, "", 5*time.Second)
	require.Greater(t, updated(), before)
}
