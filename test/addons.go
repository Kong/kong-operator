package test

import (
	"github.com/blang/semver/v4"
	"github.com/kong/kubernetes-testing-framework/pkg/clusters/addons/certmanager"
)

// CertManagerVersion is the cert-manager version installed in test clusters.
// cert-manager 1.21 makes cainjector use server-side apply unconditionally, which breaks
// Helm 4 upgrades of the validating webhook configuration from charts older than 1.3.0.
const CertManagerVersion = "1.20.5"

// CertManagerAddon returns the cert-manager addon used by test environments.
func CertManagerAddon() *certmanager.Addon {
	return certmanager.NewBuilder().WithVersion(semver.MustParse(CertManagerVersion)).Build()
}
