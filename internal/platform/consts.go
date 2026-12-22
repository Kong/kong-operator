// Package platform detects the underlying platform the operator is running on
// and marks the workloads it manages so that they attribute towards Kong's
// platform market share.
//
// The label key and values below come from the Google Cloud Marketplace
// consumption tracking requirement; see the "Google Cloud Marketplace
// Customer Tenant Consumption Tracking Guide" for details.
package platform

const (
	// LabelKey is the label key used for platform attribution. Its name is
	// dictated by the Google Cloud Marketplace consumption tracking.
	LabelKey = "goog-partner-solution"

	// ValueKonnectHybrid is the label value for the Kong Konnect hybrid
	// Marketplace listing.
	ValueKonnectHybrid = "isol_plb32_0014m00001h34iuqai_tcajja2vraz4lqxqfv2pzndzou5gmmd6"

	// ValueKongSoftware is the label value for the Kong Software Marketplace
	// listing.
	ValueKongSoftware = "isol_plb32_0014m00001h34iuqai_xonieanle4kl6tdkmrpgqfyoef5un3h3"
)
