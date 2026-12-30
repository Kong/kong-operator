package platform

import (
	"context"
	"time"

	"github.com/go-logr/logr"
	"github.com/kong/kubernetes-telemetry/pkg/provider"
	"k8s.io/client-go/kubernetes"
)

var (
	// detectAttempts is how many times detection is retried before giving up:
	// a transient API server blip at operator startup must not permanently
	// disable the labeling.
	detectAttempts = 5
	// detectTimeout bounds each detection attempt, which performs synchronous
	// API server calls (version + node list).
	detectTimeout = 10 * time.Second
	// detectOverallTimeout bounds the whole detection, retries included, so
	// that its callers (which run it synchronously at startup) stay within
	// the liveness probe budget.
	detectOverallTimeout = 15 * time.Second
	// detectRetryDelay is the pause between detection attempts.
	detectRetryDelay = 2 * time.Second
)

// Detect returns a Labeler for the platform the operator runs on. It
// detects a GKE cluster using the heuristics of the kubernetes-telemetry
// library (node providerID prefixes and the API server version string).
//
// Detection is retried a few times before giving up. When it ultimately fails
// it returns a Labeler in the unknown state, which preserves any label already
// set instead of removing it, and never blocks operator startup.
func Detect(ctx context.Context, kc kubernetes.Interface, logger logr.Logger) Labeler {
	logger = logger.WithName("platform")
	ctx, cancel := context.WithTimeout(ctx, detectOverallTimeout)
	defer cancel()
	var lastErr error
	for attempt := 1; attempt <= detectAttempts; attempt++ {
		detectCtx, cancel := context.WithTimeout(ctx, detectTimeout)
		labeler, err := detectOnce(detectCtx, kc)
		cancel()
		if err == nil {
			return labeler
		}
		lastErr = err
		logger.Error(err, "failed to detect cluster provider, retrying platform detection", "attempt", attempt)
		select {
		case <-ctx.Done():
			logger.Error(lastErr, "context canceled during platform detection, labeling disabled")
			return Labeler{}
		case <-time.After(detectRetryDelay):
		}
	}
	logger.Error(lastErr, "giving up detecting cluster provider, platform labeling disabled until the operator restarts")
	return Labeler{}
}

func detectOnce(ctx context.Context, kc kubernetes.Interface) (Labeler, error) {
	p, err := provider.NewK8sClusterProviderProvider("kong-operator", kc)
	if err != nil {
		return Labeler{}, err
	}
	report, err := p.Provide(ctx)
	if err != nil {
		return Labeler{}, err
	}
	v, ok := report[provider.ClusterProviderKey].(provider.ClusterProvider)
	if !ok {
		return Labeler{}, nil
	}
	return NewLabeler(v == provider.ClusterProviderGKE), nil
}
