// Package marketplace implements the Google Cloud Marketplace customer tenant
// consumption tracking for resources deployed by the operator.
//
// See the "Google Cloud Marketplace Customer Tenant Consumption Tracking Guide"
// for the requirement: every Pod deployed by Kong software in customer-owned
// Google Cloud projects must carry the goog-partner-solution label.
package marketplace

const (
	// LabelKey is the label key required by Google Cloud Marketplace for
	// consumption tracking.
	LabelKey = "goog-partner-solution"

	// ValueKonnectHybrid is the label value for the Kong Konnect hybrid
	// Marketplace listing.
	ValueKonnectHybrid = "isol_plb32_0014m00001h34iuqai_tcajja2vraz4lqxqfv2pzndzou5gmmd6"

	// ValueKongSoftware is the label value for the Kong Software Marketplace
	// listing.
	ValueKongSoftware = "isol_plb32_0014m00001h34iuqai_xonieanle4kl6tdkmrpgqfyoef5un3h3"
)
