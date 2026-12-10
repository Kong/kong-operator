package helpers

import (
	"context"
	"fmt"
	"strings"

	"github.com/kong/kubernetes-testing-framework/pkg/clusters/addons/kong"

	dpconf "github.com/kong/kong-operator/v2/ingress-controller/internal/dataplane/config"
	"github.com/kong/kong-operator/v2/ingress-controller/test/consts"
	"github.com/kong/kong-operator/v2/ingress-controller/test/testenv"
)

// GenerateKongBuilder returns a Kong KTF addon builder, a string slice
// of controller arguments needed to interact with the addon and an error.
func GenerateKongBuilder(_ context.Context) (*kong.Builder, []string, error) {
	kongbuilder := kong.NewBuilder().WithNamespace(consts.ControllerNamespace)
	extraControllerArgs := []string{}
	if testenv.KongEnterpriseEnabled() {
		licenseJSON, err := kong.GetLicenseJSONFromEnv()
		if err != nil {
			return nil, nil, err
		}
		kongbuilder = kongbuilder.WithProxyEnterpriseEnabled(licenseJSON)
		if testenv.DBMode() != testenv.DBModeOff {
			kongbuilder.WithProxyEnterpriseSuperAdminPassword(consts.KongTestPassword)
			extraControllerArgs = append(extraControllerArgs,
				fmt.Sprintf("--kong-admin-token=%s", consts.KongTestPassword),
				fmt.Sprintf("--kong-workspace=%s", consts.KongTestWorkspace),
			)
		}
	}

	if image, tag := testenv.KongImage(), testenv.KongTag(); image != "" && tag != "" {
		kongbuilder = kongbuilder.WithProxyImage(image, tag)
	} else if tag != "" || image != "" {
		return nil, nil, fmt.Errorf("when specifying TEST_KONG_IMAGE or TEST_KONG_TAG, both need to be provided")
	}

	if effectiveKongVersion := testenv.KongEffectiveVersion(); effectiveKongVersion != "" {
		kongbuilder = kongbuilder.WithAdditionalValue("image.effectiveSemver", effectiveKongVersion)
	}

	if user, pass := testenv.KongPullUsername(), testenv.KongPullPassword(); user != "" || pass != "" {
		if user == "" || pass == "" {
			return nil, nil, fmt.Errorf("TEST_KONG_PULL_USERNAME requires TEST_KONG_PULL_PASSWORD")
		}
		kongbuilder = kongbuilder.WithProxyImagePullSecret("", user, pass, "")
	}

	if testenv.DBMode() == testenv.DBModePostgres {
		kongbuilder = withPostgreSQL(kongbuilder)
	}

	flavor := testenv.KongRouterFlavor()
	if len(flavor) == 0 {
		flavor = dpconf.RouterFlavorTraditional
	}
	kongbuilder = kongbuilder.WithProxyEnvVar("router_flavor", string(flavor))

	kongbuilder.WithControllerDisabled()
	kongbuilder.WithProxyAdminServiceTypeLoadBalancer()

	return kongbuilder, extraControllerArgs, nil
}

// GenerateKongBuilderWithController generates a Kong builder that installs both KIC and Kong gateway.
func GenerateKongBuilderWithController() (*kong.Builder, error) {
	kongbuilder := kong.NewBuilder().WithNamespace(consts.ControllerNamespace)

	if testenv.KongEnterpriseEnabled() {
		licenseJSON, err := kong.GetLicenseJSONFromEnv()
		if err != nil {
			return nil, err
		}
		kongbuilder = kongbuilder.WithProxyEnterpriseEnabled(licenseJSON)
		if testenv.DBMode() != testenv.DBModeOff {
			kongbuilder.WithProxyEnterpriseSuperAdminPassword(consts.KongTestPassword)
		}
	}

	if image, tag := testenv.KongImage(), testenv.KongTag(); image != "" && tag != "" {
		kongbuilder = kongbuilder.WithProxyImage(image, tag)
	} else if tag != "" || image != "" {
		return nil, fmt.Errorf("when specifying TEST_KONG_IMAGE or TEST_KONG_TAG, both need to be provided")
	}

	if effectiveKongVersion := testenv.KongEffectiveVersion(); effectiveKongVersion != "" {
		kongbuilder = kongbuilder.WithAdditionalValue("image.effectiveSemver", effectiveKongVersion)
	}

	if user, pass := testenv.KongPullUsername(), testenv.KongPullPassword(); user != "" || pass != "" {
		if user == "" || pass == "" {
			return nil, fmt.Errorf("TEST_KONG_PULL_USERNAME requires TEST_KONG_PULL_PASSWORD")
		}
		kongbuilder = kongbuilder.WithProxyImagePullSecret("", user, pass, "")
	}

	if testenv.DBMode() == testenv.DBModePostgres {
		kongbuilder = withPostgreSQL(kongbuilder)
	}

	flavor := testenv.KongRouterFlavor()
	if len(flavor) == 0 {
		flavor = dpconf.RouterFlavorTraditional
	}
	kongbuilder = kongbuilder.WithProxyEnvVar("router_flavor", string(flavor))

	kongbuilder.WithProxyAdminServiceTypeLoadBalancer()

	return kongbuilder, nil
}

// postgresImage is the PostgreSQL image deployed by the Kong chart in DB-backed test runs.
// Keep it on a major version that every tested Kong Gateway release supports.
const postgresImage = "postgres:16.16" // renovate: datasource=docker versioning=docker

// withPostgreSQL enables PostgreSQL in the Kong chart and replaces its image with
// postgresImage, because the chart's default bitnami/postgresql repository is gone.
func withPostgreSQL(b *kong.Builder) *kong.Builder {
	repository, tag, _ := strings.Cut(postgresImage, ":")
	return b.WithPostgreSQL().
		WithAdditionalValue("postgresql.image.repository", repository).
		WithAdditionalValue("postgresql.image.tag", tag)
}
