#!/usr/bin/env bash
# Generates the ClusterServiceVersion fragments that operator-sdk does not:
# the owned CRD list (spec.customresourcedefinitions.owned) and the
# alm-examples annotation. Both are written in place into the CSV base.
#
# operator-sdk generate bundle copies the base CSV as-is, so these must be
# present before bundle generation. Missing descriptions or examples trip
# Red Hat's good-practices checks.
#
# Usage: scripts/generate-csv-manifests.sh
set -euo pipefail

PROJECT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# The bundle carries only a subset of the CRDs. The CSV must own exactly that
# subset: OLM does not install a CSV that owns a CRD the bundle does not carry.
OLM_CRD_DIR="$PROJECT_DIR/config/olm/crd"
SAMPLES_DIR="$PROJECT_DIR/config/samples"
ALL_CRD_DIR="$PROJECT_DIR/config/crd/kong-operator"
VALIDATING_WEBHOOKS="$PROJECT_DIR/config/default/validating_webhook/manifests.yaml"
CONVERSION_PATCHES="$PROJECT_DIR/config/crd/patches/zz_generated_conversion_webhook.yaml"
CSV="$PROJECT_DIR/config/manifests/bases/kong-operator.clusterserviceversion.yaml"

YQ=${YQ:-yq}
KUSTOMIZE=${KUSTOMIZE:-kustomize}

for tool in "$YQ" "$KUSTOMIZE"; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "$tool is required. Install it or run 'make tools'." >&2
		exit 1
	fi
done

# One file per CRD, named <group>_<plural>.yaml like config/crd, so that the
# entry order stays the same as before the subset.
CRD_DIR="$(mktemp -d)"
trap 'rm -rf "$CRD_DIR"' EXIT
"$KUSTOMIZE" build "$OLM_CRD_DIR" |
	(cd "$CRD_DIR" && "$YQ" -s '.spec.group + "_" + .spec.names.plural' 'select(.kind == "CustomResourceDefinition")')

