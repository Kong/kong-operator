package konnectother

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	aiconfigurationv1alpha1 "github.com/kong/kong-operator/v2/api/aiconfiguration/v1alpha1"
	commonv1alpha1 "github.com/kong/kong-operator/v2/api/common/v1alpha1"
	konnectv1alpha1 "github.com/kong/kong-operator/v2/api/konnect/v1alpha1"
	"github.com/kong/kong-operator/v2/controller/konnect"
	"github.com/kong/kong-operator/v2/controller/konnect/ops"
	sdkops "github.com/kong/kong-operator/v2/controller/konnect/ops/sdk"
	"github.com/kong/kong-operator/v2/modules/manager/logging"
	"github.com/kong/kong-operator/v2/modules/manager/scheme"
	"github.com/kong/kong-operator/v2/test/envtest"
	"github.com/kong/kong-operator/v2/test/envtest/consts"
	"github.com/kong/kong-operator/v2/test/helpers/deploy"
	"github.com/kong/kong-operator/v2/test/mocks/metricsmocks"
)

const (
	settingsGatewayID   = "ai-gateway-settings"
	settingsGatewayPath = "/v1/ai-gateways/" + settingsGatewayID
)

type settingsRequest struct {
	method string
	body   string
}

// fakeKonnectAIGatewaySettings intercepts the real SDK's wire requests without contacting Konnect.
type fakeKonnectAIGatewaySettings struct {
	t          *testing.T
	rejectPUT  bool
	mu         sync.Mutex
	stored     string
	requestLog []settingsRequest
}

func (f *fakeKonnectAIGatewaySettings) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		defer req.Body.Close()
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	status := http.StatusOK
	var response string
	switch {
	case req.Method == http.MethodGet && req.URL.RequestURI() == settingsGatewayPath+"/expected-config-version":
		response = `{"expected_config_version":"1"}`
	case req.Method == http.MethodGet && req.URL.RequestURI() == settingsGatewayPath+"/settings?view=stored":
		f.requestLog = append(f.requestLog, settingsRequest{method: req.Method})
		response = f.stored
	case req.Method == http.MethodPut && req.URL.RequestURI() == settingsGatewayPath+"/settings":
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		f.requestLog = append(f.requestLog, settingsRequest{method: req.Method, body: string(body)})
		if f.rejectPUT && string(body) != "{}" {
			status = http.StatusBadRequest
			response = `{"status":400,"title":"Bad Request","detail":"settings write rejected by test"}`
			break
		}
		f.stored = string(body)
		response = f.stored
	default:
		f.t.Errorf("unexpected Konnect request: %s %s", req.Method, req.URL.RequestURI())
		status = http.StatusNotFound
		response = `{"status":404,"title":"Not Found"}`
	}

	w := httptest.NewRecorder()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.WriteString(response); err != nil {
		return nil, err
	}
	return w.Result(), nil
}

func (f *fakeKonnectAIGatewaySettings) snapshot() ([]settingsRequest, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requestLog), f.stored
}

func settingSpec(value string) aiconfigurationv1alpha1.AIGatewaySettingAPISpec {
	return aiconfigurationv1alpha1.AIGatewaySettingAPISpec{
		Observability: aiconfigurationv1alpha1.AIGatewaySettingsObservability{
			AccessLogs: aiconfigurationv1alpha1.AIGatewaySettingsObservabilityAccessLogs{Enabled: value},
		},
		BudgetStatus:       aiconfigurationv1alpha1.AIGatewaySettingsBudgetStatus{Exposed: value},
		AccessPolicyEngine: aiconfigurationv1alpha1.AIGatewaySettingsAccessPolicyEngine{Enabled: value},
	}
}

func setupAIGatewaySetting(
	t *testing.T, ctx context.Context, remote *fakeKonnectAIGatewaySettings,
) (client.Client, *aiconfigurationv1alpha1.AIGatewaySetting, func(*testing.T)) {
	t.Helper()
	cfg, ns := envtest.Setup(t, ctx, scheme.Get(), envtest.WithInstallGatewayCRDs(true))
	cl := client.NewNamespacedClient(envtest.NewControllerClient(t, scheme.Get(), cfg), ns.Name)
	apiAuth := deploy.KonnectAPIAuthConfigurationWithProgrammed(t, ctx, cl)
	gateway := deploy.KonnectAIGateway(t, ctx, cl, apiAuth)
	updateKonnectAIGatewayStatusWithProgrammed(t, ctx, cl, gateway, settingsGatewayID)

	setting := &aiconfigurationv1alpha1.AIGatewaySetting{
		Name:      "settings",
		Namespace: ns.Name,
		Spec: aiconfigurationv1alpha1.AIGatewaySettingSpec{
			AIGatewayRef: aiconfigurationv1alpha1.AIGatewayRef{
				NamespacedRef: &commonv1alpha1.NamespacedRef{Name: gateway.Name},
			},
			APISpec: settingSpec("Enabled"),
		},
	}
	factory := sdkops.NewSDKFactory(sdkops.WithHTTPClient(&http.Client{Transport: remote}))
	start := func(t *testing.T) {
		t.Helper()
		mgr, logs := envtest.NewManager(t, t.Context(), cfg, scheme.Get())
		envtest.StartReconcilers(t.Context(), t, mgr, logs,
			konnect.NewKonnectEntityReconciler(
				factory, logging.DevelopmentMode, mgr.GetClient(),
				konnect.WithKonnectEntitySyncPeriod[aiconfigurationv1alpha1.AIGatewaySetting](250*time.Millisecond),
				konnect.WithMetricRecorder[aiconfigurationv1alpha1.AIGatewaySetting](&metricsmocks.MockRecorder{}),
				// Make unchanged periodic reconciles observable as GETs even with a fixed config version.
				konnect.WithConfigVersionTracker[aiconfigurationv1alpha1.AIGatewaySetting](
					ops.NewConfigVersionTracker(consts.KonnectInfiniteSyncTime, time.Nanosecond),
				),
			),
		)
	}
	return cl, setting, start
}

