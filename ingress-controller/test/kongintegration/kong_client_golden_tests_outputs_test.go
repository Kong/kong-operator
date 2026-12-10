package kongintegration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blang/semver/v4"
	"github.com/go-logr/logr"
	"github.com/go-logr/zapr"
	"github.com/kong/go-database-reconciler/pkg/dump"
	"github.com/kong/go-database-reconciler/pkg/file"
	"github.com/kong/go-kong/kong"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	"github.com/kong/kong-operator/v2/ingress-controller/internal/adminapi"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/sendconfig"
	"github.com/kong/kong-operator/v2/ingress-controller/internal/logging"
	managercfg "github.com/kong/kong-operator/v2/ingress-controller/pkg/manager/config"
	"github.com/kong/kong-operator/v2/ingress-controller/test/helpers/konnect"
	"github.com/kong/kong-operator/v2/ingress-controller/test/kongintegration/containers"
	"github.com/kong/kong-operator/v2/ingress-controller/test/testenv"
	"github.com/kong/kong-operator/v2/test"
)

const (
	// timeout is the total budget for a golden output to be accepted by Kong.
	// It must comfortably exceed requestTimeout so more than one attempt fits -
	// otherwise a single slow request consumes the whole budget and the retry
	// loop never runs a second time.
	timeout = 60 * time.Second
	// requestTimeout bounds a single POST /config. The Admin API client has no
	// http.Client.Timeout (see internal/adminapi/kong.go), so without this the
	// only deadline is the long-lived parent test context.
	requestTimeout = 15 * time.Second
	tick           = 250 * time.Millisecond

	// konnectTimeout is the total budget for a golden output to be accepted by Konnect,
	// including waits requested by Konnect with 429 responses.
	konnectTimeout = 2 * time.Minute
	// konnectAttemptTimeout bounds a single sync attempt (reading the current state and
	// applying the diff). The Konnect Admin API client has no http.Client.Timeout (see
	// internal/adminapi/kong.go), so without it a Konnect request that gets no response
	// blocks the attempt until the whole budget runs out.
	konnectAttemptTimeout = 30 * time.Second
)

// TestKongClientGoldenTestsOutputs ensures that the KongClient's golden tests outputs are accepted by Kong.
func TestKongClientGoldenTestsOutputs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	// By default, run only non-EE tests.
	goldenTestsOutputsPaths := lo.Filter(allGoldenTestsOutputsPaths(t), func(path string, _ int) bool {
		return !strings.Contains(path, "-ee/") // Skip Enterprise tests.
	})
	// If the Kong Enterprise is enabled, run all tests.
	if testenv.KongEnterpriseEnabled() {
		goldenTestsOutputsPaths = allGoldenTestsOutputsPaths(t)
	}

	expressionRoutesOutputsPaths := lo.Filter(goldenTestsOutputsPaths, func(path string, _ int) bool {
		return strings.Contains(path, "expression-routes-on_")
	})
	defaultOutputsPaths := lo.Filter(goldenTestsOutputsPaths, func(path string, _ int) bool {
		return strings.Contains(path, "default_")
	})

	t.Logf("will test %d expression routes outputs and %d default ones", len(expressionRoutesOutputsPaths), len(defaultOutputsPaths))

	t.Run("expressions router", func(t *testing.T) {
		t.Parallel()

		kongC := containers.NewKong(ctx, t, containers.KongWithRouterFlavor("expressions"))

		kongClient, err := adminapi.NewKongAPIClient(kongC.AdminURL(ctx, t), managercfg.AdminAPIClientConfig{}, "")
		require.NoError(t, err)

		for _, goldenTestOutputPath := range expressionRoutesOutputsPaths {
			t.Run(goldenTestOutputPath, func(t *testing.T) {
				ensureGoldenTestOutputIsAccepted(ctx, t, goldenTestOutputPath, kongClient)
			})
		}
	})

	t.Run("default", func(t *testing.T) {
		t.Parallel()

		kongC := containers.NewKong(ctx, t, containers.KongWithRouterFlavor("traditional"))
		kongClient, err := adminapi.NewKongAPIClient(kongC.AdminURL(ctx, t), managercfg.AdminAPIClientConfig{}, "")
		require.NoError(t, err)

		for _, goldenTestOutputPath := range defaultOutputsPaths {
			t.Run(goldenTestOutputPath, func(t *testing.T) {
				ensureGoldenTestOutputIsAccepted(ctx, t, goldenTestOutputPath, kongClient)
			})
		}
	})
}