# Owned CRD entries: name, kind, storage version, kind as display name, and
# the first line of the root description of the storage version.
owned=""
empty_descriptions=0
# C collation: the entry order must not depend on the locale, or the committed
# CSV base differs between macOS and the Linux CI runners.
while IFS= read -r crd; do
	obj="$("$YQ" -o json -I=0 '
		{
			"kind": .spec.names.kind,
			"name": .metadata.name,
			"version": ([.spec.versions[] | select(.storage == true) | .name][0]),
			"displayName": .spec.names.kind,
			"description": (([.spec.versions[] | select(.storage == true)][0].schema.openAPIV3Schema.description // "") | split("\n\n")[0] | split("\n") | join(" "))
		}' "$crd")"
	owned="${owned:+$owned,}$obj"
	if [ "$("$YQ" -r '.description | length' <<< "$obj")" -eq 0 ]; then
		empty_descriptions=$((empty_descriptions + 1))
	fi
done < <(printf '%s\n' "$CRD_DIR"/*.yml | LC_ALL=C sort)
if [ "$empty_descriptions" -gt 0 ]; then
	echo "WARNING: $empty_descriptions owned CRDs have an empty description." >&2
fi
owned_json="[$owned]"

# One example per owned kind, taken from the first top-level sample that
# declares it. Feature-gated samples are excluded.
examples=""
missing_kinds=""
# A sample that also mentions a kind the bundle does not carry (for example
# OnPremAIGateway) does not work on an OLM install, so it is not an example.
not_carried="$(LC_ALL=C comm -23 \
	<("$YQ" -r '.spec.names.kind' "$ALL_CRD_DIR"/*_*.yaml | grep -vx -- --- | LC_ALL=C sort -u) \
	<("$YQ" -r '.[].kind' <<< "$owned_json" | LC_ALL=C sort -u) | paste -sd '|' -)"
while IFS= read -r kind; do
	export kind
	sample=""
	# Top-level samples only: subdirectories hold samples that need extra
	# setup and are skipped by make test.samples, so they must not become
	# alm-examples either.
	# Several kinds appear in more than one sample. Sort the candidates with C
	# collation so the chosen one does not depend on the locale or the
	# directory order: en_US and C order "-" and "_" differently.
	while IFS= read -r candidate; do
		if grep -q "^kind: $kind\$" "$candidate" 2>/dev/null &&
			{ [ -z "$not_carried" ] || ! grep -qwE -e "$not_carried" "$candidate"; }; then
			sample="$candidate"
			break
		fi
	done < <(printf '%s\n' "$SAMPLES_DIR"/*.yaml | LC_ALL=C sort)
	if [ -z "$sample" ]; then
		missing_kinds="${missing_kinds:+$missing_kinds, }$kind"
		continue
	fi
	# First match only: some sample files declare the same kind more than
	# once. yq ea has to emit the whole array before indexing it (indexing
	# inline makes yq evaluate per document).
	obj="$("$YQ" ea -o json -I=0 "[select(.kind == strenv(kind))]" "$sample" | "$YQ" -o json -I=0 '.[0]')"
	[ "$obj" = "null" ] && { echo "WARNING: sample for CRD kind $kind could not be extracted." >&2; continue; }
	examples="${examples:+$examples,}$obj"
done < <("$YQ" -r '.[].kind' <<< "$owned_json" | LC_ALL=C sort -u)
if [ -n "$missing_kinds" ]; then
	echo "WARNING: no sample found for CRD kinds: $missing_kinds" >&2
fi

# Two separate invocations: chaining two assignments with a pipe makes the
# first one drop in yq. The alm-examples annotation must stay a JSON-encoded
# string, not a YAML list, hence plain strenv.
EXAMPLES="[$examples]" "$YQ" -i '.metadata.annotations.alm-examples = strenv(EXAMPLES)' "$CSV"
OWNED="$owned_json" \
	"$YQ" -i '.spec.customresourcedefinitions.owned = (strenv(OWNED) | fromjson)' "$CSV"

# Webhook definitions, from the same sources as the kustomize and Helm
# installs, so that a new webhook rule or conversion CRD also gets to OLM. OLM
# creates the <deploymentName>-service Service and sends containerPort to
# targetPort on the pod: 9443 is the controller-runtime conversion webhook
# server, 5443 is the validating admission server.
conversion_crds="$("$YQ" ea -o json -I=0 \
	'[select(.kind == "CustomResourceDefinition" and .spec.conversion.strategy == "Webhook") | .metadata.name] | unique' \
	"$CONVERSION_PATCHES")"
# A merge, not assignments: an assignment on a .webhooks[] element returns the
# whole document in yq, not the element.
validating="$("$YQ" ea -o json -I=0 '[select(.kind == "ValidatingWebhookConfiguration") | .webhooks[] |
	{
		"generateName": .name,
		"type": "ValidatingAdmissionWebhook",
		"deploymentName": "controller-manager",
		"containerPort": 5443,
		"targetPort": 5443,
		"webhookPath": .clientConfig.service.path
	} * (del(.clientConfig) | del(.name))]' "$VALIDATING_WEBHOOKS")"
CONVERSION_CRDS="$conversion_crds" VALIDATING="$validating" "$YQ" -i '(.spec.webhookdefinitions = ([{
		"type": "ConversionWebhook",
		"generateName": "conversion.gateway-operator.konghq.com",
		"deploymentName": "controller-manager",
		"containerPort": 443,
		"targetPort": 9443,
		"webhookPath": "/convert",
		"admissionReviewVersions": ["v1"],
		"sideEffects": "None",
		"conversionCRDs": (strenv(CONVERSION_CRDS) | fromjson)
	}] + (strenv(VALIDATING) | fromjson))) | sort_keys(.spec.webhookdefinitions[])' "$CSV"

# Re-render once at the end: the assignment above writes the owned list in
# flow style (one huge line); a final pass normalizes it to block style so
# the CSV base stays reviewable.
"$YQ" -P '.' "$CSV" > "$CSV.tmp" && mv "$CSV.tmp" "$CSV"

echo "CSV base updated: $("$YQ" '.spec.customresourcedefinitions.owned | length' "$CSV") owned CRDs, $("$YQ" -r '.metadata.annotations.alm-examples | fromjson | length' "$CSV") examples."
