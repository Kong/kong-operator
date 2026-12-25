package kongintegration

import (
	"testing"

	"github.com/kong/semver/v4"
	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/ingress-controller/test/testenv"
)

// kongVersionUnderTest returns the semver of the Kong Gateway under test.
// TEST_KONG_EFFECTIVE_VERSION takes precedence and should be set when TEST_KONG_TAG
// is not a semver (e.g. "latest" or "nightly"). Otherwise the version is parsed from
// TEST_KONG_TAG or, when no image override is set, from the default
// kongintegration.kong-ee dependency version (matching kongImageUnderTest in containers).
func kongVersionUnderTest(t *testing.T) semver.Version {
	t.Helper()

	source, raw := "TEST_KONG_EFFECTIVE_VERSION", testenv.KongEffectiveVersion()
	if raw == "" {
		if testenv.KongImage() != "" && testenv.KongTag() != "" {
			source, raw = "TEST_KONG_TAG", testenv.KongTag()
		} else {
			v, err := testenv.GetDependencyVersion("kongintegration.kong-ee")
			require.NoError(t, err)
			source, raw = "kongintegration.kong-ee dependency version", v
		}
	}

	v, err := semver.Parse(raw)
	require.NoErrorf(t, err,
		"failed to parse Kong version %q from %s as semver; set TEST_KONG_EFFECTIVE_VERSION to the image's semver when its tag is not one",
		raw, source,
	)
	return v
}