// TestKongClientGoldenTestsOutputs ensures that the KongClient's golden tests outputs are accepted by Konnect Control Plane
// Admin API.
func TestKongClientGoldenTestsOutputs_Konnect(t *testing.T) {
	if test.KonnectAccessToken() == "" {
		t.Skip("Konnect token is not available, skipping test")
	}
	if !testenv.KongEnterpriseEnabled() {
		t.Skip("Kong Enterprise is not enabled, skipping Konnect test")
	}
	if testenv.KongTag() == "" {
		t.Skip("TEST_KONG_TAG is not set, skipping Konnect test")
	}
	t.Parallel()

	ctx := t.Context()

	gatewayTag := testenv.KongTag()
	gatewayTag = trimEnterpriseTagToSemver(gatewayTag)

	systemAccountID := konnect.CreateTestSystemAccount(ctx, t)
	_, token := konnect.CreateTestSystemAccountToken(ctx, t, systemAccountID)
	cpID := konnect.CreateTestControlPlane(ctx, t, token)
	cert, key := konnect.CreateClientCertificate(ctx, t, cpID, token)
	adminAPIClient := konnect.CreateKonnectAdminAPIClient(t, cpID, cert, key)
	baseLogger := newKonnectGoldenTestLogger(t)

	for _, goldenTestOutputPath := range allGoldenTestsOutputsPaths(t) {
		t.Run(goldenTestOutputPath, func(t *testing.T) {
			logger := baseLogger.WithValues("golden", goldenTestOutputPath)
			updateStrategy := sendconfig.NewUpdateStrategyDBModeKonnect(
				adminAPIClient.AdminAPIClient(),
				dump.Config{
					KonnectControlPlane: cpID,
				},
				semver.MustParse(gatewayTag),
				concurrency,
				logger,
			)
			ensureGoldenTestOutputIsAcceptedByKonnect(ctx, t, logger, goldenTestOutputPath, updateStrategy)
		})
	}
}

// ensureGoldenTestOutputIsAcceptedByKonnect syncs a golden output to the Konnect Control Plane, retrying
// until it is accepted or konnectTimeout runs out. Attempts run one at a time and each is bounded by
// konnectAttemptTimeout, so a Konnect request that gets no response fails its attempt instead of the
// whole budget, and every failed attempt is logged.
func ensureGoldenTestOutputIsAcceptedByKonnect(
	ctx context.Context,
	t *testing.T,
	logger logr.Logger,
	goldenTestOutputPath string,
	updateStrategy *sendconfig.UpdateStrategyDBMode,
) {
	goldenTestOutput, err := os.ReadFile(goldenTestOutputPath)
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(goldenTestOutput, &file.Content{}))

	deadline := time.Now().Add(konnectTimeout)
	for attempt := 1; ; attempt++ {
		start := time.Now()
		err := updateKonnectWithGoldenTestOutput(ctx, logger, updateStrategy, goldenTestOutput, deadline)
		if err == nil {
			logger.Info("Golden output accepted by Konnect", "attempt", attempt, "duration", time.Since(start))
			return
		}
		logger.Error(err, "Golden output not accepted by Konnect", "attempt", attempt, "duration", time.Since(start))

		wait := tick
		if apiErr, ok := errors.AsType[*kong.APIError](err); ok && apiErr.Code() == http.StatusTooManyRequests {
			if details, ok := apiErr.Details().(kong.ErrTooManyRequestsDetails); ok {
				wait = max(details.RetryAfter, tick)
			}
		}
		if remaining := max(time.Until(deadline), 0); wait >= remaining {
			t.Fatalf("golden output not accepted by Konnect within %s after %d attempts (next attempt in %s, %s left), last error: %v",
				konnectTimeout, attempt, wait, remaining.Round(time.Millisecond), err)
		}

		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			t.Fatalf("test context done after %d attempts: %v, last error: %v", attempt, ctx.Err(), err)
		}
	}
}

