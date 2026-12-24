#!/usr/bin/env bash
set -euo pipefail

# Verify the config version before sending traffic, not solely the CR state.
version="$(API_PATH="$GATEWAY_PATH/expected-config-version" \
  EXPECTED_JQ='(.expected_config_version | strings | length) > 0 and .expected_config_version != $ENV.PREVIOUS_VERSION' \
  bash ../../common/scripts/konnect_api_request.sh | jq -er '.body.expected_config_version')"
API_PATH="$GATEWAY_PATH/nodes" WANT_VERSION="$version" \
  EXPECTED_JQ='any(.data[]; (.version | capture("^(?<major>[0-9]+)\\.(?<minor>[0-9]+)") | [(.major | tonumber), (.minor | tonumber)] >= [2, 4]) and .config_version == $ENV.WANT_VERSION)' \
  bash ../../common/scripts/konnect_api_request.sh >/dev/null

collector() {
  kubectl -n "$NAMESPACE" "$@" deployment/settings-telemetry
}

request_id="$(kubectl -n "$NAMESPACE" exec deployment/settings-telemetry -- \
  python3 /app/telemetry.py "$ADDRESS" "$REQUEST_CASE")"
[[ -n "$request_id" ]]
echo "$REQUEST_CASE: request $request_id, config version $version"

# The healthy collector is checked by positive cases before and after the
# disabled phase. Wait longer than the export queue's coalescing interval.
deadline=$((SECONDS + 12))
if [[ "$ACCESS_LOGS" == "Enabled" ]]; then
  deadline=$((SECONDS + 45))
fi
while true; do
  records="$(collector logs | jq -sc --arg id "$request_id" 'map(select(.id == $id))')"
  if [[ "$records" != '[]' ]]; then
    if [[ "$ACCESS_LOGS" != "Enabled" ]]; then
      echo "unexpected access log for request $request_id" >&2
      exit 1
    fi
    jq -e --argjson enabled "$([[ "$PAYLOAD_CAPTURE" == "Enabled" ]] && echo true || echo false)" \
      'all(.[]; .payload_present == $enabled and .request_marker_present == $enabled)' <<<"$records"
    exit
  fi
  if (( SECONDS >= deadline )); then
    if [[ "$ACCESS_LOGS" == "Enabled" ]]; then
      echo "no access log received for request $request_id" >&2
      exit 1
    fi
    exit 0
  fi
  sleep 2
done
