package marketplace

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
	// detectRetryDelay is the pause between detection attempts.
	detectRetryDelay = 2 * time.Second
)

// DetectGCP detects whether the cluster the operator runs on is a GKE cluster
// using the same heuristics as the kubernetes-telemetry library (node
// providerID prefixes and the API server version string).
//
// Detection is retried a few times before giving up. When it ultimately fails
// it returns a Labeler in the unknown state, which preserves any label already
// set instead of removing it, and never blocks operator startup.
func DetectGCP(ctx context.Context, kc kubernetes.Interface, logger logr.Logger) Labeler {
	var lastErr error
	for attempt := 1; attempt <= detectAttempts; attempt++ {
		detectCtx, cancel := context.WithTimeout(ctx, detectTimeout)
		labeler, err := detectOnce(detectCtx, kc)
		cancel()
		if err == nil {
			return labeler
		}
		lastErr = err
		logger.Error(err, "failed to detect cluster provider, retrying GCP Marketplace detection", "attempt", attempt)
		select {
		case <-ctx.Done():
			logger.Error(lastErr, "context canceled during GCP Marketplace detection, labeling disabled")
			return Labeler{}
		case <-time.After(detectRetryDelay):
		}
	}
	logger.Error(lastErr, "giving up detecting cluster provider, GCP Marketplace labeling disabled until the operator restarts")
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
