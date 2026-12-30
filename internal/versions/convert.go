package versions

import (
	blangsemver "github.com/blang/semver/v4"
	"github.com/kong/go-kong/kong"
	"github.com/kong/semver/v4"
)

// FromKongVersion converts a Kong Gateway version to its semver representation.
// Parsing the canonical string preserves the Enterprise revision, which is lost
// when constructing a version from only its major, minor, and patch components.
func FromKongVersion(version kong.Version) (semver.Version, error) {
	return semver.Parse(version.String())
}

// MustFromKongVersion converts a valid Kong Gateway version to its semver representation.
func MustFromKongVersion(version kong.Version) semver.Version {
	semverVersion, err := FromKongVersion(version)
	if err != nil {
		panic(err)
	}
	return semverVersion
}

// ToBlangSemver converts a semver version to the three-component representation
// required by APIs that still use github.com/blang/semver/v4. An Enterprise
// revision cannot be represented by that package and is not included.
func ToBlangSemver(version semver.Version) blangsemver.Version {
	pre := make([]blangsemver.PRVersion, len(version.Pre))
	for i, preVersion := range version.Pre {
		pre[i] = blangsemver.PRVersion(preVersion)
	}
	return blangsemver.Version{
		Major: version.Major,
		Minor: version.Minor,
		Patch: version.Patch,
		Pre:   pre,
		Build: version.Build,
	}
}