func TestAIGatewaySettingLifecycle(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()

	const enabled = `{"observability":{"access_logs":{"enabled":true}},"budget_status":{"exposed":true},"access_policy_engine":{"enabled":true}}`
	const disabled = `{"observability":{"access_logs":{"enabled":false}},"budget_status":{"exposed":false},"access_policy_engine":{"enabled":false}}`
	remote := &fakeKonnectAIGatewaySettings{t: t, stored: "{}"}
	cl, setting, start := setupAIGatewaySetting(t, ctx, remote)
	key := client.ObjectKeyFromObject(setting)

	read := func() (*aiconfigurationv1alpha1.AIGatewaySetting, error) {
		var got aiconfigurationv1alpha1.AIGatewaySetting
		return &got, cl.Get(ctx, key, &got)
	}
	waitForSync := func(t *testing.T, generation int64) *aiconfigurationv1alpha1.AIGatewaySetting {
		t.Helper()
		var got *aiconfigurationv1alpha1.AIGatewaySetting
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			obj, err := read()
			if !assert.NoError(c, err) {
				return
			}
			got = obj
			programmed := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(c, programmed) {
				assert.Equal(c, metav1.ConditionTrue, programmed.Status)
				assert.Equal(c, generation, programmed.ObservedGeneration)
			}
			assert.Empty(c, got.GetKonnectID(), "a settings singleton has no entity ID")
			assert.Equal(c, settingsGatewayID, got.GetGatewayID())
			assert.Contains(c, got.Finalizers, konnect.KonnectCleanupFinalizer)
			if s := got.GetSyncStatus(); assert.NotNil(c, s) {
				assert.NotEmpty(c, s.PayloadHash)
				assert.NotEmpty(c, s.RepresentationHash)
			}
		}, consts.WaitTime, consts.TickTime)
		return got
	}
	checkPUT := func(t *testing.T, req settingsRequest, want string) {
		t.Helper()
		require.Equal(t, http.MethodPut, req.method)
		var body map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(req.body), &body))
		var labels map[string]string
		require.NoError(t, json.Unmarshal(body["labels"], &labels))
		assert.Equal(t, string(setting.UID), labels[ops.KubernetesUIDLabelKey])
		delete(body, "labels")
		actual, err := json.Marshal(body)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(actual))
	}
	waitForGETsOnly := func(t *testing.T, after int) {
		t.Helper()
		// A second GET proves the first verification finished, so an illicit PUT after it cannot race this check.
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			requests, _ := remote.snapshot()
			if assert.GreaterOrEqual(c, len(requests)-after, 2) {
				for _, req := range requests[after:] {
					assert.Equal(c, http.MethodGet, req.method)
				}
			}
		}, consts.WaitTime, consts.TickTime)
	}

	t.Run("create and update through parent PUT", func(t *testing.T) {
		start(t)
		require.NoError(t, cl.Create(ctx, setting))
		current := waitForSync(t, setting.Generation)
		requests, _ := remote.snapshot()
		require.NotEmpty(t, requests)
		checkPUT(t, requests[0], enabled)

		originalHash := current.GetSyncStatus().PayloadHash
		current.Spec.APISpec = settingSpec("Disabled")
		require.NoError(t, cl.Update(ctx, current))
		setting.Generation = current.Generation
		updated := waitForSync(t, setting.Generation)
		assert.NotEqual(t, originalHash, updated.GetSyncStatus().PayloadHash)
		afterUpdate, stored := remote.snapshot()
		var updates []settingsRequest
		for _, req := range afterUpdate[len(requests):] {
			if req.method == http.MethodPut {
				updates = append(updates, req)
			}
		}
		require.Len(t, updates, 1)
		checkPUT(t, updates[0], disabled)
		assert.JSONEq(t, updates[0].body, stored)
		waitForGETsOnly(t, len(afterUpdate))
	})

	t.Run("restart verifies unchanged settings and preserves status.sync", func(t *testing.T) {
		before := waitForSync(t, setting.Generation)
		requests, _ := remote.snapshot()
		start(t)
		waitForGETsOnly(t, len(requests))
		after := waitForSync(t, setting.Generation)
		assert.Equal(t, before.GetSyncStatus(), after.GetSyncStatus())
	})

	t.Run("restart verifies and corrects drift", func(t *testing.T) {
		before := waitForSync(t, setting.Generation)
		requests, desired := remote.snapshot()
		var drifted map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(desired), &drifted))
		drifted["budget_status"] = json.RawMessage(`{"exposed":true}`)
		rawDrift, err := json.Marshal(drifted)
		require.NoError(t, err)
		remote.mu.Lock()
		remote.stored = string(rawDrift)
		remote.mu.Unlock()

		start(t)
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			calls, stored := remote.snapshot()
			if assert.GreaterOrEqual(c, len(calls)-len(requests), 2) {
				assert.Equal(c, http.MethodGet, calls[len(requests)].method)
				assert.Equal(c, http.MethodPut, calls[len(requests)+1].method)
				assert.JSONEq(c, desired, calls[len(requests)+1].body)
				assert.JSONEq(c, desired, stored)
			}
			got, err := read()
			if assert.NoError(c, err) {
				assert.Equal(c, before.GetSyncStatus(), got.GetSyncStatus(), "repair restores the original representation")
			}
		}, consts.WaitTime, consts.TickTime)
	})

	t.Run("delete resets owned settings", func(t *testing.T) {
		requests, _ := remote.snapshot()
		require.NoError(t, cl.Delete(ctx, setting))
		start(t)
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			_, err := read()
			assert.True(c, apierrors.IsNotFound(err), "wanted finalizer removal, got %v", err)
		}, consts.WaitTime, consts.TickTime)
		calls, stored := remote.snapshot()
		deletion := calls[len(requests):]
		require.GreaterOrEqual(t, len(deletion), 2)
		assert.Equal(t, http.MethodGet, deletion[0].method)
		var resets []settingsRequest
		for _, req := range deletion {
			if req.method == http.MethodPut {
				resets = append(resets, req)
			}
		}
		require.Len(t, resets, 1)
		assert.JSONEq(t, `{}`, resets[0].body)
		assert.JSONEq(t, `{}`, stored)
	})
}

