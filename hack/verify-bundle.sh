#!/usr/bin/env bash
# Verifies the generated OLM bundle against the mistakes observed during the
# certification prototyping: operator-sdk generate bundle silently replaced
# spec.relatedImages and dropped webhookdefinitions, and a bundle that carries
# resources OpenShift refuses (Gateway API CRDs, Secrets, NetworkPolicies) or
# CRDs with a conversion webhook section fails the certification.
#
# Usage: hack/verify-bundle.sh [bundle-dir]
set -euo pipefail

BUNDLE_DIR="${1:-bundle}"
CSV="$BUNDLE_DIR/manifests/kong-operator.clusterserviceversion.yaml"
YQ=${YQ:-yq}
REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

fail() {
	echo "verify-bundle: FAIL: $1" >&2
	exit 1
}

[ -f "$CSV" ] || fail "CSV not found at $CSV. Run 'make bundle' first."

# The operator image must be referenced identically everywhere in the CSV.
# make bundle appends the relatedImages operator entry from OPERATOR_IMAGE; a
# later write used to put the base placeholder back, which left two different
# operator images in one bundle.
operator_image="$("$YQ" -r '([.spec.relatedImages[] | select(.name == "operator")][0].image) // ""' "$CSV")"
[ -n "$operator_image" ] ||
	fail "spec.relatedImages has no operator entry; make bundle appends it from OPERATOR_IMAGE"
container_image="$("$YQ" -r '.metadata.annotations.containerImage' "$CSV")"
[ "$container_image" = "$operator_image" ] ||
	fail "annotations.containerImage ($container_image) does not match the relatedImages operator image ($operator_image)"
deploy_images="$("$YQ" -r '.spec.install.spec.deployments[].spec.template.spec.containers[].image' "$CSV" | sort -u)"
[ "$deploy_images" = "$operator_image" ] ||
	fail "install strategy container images ($(echo "$deploy_images" | tr '\n' ' ')) do not match the relatedImages operator image ($operator_image)"

# ALLOW_UNPINNED_IMAGES relaxes the operator image only: PR and local builds
# have no pushed operator image, so they reference it by tag. Every other
# image is in the committed inputs and must be pinned on every build, or the
# release job fails after it has pushed the images.
if [ "${ALLOW_UNPINNED_IMAGES:-false}" = "true" ]; then
	echo "verify-bundle: WARNING: the operator image is not pinned by digest: $operator_image" >&2
else
	echo "$operator_image" | grep -Eq '@sha256:[0-9a-f]{64}$' ||
		fail "the operator image must be pinned by digest: $operator_image (set ALLOW_UNPINNED_IMAGES=true for PR and local builds)"
fi

