/*
Copyright 2026 Kong, Inc.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package consts

// -----------------------------------------------------------------------------
// Consts - AIGateway DataPlane Labels
// -----------------------------------------------------------------------------

const (
	// AIGatewayDataPlaneManagedByLabelValue is the managed-by label value for AI Gateway DataPlane owned resources.
	// Distinct from the gateway-operator DataPlaneManagedLabelValue ("dataplane") to avoid cross-query
	// collisions when listing Secrets by label selector.
	AIGatewayDataPlaneManagedByLabelValue = "aigateway-dataplane"

	// AIGatewayDataPlanePrefix is the GenerateName prefix used when creating mTLS certificate Secrets
	// for AI Gateway DataPlane instances.
	AIGatewayDataPlanePrefix = "aigw-dp"

	// SecretAIGatewayDataPlaneCertificateLabel marks a Secret as the mTLS certificate for an AI Gateway DataPlane.
	SecretAIGatewayDataPlaneCertificateLabel = "konghq.com/aigw-dp-cert" //nolint:gosec

	// SecretAIGatewayDataPlaneAdminCertificateLabel marks a Secret as the Admin API
	// TLS server certificate for an AI Gateway DataPlane. Distinct from
	// SecretAIGatewayDataPlaneCertificateLabel so the two Secrets never collide in
	// the owner-scoped Secret listings performed during provisioning.
	SecretAIGatewayDataPlaneAdminCertificateLabel = "konghq.com/aigw-dp-admin-cert" //nolint:gosec

	// AIGatewayDataPlaneCertificateChecksumAnnotation records a checksum of the mTLS
	// certificate Secret's tls.crt/tls.key content on the Pod template, so that an
	// in-place edit to a manually-referenced Secret (whose name does not change)
	// still triggers a Deployment rollout.
	AIGatewayDataPlaneCertificateChecksumAnnotation = "konghq.com/aigw-dp-cert-checksum" //nolint:gosec
)

// -----------------------------------------------------------------------------
// Consts - AIGateway DataPlane Container Parameters
// -----------------------------------------------------------------------------

const (
	// AIGatewayDataPlaneContainerName is the name of the AI Gateway container in the DataPlane Deployment.
	AIGatewayDataPlaneContainerName = "aigw"

	// RelatedImageAIGatewayDataPlaneEnvVar is the environment variable name for the AI Gateway container image,
	// following the operator-framework convention for related images.
	RelatedImageAIGatewayDataPlaneEnvVar = "RELATED_IMAGE_AIGW"

	// DefaultAIGatewayDataPlaneBaseImage is the base image name for the AI Gateway container.
	DefaultAIGatewayDataPlaneBaseImage = "kong/kong-ai-gateway-dev"
	// DefaultAIGatewayDataPlaneTag is the default image tag for the AI Gateway container.
	DefaultAIGatewayDataPlaneTag = "2.100.0-rc.1" // renovate: datasource=docker depName=kong/kong-ai-gateway-dev
	// DefaultAIGatewayDataPlaneImage is the full default image reference for the AI Gateway container.
	DefaultAIGatewayDataPlaneImage = DefaultAIGatewayDataPlaneBaseImage + ":" + DefaultAIGatewayDataPlaneTag
)

// -----------------------------------------------------------------------------
// Consts - OnPremAIGateway Labels
// -----------------------------------------------------------------------------

const (
	// OnPremAIGatewayManagedByLabelValue is the managed-by label value for OnPremAIGateway owned resources.
	OnPremAIGatewayManagedByLabelValue = "onprem-aigateway"

	// OnPremAIGatewayPrefix is the GenerateName prefix used when creating mTLS certificate Secrets
	// for OnPremAIGateway control plane instances.
	OnPremAIGatewayPrefix = "onprem-aigw"

	// SecretOnPremAIGatewayAdminClientCertificateLabel marks a Secret as the mTLS client
	// certificate the control plane instance uses when pushing configuration to the Admin
	// API of the AIGatewayDataPlanes referencing the gateway.
	SecretOnPremAIGatewayAdminClientCertificateLabel = "konghq.com/onprem-aigw-admin-client-cert" //nolint:gosec
)
