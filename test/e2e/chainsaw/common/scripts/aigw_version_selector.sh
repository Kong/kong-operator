#!/usr/bin/env bash
# Print a chainsaw label selector that excludes the tests requiring a newer
# AIGatewayDataPlane image than the one under test.
#
# Chainsaw's spec.skip is a static boolean, so a test cannot compare versions
# itself. Instead, a test declares the minimum version of the AI Gateway data
# plane it needs with a label on the Test:
#
#   metadata:
#     labels:
#       e2e.konghq.com/min-aigw-dp-version: "2.4.0"
#
# This script compares every declared minimum version under TEST_DIR with the
# effective version of the image under test, and prints a selector like
#
#   e2e.konghq.com/min-aigw-dp-version notin (2.4.0)
#
# that the caller ANDs with its own selector. Tests without the label always
# match "notin". The output is empty when no test needs to be skipped.
#
# The effective version is AIGW_DP_EFFECTIVE_VERSION when set, otherwise it is
# parsed from the tag of AIGW_DP_IMAGE. Only MAJOR.MINOR.PATCH is compared, so
# a pre-release such as 2.4.0-rc.1 counts as 2.4.0. When no version can be
# parsed (e.g. tag "latest"), no test is skipped.
#
# Usage: aigw_version_selector.sh TEST_DIR
#
# Optional env:
#   AIGW_DP_EFFECTIVE_VERSION  Semver of the image under test. Overrides the
#                              version parsed from AIGW_DP_IMAGE.
#   AIGW_DP_IMAGE              AIGatewayDataPlane image (repository:tag).
#   YQ                         yq binary. Default: yq.
#   GITHUB_STEP_SUMMARY        When set, skipped tests are listed in it.

set -euo pipefail

LABEL="e2e.konghq.com/min-aigw-dp-version"
TEST_DIR="${1:?usage: $0 TEST_DIR}"
YQ="${YQ:-yq}"

log() {
  echo "aigw_version_selector: $*" >&2
}

# Print the MAJOR.MINOR.PATCH prefix of $1, or nothing.
semver_core() {
  grep -oE '^[0-9]+\.[0-9]+\.[0-9]+' <<< "$1" || true
}

# Succeed when MAJOR.MINOR.PATCH $1 is lower than $2.
version_lt() {
  local a1 a2 a3 b1 b2 b3
  IFS=. read -r a1 a2 a3 <<< "$1"
  IFS=. read -r b1 b2 b3 <<< "$2"
  # Force base 10: a leading zero would otherwise be read as octal.
  (( 10#$a1 != 10#$b1 )) && { (( 10#$a1 < 10#$b1 )); return; }
  (( 10#$a2 != 10#$b2 )) && { (( 10#$a2 < 10#$b2 )); return; }
  (( 10#$a3 < 10#$b3 ))
}

source_name="AIGW_DP_EFFECTIVE_VERSION"
raw="${AIGW_DP_EFFECTIVE_VERSION:-}"
if [[ -z "$raw" ]]; then
  source_name="the tag of AIGW_DP_IMAGE"
  image="${AIGW_DP_IMAGE:-}"
  image="${image%%@*}"
  # A ':' after the last '/' separates the tag; one before it is a registry port.
  if [[ "${image##*/}" == *:* ]]; then
    raw="${image##*:}"
  fi
fi

effective="$(semver_core "$raw")"
if [[ -z "$effective" ]]; then
  log "WARNING: cannot parse a semver from ${source_name} (${raw:-<empty>}); running all tests." \
    "Set AIGW_DP_EFFECTIVE_VERSION to skip the tests that need a newer AI Gateway."
  exit 0
fi
log "effective AI Gateway data plane version: ${effective} (from ${source_name})"

skipped_versions=()
skipped_tests=()
while IFS= read -r file; do
  min="$("$YQ" -r ".metadata.labels[\"${LABEL}\"] // \"\"" "$file")"
  [[ -z "$min" ]] && continue
  min_core="$(semver_core "$min")"
  if [[ "$min_core" != "$min" ]]; then
    log "ERROR: ${file}: label ${LABEL} must be MAJOR.MINOR.PATCH, got ${min}"
    exit 1
  fi
  if version_lt "$effective" "$min"; then
    skipped_tests+=("$(dirname "$file") (requires ${min})")
    case " ${skipped_versions[*]-} " in
      *" ${min} "*) ;;
      *) skipped_versions+=("$min") ;;
    esac
  fi
done < <(find "$TEST_DIR" -name chainsaw-test.yaml | sort)

if (( ${#skipped_versions[@]} == 0 )); then
  exit 0
fi

for t in "${skipped_tests[@]}"; do
  log "skipping ${t}"
done
if [[ -n "${GITHUB_STEP_SUMMARY:-}" ]]; then
  {
    echo "### Chainsaw tests skipped for AI Gateway data plane ${effective}"
    echo
    for t in "${skipped_tests[@]}"; do
      echo "- ${t}"
    done
  } >> "$GITHUB_STEP_SUMMARY"
fi

versions="$(IFS=,; echo "${skipped_versions[*]}")"
echo "${LABEL} notin (${versions})"