# The image fields, whatever the registry: a reference such as
# kong/kong-gateway:3.10 has no registry prefix. Any other string that starts
# with a registry name is also an image reference.
images="$("$YQ" -r '
	(.spec.relatedImages[].image),
	(.spec.install.spec.deployments[].spec.template.spec | ((.containers // []) + (.initContainers // []))[] |
		(.image, ((.env // [])[] | select(.name | test("^RELATED_IMAGE_")) | .value))),
	(.. | select(type == "!!str") | select(test("^(docker://|registry|quay\\.io/|ghcr\\.io/|docker\\.io/)")))
	' "$CSV" | sort -u)"
unpinned="$(echo "$images" | grep -vxF -e "$operator_image" | grep -Ev '@sha256:[0-9a-f]{64}$' || true)"
[ -z "$unpinned" ] ||
	fail "these image references are not pinned by digest: $(echo "$unpinned" | tr '\n' ' ')"

# The install strategy and spec.relatedImages hold separate copies of each
# RELATED_IMAGE_* image. make bundle takes spec.relatedImages from the CSV
# base, so a digest change in config/olm must also go there.
related="$("$YQ" -r '.spec.relatedImages[].image' "$CSV")"
for img in $("$YQ" -r '.spec.install.spec.deployments[].spec.template.spec.containers[] | (.env // [])[] | select(.name | test("^RELATED_IMAGE_")) | .value' "$CSV"); do
	echo "$related" | grep -qxF -e "$img" ||
		fail "$img is set in a RELATED_IMAGE_* variable but is not in spec.relatedImages; update the CSV base"
done

# operator-sdk drops webhookdefinitions silently, and make bundle restores
# them from the CSV base. scripts/generate-csv-manifests.sh generates the base
# entries from the validating webhook manifest and the conversion patches.
BASE_CSV="$REPO_DIR/config/manifests/bases/kong-operator.clusterserviceversion.yaml"
if [ -f "$BASE_CSV" ]; then
	[ "$("$YQ" -o json -I=0 '.spec.webhookdefinitions' "$CSV")" = "$("$YQ" -o json -I=0 '.spec.webhookdefinitions' "$BASE_CSV")" ] ||
		fail "the webhookdefinitions differ from the CSV base; operator-sdk drops them silently"
fi
[ "$("$YQ" '[.spec.webhookdefinitions[] | select(.type == "ConversionWebhook")] | length' "$CSV")" = "1" ] ||
	fail "expected 1 ConversionWebhook webhookdefinition"
[ "$("$YQ" '[.spec.webhookdefinitions[] | select(.type == "ValidatingAdmissionWebhook")] | length' "$CSV")" -gt 0 ] ||
	fail "expected ValidatingAdmissionWebhook webhookdefinitions"

# The API server rejects a CSV without the fields that the OLM schema
# requires. Without containerPort and targetPort, OLM sends the traffic to
# port 443 of the pod, where no webhook server listens.
missing="$("$YQ" -r '.spec.webhookdefinitions[] | select(
	(.generateName // "") == "" or (.sideEffects // "") == "" or
	(.admissionReviewVersions // [] | length) == 0 or
	(.containerPort // 0) == 0 or (.targetPort // 0) == 0
	) | (.generateName // .type)' "$CSV")"
[ -z "$missing" ] ||
	fail "webhookdefinitions without generateName, sideEffects, admissionReviewVersions, containerPort or targetPort: $(echo "$missing" | tr '\n' ' ')"
[ "$("$YQ" '[.spec.webhookdefinitions[] | select(has("webhookService"))] | length' "$CSV")" = "0" ] ||
	fail "webhookService is not an OLM field; use containerPort and targetPort"
[ "$("$YQ" '[.spec.webhookdefinitions[] | select(.type == "ConversionWebhook")][0].targetPort' "$CSV")" = "9443" ] ||
	fail "the conversion webhookdefinition must target port 9443"
[ "$("$YQ" '[.spec.webhookdefinitions[] | select(.type == "ValidatingAdmissionWebhook") | .targetPort] | unique | .[]' "$CSV")" = "5443" ] ||
	fail "the validating webhookdefinitions must target port 5443"

# The CSV must own exactly the CRDs that the bundle carries. OLM does not
# install a CSV that owns a CRD the bundle does not carry.
bundle_crds="$(for f in "$BUNDLE_DIR"/manifests/*.yaml; do
	"$YQ" 'select(.kind == "CustomResourceDefinition") | .metadata.name' "$f"
done | sort)"
owned_crds="$("$YQ" -r '.spec.customresourcedefinitions.owned[].name' "$CSV" | sort -u)"
[ "$bundle_crds" = "$owned_crds" ] ||
	fail "the CSV owned CRDs do not match the bundle CRDs: $(diff <(echo "$owned_crds") <(echo "$bundle_crds") | grep '^[<>]' | tr '\n' ' ')"

# OLM copies the olm.gvk properties of the bundle into each InstallPlan step,
# so the InstallPlan grows with steps x gvks. Above the etcd object limit of
# 1.5 MiB, OLM cannot write the InstallPlan and the install stops. The estimate
# uses the escaped size of each gvk property (117 bytes plus the names), about
# 500 bytes of other data per step, and 5 steps that OLM adds for the
# ServiceAccount and the RBAC. It was calibrated against a failed install with
# 90 CRDs. The 1 MiB limit leaves a margin for the estimate error.
steps=$(($(find "$BUNDLE_DIR/manifests" -name '*.yaml' | wc -l) + 5))
# shellcheck disable=SC2016 # $g and $k are yq variables.
gvk_bytes="$(for f in "$BUNDLE_DIR"/manifests/*.yaml; do
	"$YQ" 'select(.kind == "CustomResourceDefinition") | .spec.group as $g | .spec.names.kind as $k | .spec.versions[] | (117 + ($g | length) + ($k | length) + (.name | length))' "$f"
done | awk '{s += $1} END {print s + 0}')"
installplan_bytes=$((steps * (512 + gvk_bytes)))
[ "$installplan_bytes" -le 1048576 ] ||
	fail "the estimated InstallPlan size is $installplan_bytes bytes, more than 1 MiB; remove CRDs from the bundle in config/olm/crd"
echo "verify-bundle: estimated InstallPlan size: $installplan_bytes bytes"

# No CRD in the bundle may configure a conversion webhook: OLM adds it from
# the CSV webhookdefinitions. strategy None is the default and is allowed.
for f in "$BUNDLE_DIR"/manifests/*.yaml; do
	[ "$("$YQ" '.kind' "$f" 2>/dev/null || true)" = "CustomResourceDefinition" ] || continue
	[ "$("$YQ" '((.spec.conversion.strategy // "None") == "None") and (.spec.conversion.webhook == null)' "$f")" = "true" ] ||
		fail "$f configures a conversion webhook; OLM derives it from webhookdefinitions"
done

# OLM sets the conversion webhook only on CRDs that the bundle carries.
for crd in $("$YQ" -r '.spec.webhookdefinitions[] | select(.type == "ConversionWebhook") | .conversionCRDs[]' "$CSV"); do
	echo "$bundle_crds" | grep -qx "$crd" ||
		fail "the conversion CRD $crd is not in the bundle; keep it in config/olm/crd"
done

# The bundle strips schema descriptions to stay under the size limit. The
# stripper must not remove a schema property that is itself named description,
# which would drop a real field from the bundled CRD: compare with config/crd.
SRC_CRD_DIR="$REPO_DIR/config/crd/kong-operator"
properties_query='[.. | select(tag == "!!map") | select(has("properties")) | select(.properties | type == "!!map") | .properties | keys[]] | unique[]'
if [ -d "$SRC_CRD_DIR" ]; then
	for f in "$BUNDLE_DIR"/manifests/*.yaml; do
		[ "$("$YQ" '.kind' "$f" 2>/dev/null || true)" = "CustomResourceDefinition" ] || continue
		src="$SRC_CRD_DIR/$(basename "$f")"
		[ -f "$src" ] || continue
		lost="$(LC_ALL=C comm -23 \
			<(("$YQ" -r "$properties_query" "$src") | LC_ALL=C sort) \
			<(("$YQ" -r "$properties_query" "$f") | LC_ALL=C sort) | tr '\n' ' ')"
		[ -z "$lost" ] || fail "$(basename "$f") lost schema properties in the bundle: $lost"
	done
fi

# OpenShift ships its own Gateway API CRDs and refuses bundles that
# carry them; Secrets and NetworkPolicies also fail Red Hat's checks.
for f in "$BUNDLE_DIR"/manifests/*gateway.networking.k8s.io*.yaml; do
	[ -e "$f" ] && fail "the bundle carries Gateway API CRDs"
done
for f in "$BUNDLE_DIR"/manifests/*.yaml; do
	kind="$("$YQ" '.kind' "$f" 2>/dev/null || true)"
	case "$kind" in
	Secret | NetworkPolicy) fail "$f has kind $kind, which fails Red Hat's checks" ;;
	esac
done

# The OpenShift version range annotation must be present, with at least one
# supported version.
grep -q "com.redhat.openshift.versions" "$BUNDLE_DIR/metadata/annotations.yaml" ||
	fail "com.redhat.openshift.versions missing from bundle/metadata/annotations.yaml"

# All seven feature annotations must be present.
for f in disconnected fips-compliant ha iam-provider proxy-aware single-node tls-capable; do
	"$YQ" -e ".metadata.annotations[\"features.operators.openshift.io/$f\"]" "$CSV" >/dev/null ||
		fail "features.operators.openshift.io/$f annotation missing"
done

# The default channel must be one of the bundle channels, and only the
# channel names that Red Hat accepts are allowed.
ANNOTATIONS="$BUNDLE_DIR/metadata/annotations.yaml"
channels="$("$YQ" -r '.annotations["operators.operatorframework.io.bundle.channels.v1"] // ""' "$ANNOTATIONS")"
default_channel="$("$YQ" -r '.annotations["operators.operatorframework.io.bundle.channel.default.v1"] // ""' "$ANNOTATIONS")"
[ -n "$channels" ] || fail "operators.operatorframework.io.bundle.channels.v1 missing from $ANNOTATIONS"
for c in ${channels//,/ }; do
	case "$c" in
	stable | fast | candidate) ;;
	*) fail "channel $c is not one of stable, fast or candidate" ;;
	esac
done
case ",$channels," in
*",$default_channel,"*) ;;
*) fail "default channel '$default_channel' is not in the bundle channels ($channels)" ;;
esac

# The OpenShift console reads valid-subscription as a JSON array of strings.
"$YQ" -e '.metadata.annotations["operators.openshift.io/valid-subscription"] | fromjson | (type == "!!seq" and length > 0)' "$CSV" >/dev/null 2>&1 ||
	fail "operators.openshift.io/valid-subscription must be a JSON array string, for example '[\"Kong Enterprise\"]'"

echo "verify-bundle: OK"
