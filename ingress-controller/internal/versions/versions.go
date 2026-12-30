package versions

import (
	"github.com/kong/semver/v4"
)

// KongRedirectPluginCutoff is the lowest version of Kong Gateway that supports `redirect` plugin.
var KongRedirectPluginCutoff = semver.MustParse("3.9.0")

// KongStickySessionsCutoff is the lowest version of Kong Gateway that supports `sticky_sessions` loadbalancing algorithm.
var KongStickySessionsCutoff = semver.MustParse("3.11.0")

// KongWildcardSNICutoff is the lowest version of Kong Gateway that supports wildcard SNIs in routes for matching TLS requests.
var KongWildcardSNICutoff = semver.MustParse("3.7.0")

// KongPluginConditionCutoff is the lowest version of Kong Gateway that supports the `condition` field on plugins.
var KongPluginConditionCutoff = semver.MustParse("3.14.0")

// DeckFileFormatVersion is the version of the decK file format used by KIC everywhere.
const DeckFileFormatVersion = "3.0"