func TestAIGatewaySettingDeleteAfterFailedCreatePreservesUnownedSettings(t *testing.T) {
	t.Parallel()
	ctx, cancel := envtest.Context(t, t.Context())
	defer cancel()

	const unowned = `{"budget_status":{"exposed":true},"labels":{"source":"external"}}`
	remote := &fakeKonnectAIGatewaySettings{t: t, rejectPUT: true, stored: unowned}
	cl, setting, start := setupAIGatewaySetting(t, ctx, remote)
	key := client.ObjectKeyFromObject(setting)
	require.NoError(t, cl.Create(ctx, setting))

	t.Run("first PUT fails", func(t *testing.T) {
		start(t)
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			var got aiconfigurationv1alpha1.AIGatewaySetting
			if !assert.NoError(c, cl.Get(ctx, key, &got)) {
				return
			}
			programmed := meta.FindStatusCondition(got.Status.Conditions, konnectv1alpha1.KonnectEntityProgrammedConditionType)
			if assert.NotNil(c, programmed) {
				assert.Equal(c, metav1.ConditionFalse, programmed.Status)
				assert.Contains(c, programmed.Message, "settings write rejected by test")
			}
			assert.True(c, controllerutil.ContainsFinalizer(&got, konnect.KonnectCleanupFinalizer))
			assert.Nil(c, got.GetSyncStatus())
		}, consts.WaitTime, consts.TickTime)
	})

	requests, stored := remote.snapshot()
	require.NotEmpty(t, requests)
	assert.Equal(t, http.MethodPut, requests[0].method)
	assert.JSONEq(t, unowned, stored)

	t.Run("delete only checks ownership and removes the finalizer", func(t *testing.T) {
		require.NoError(t, cl.Delete(ctx, setting))
		start(t)
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			err := cl.Get(ctx, key, &aiconfigurationv1alpha1.AIGatewaySetting{})
			assert.True(c, apierrors.IsNotFound(err), "wanted finalizer removal, got %v", err)
		}, consts.WaitTime, consts.TickTime)
		calls, stored := remote.snapshot()
		deletion := calls[len(requests):]
		require.NotEmpty(t, deletion)
		for _, req := range deletion {
			assert.Equal(t, http.MethodGet, req.method)
		}
		assert.JSONEq(t, unowned, stored)
	})
}
