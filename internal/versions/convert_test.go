package versions_test

import (
	"testing"

	"github.com/kong/go-kong/kong"
	"github.com/kong/semver/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kong/kong-operator/v2/internal/versions"
)

func TestFromKongVersion(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		version string
	}{
		{
			name:    "open source",
			version: "3.13.0",
		},
		{
			name:    "enterprise revision",
			version: "3.13.0.1",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			kongVersion, err := kong.NewVersion(testCase.version)
			require.NoError(t, err)

			semverVersion, err := versions.FromKongVersion(kongVersion)
			require.NoError(t, err)
			assert.Equal(t, testCase.version, semverVersion.String())
		})
	}
}

func TestToBlangSemver(t *testing.T) {
	version := semver.MustParse("3.13.0-rc.1+build.2")

	converted := versions.ToBlangSemver(version)

	assert.Equal(t, version.String(), converted.String())
}