// updateKonnectWithGoldenTestOutput runs a single sync attempt, bounded by konnectAttemptTimeout and by the
// overall deadline.
func updateKonnectWithGoldenTestOutput(
	ctx context.Context,
	logger logr.Logger,
	updateStrategy *sendconfig.UpdateStrategyDBMode,
	goldenTestOutput []byte,
	deadline time.Time,
) error {
	attemptDeadline := time.Now().Add(konnectAttemptTimeout)
	if deadline.Before(attemptDeadline) {
		attemptDeadline = deadline
	}
	attemptCtx, cancel := context.WithDeadline(ctx, attemptDeadline)
	defer cancel()
	// The Konnect Admin API client logs every response (and Konnect trace IDs, when returned) with the context's logger.
	attemptCtx = ctrllog.IntoContext(attemptCtx, logger)

	// NOTE: Content must be re-parsed on each attempt because file.Get()
	// in go-database-reconciler mutates it (sets Service references on
	// service-scoped plugins). Reusing a mutated Content causes retries
	// to fail with "nesting service under service-scoped plugin".
	content := &file.Content{}
	if err := yaml.Unmarshal(goldenTestOutput, content); err != nil {
		return err
	}
	configSize, err := updateStrategy.Update(attemptCtx, sendconfig.ContentWithHash{Content: content})
	if err != nil {
		if sendconfigErr, ok := errors.AsType[sendconfig.UpdateError](err); ok {
			return fmt.Errorf("%w (resource failures: %v)", err, sendconfigErr.ResourceFailures())
		}
		return err
	}
	if configSize.IsPresent() {
		return fmt.Errorf("unexpected config size %d returned by DB-mode update", configSize.MustGet())
	}
	return nil
}

// newKonnectGoldenTestLogger returns a logger that writes at trace level, which includes every Konnect
// Admin API response and every entity change go-database-reconciler makes.
func newKonnectGoldenTestLogger(t *testing.T) logr.Logger {
	t.Helper()
	cfg := zap.NewDevelopmentConfig()
	// zapr maps logr V-levels to negative zap levels.
	cfg.Level = zap.NewAtomicLevelAt(zapcore.Level(-logging.TraceLevel))
	cfg.DisableStacktrace = true
	zapLogger, err := cfg.Build()
	require.NoError(t, err)
	t.Cleanup(func() { _ = zapLogger.Sync() })
	return zapr.NewLoggerWithOptions(zapLogger, zapr.LogInfoLevel("v"))
}

func ensureGoldenTestOutputIsAccepted(ctx context.Context, t *testing.T, goldenTestOutputPath string, kongClient *kong.Client) {
	goldenTestOutput, err := os.ReadFile(goldenTestOutputPath)
	require.NoError(t, err)

	cfg := map[string]any{}
	err = yaml.Unmarshal(goldenTestOutput, &cfg)
	require.NoError(t, err)

	cfgAsJSON, err := json.Marshal(cfg)
	require.NoError(t, err)

	require.EventuallyWithT(t, func(t *assert.CollectT) {
		reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()

		err := kongClient.ReloadDeclarativeRawConfig(reqCtx, bytes.NewReader(cfgAsJSON), true, true)
		if !assert.NoErrorf(t, err, "failed to reload declarative config") {
			if apiErr, ok := errors.AsType[*kong.APIError](err); ok {
				t.Errorf("Kong Admin API response: %s", apiErr.Raw())
			}
		}
	}, timeout, tick)
}

func allGoldenTestsOutputsPaths(t *testing.T) []string {
	const goldenTestsOutputsGlob = "../../internal/dataplane/testdata/golden/*/*_golden.yaml"
	goldenTestsOutputsPaths, err := filepath.Glob(goldenTestsOutputsGlob)
	require.NoError(t, err)
	require.NotEmpty(t, goldenTestsOutputsPaths, "no golden tests outputs found")
	return goldenTestsOutputsPaths
}
