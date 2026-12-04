#!/bin/bash
# Send a request to the Konnect API and, optionally, retry until the response
# matches the expected HTTP status(es) and a jq condition. Used both to verify
# what the operator did on the Konnect side and to set up (or clean up) state
# behind its back.
#
# A request that cannot have been applied (it never reached Konnect, or got a
# 429) is sent again whatever METHOD is, with backoff. A POST whose outcome is
# unknown (sent, but no response, a 408 or a 5xx) may have created its entity:
# the API_PATH collection is searched for it (see CREATED_JQ) and the POST is
# sent again only while it is not found.
#
# Prints {"status": <http status>, "body": <response JSON or null>,
# "retry_attempt": <n>} on success, so chainsaw outputs can read the response,
# e.g. (json_parse($stdout).body.id).
#
# Abort on nonzero exit status, unbound variable, and pipefail.
set -o errexit
set -o nounset
set -o pipefail

# Variables (from environment):
#   KONNECT_TOKEN: Bearer token for the Konnect API.
#   KONNECT_URL: Konnect server host, e.g. eu.api.konghq.tech.
#   API_PATH: Request path, e.g. '/v1/ai-gateways/<id>/custom-policies/<name>'.
#   METHOD: (optional) HTTP method. Default: GET.
#   BODY: (optional) Request body, as a jq program evaluated with 'jq -n', so
#     it can be a JSON literal or reference environment variables via $ENV,
#     e.g. '{name: $ENV.POLICY_NAME, type: "streaming"}'.
#   EXPECTED_STATUS: (optional) Comma-separated list of accepted HTTP statuses.
#     Default: any 2xx.
#   EXPECTED_JQ: (optional) jq condition the response body must satisfy. It can
#     reference environment variables via $ENV, e.g.
#     '.id == $ENV.WANT_ID and .labels["k8s-uid"] == $ENV.WANT_UID'.
#   RETRY_COUNT: (optional) Number of attempts. Default: 120 for GET, 1 for
#     other methods (a mutating request is not repeated by default).
#   RETRY_DELAY: (optional) Seconds between attempts, and the first backoff
#     delay. Default: 1.
#   CONNECT_TIMEOUT: (optional) curl connect timeout in seconds. Default: 3.
#   MAX_TIME: (optional) curl per-try timeout in seconds. Default: 5 for GET,
#     30 for other methods, so a slow write is not cut off (its outcome would
#     then be unknown).
#   CURL_RETRIES: (optional) Times curl resends a request within one attempt
#     on a transport error or a 408, 429, 500, 502, 503 or 504. Default: 3,
#     0 for POST, which may have been applied before the response was lost.
#   SAFE_RETRIES: (optional) Times, in all, a request that cannot have been
#     applied is sent again: it never reached the server (DNS, connection or
#     TLS setup failed) or it got a 429. The delay doubles from RETRY_DELAY up
#     to 8 seconds, or follows a longer Retry-After (up to 20). Default: 10.
#   CREATED_JQ: (optional, POST only) jq condition matching, among the items
#     of the API_PATH collection, the entity the POST creates. When the POST's
#     outcome is unknown, or after such a POST it is refused as already
#     existing (a 409, or a 400 saying a field must be unique), the collection is
#     listed: a single match is the result (with status 200), several fail,
#     and none sends the POST again. Default: derived from BODY, matching its
#     name (or, without one, its title) and its k8s-uid label (or its absence),
#     e.g. '.name == "x" and .labels["k8s-uid"] == null'. A POST whose BODY has
#     neither fails on an unknown outcome, as it cannot be found.
#   UNKNOWN_RETRIES: (optional) Times the POST is sent again after an unknown
#     outcome found nothing. Default: 3.

KONNECT_TOKEN="${KONNECT_TOKEN}"
KONNECT_URL="${KONNECT_URL}"
API_PATH="${API_PATH}"
METHOD="${METHOD:-GET}"
BODY="${BODY:-}"
EXPECTED_STATUS="${EXPECTED_STATUS:-}"
EXPECTED_JQ="${EXPECTED_JQ:-}"
if [[ "${METHOD}" == "GET" ]]; then
  RETRY_COUNT="${RETRY_COUNT:-120}"
  MAX_TIME="${MAX_TIME:-5}"
else
  RETRY_COUNT="${RETRY_COUNT:-1}"
  MAX_TIME="${MAX_TIME:-30}"
fi
RETRY_DELAY="${RETRY_DELAY:-1}"
CONNECT_TIMEOUT="${CONNECT_TIMEOUT:-3}"
if [[ "${METHOD}" == "POST" ]]; then
  CURL_RETRIES="${CURL_RETRIES:-0}"
else
  CURL_RETRIES="${CURL_RETRIES:-3}"
fi
SAFE_RETRIES="${SAFE_RETRIES:-10}"
CREATED_JQ="${CREATED_JQ:-}"
UNKNOWN_RETRIES="${UNKNOWN_RETRIES:-3}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

RESPONSE_FILE="$(mktemp)"
HEADER_FILE="$(mktemp)"
trap 'rm -f "${RESPONSE_FILE}" "${HEADER_FILE}"' EXIT

fail() {
  jq -n \
    --arg error "$1" \
    --arg method "${METHOD}" \
    --arg path "${API_PATH}" \
    --arg response "$(cat "${RESPONSE_FILE}" 2>/dev/null || true)" \
    '{error: $error, method: $method, path: $path, last_response: $response}'
  exit 1
}

for VAR in RETRY_COUNT RETRY_DELAY CURL_RETRIES SAFE_RETRIES UNKNOWN_RETRIES; do
  if [[ ! "${!VAR}" =~ ^[0-9]+$ ]]; then
    fail "${VAR} must be a non-negative integer, got '${!VAR}'"
  fi
done
if [[ "${RETRY_COUNT}" -lt 1 ]]; then
  fail "RETRY_COUNT must be at least 1"
fi
for VAR in CONNECT_TIMEOUT MAX_TIME; do
  if [[ ! "${!VAR}" =~ ^[0-9]+(\.[0-9]+)?$ ]]; then
    fail "${VAR} must be a number of seconds, got '${!VAR}'"
  fi
done

# Without --fail, --retry-all-errors resends on transport errors and on 408,
# 429, 500, 502, 503 and 504 only, whatever EXPECTED_STATUS accepts.
# EXPECTED_STATUS and EXPECTED_JQ only judge the final response.
CURL_ARGS=(-s -o "${RESPONSE_FILE}" -D "${HEADER_FILE}"
  -w '%{http_code} %{time_pretransfer}' -X "${METHOD}"
  --connect-timeout "${CONNECT_TIMEOUT}" --max-time "${MAX_TIME}"
  --retry "${CURL_RETRIES}" --retry-all-errors --retry-delay 1
  -H @-)
if [[ -n "${BODY}" ]]; then
  REQUEST_BODY="$(jq -cn "${BODY}")" || fail "BODY is not a valid jq program"
  CURL_ARGS+=(-H "Content-Type: application/json" -d "${REQUEST_BODY}")
fi

# By default, a POST's entity is identified by its name (or title) and k8s-uid
# label, the fields a Konnect collection is searched by.
if [[ "${METHOD}" == "POST" && -z "${CREATED_JQ}" && -n "${BODY}" ]]; then
  CREATED_JQ="$(jq -r '
    select(type == "object")
    | (if (.name | type) == "string" then "name"
       elif (.title | type) == "string" then "title"
       else empty end) as $field
    | ".\($field) == \(.[$field] | tojson)"
      + " and (.labels[\"k8s-uid\"]? // null) == \(.labels["k8s-uid"]? // null | tojson)"' \
    <<<"${REQUEST_BODY}")"
fi

status_accepted() {
  local status="$1"
  if [[ -z "${EXPECTED_STATUS}" ]]; then
    [[ "${status}" == 2?? ]]
    return
  fi
  [[ ",${EXPECTED_STATUS}," == *",${status},"* ]]
}

# send_once: sends the request once (curl may resend it, see CURL_RETRIES)
# and sets STATUS, PRETRANSFER (seconds until the transfer began, 0 when it
# never did) and CURL_EXIT.
send_once() {
  local result
  : >"${RESPONSE_FILE}"
  : >"${HEADER_FILE}"
  # Keep the credential in a pipe, not curl's argv or a temporary header file.
  result="$(printf 'Authorization: Bearer %s\n' "${KONNECT_TOKEN}" |
    curl "${CURL_ARGS[@]}" "https://${KONNECT_URL}${API_PATH}")" && CURL_EXIT=0 || CURL_EXIT=$?
  STATUS="${result%% *}"
  PRETRANSFER="${result#* }"
}

# not_applied: whether the last send cannot have been applied: it never began
# the transfer (DNS, connection or TLS setup failed) or it was rate limited.
not_applied() {
  [[ "${STATUS}" == "429" ]] ||
    [[ "${STATUS}" == "000" && "${PRETRANSFER}" =~ ^0(\.0*)?$ ]]
}

# outcome_unknown: whether the last send may or may not have been applied.
outcome_unknown() {
  case "${STATUS}" in
    000 | 408 | 500 | 502 | 503 | 504) return 0 ;;
  esac
  return 1
}

# already_exists: whether the last send was refused because the entity exists:
# a 409, or the 400 Konnect answers when a unique field (e.g. name) is taken.
already_exists() {
  [[ "${STATUS}" == "409" ]] ||
    { [[ "${STATUS}" == "400" ]] &&
      jq -e 'tostring | test("must be unique|already exists"; "i")' "${RESPONSE_FILE}" >/dev/null 2>&1; }
}

# backoff N: seconds to wait before the Nth safe resend: RETRY_DELAY doubled
# N-1 times, at most 8, or the last response's Retry-After (in seconds, at
# most 20) when longer.
backoff() {
  local delay="${RETRY_DELAY}" retry_after i
  for ((i = 1; i < $1 && delay < 8; i++)); do
    delay=$((delay * 2))
  done
  if [[ "${delay}" -gt 8 ]]; then
    delay=8
  fi
  retry_after="$(grep -iE '^retry-after:[[:space:]]*[0-9]{1,4}[[:space:]]*$' "${HEADER_FILE}" |
    tail -n 1 | tr -dc '0-9' || true)"
  if [[ -n "${retry_after}" ]]; then
    retry_after=$((10#${retry_after}))
    if [[ "${retry_after}" -gt 20 ]]; then
      retry_after=20
    fi
    if [[ "${retry_after}" -gt "${delay}" ]]; then
      delay="${retry_after}"
    fi
  fi
  echo "${delay}"
}

# send_request: sends the request, again while it cannot have been applied,
# within the SAFE_RETRIES budget shared by all attempts.
SAFE_RETRIES_USED=0
send_request() {
  send_once
  while not_applied && [[ "${SAFE_RETRIES_USED}" -lt "${SAFE_RETRIES}" ]]; do
    SAFE_RETRIES_USED=$((SAFE_RETRIES_USED + 1))
    sleep "$(backoff "${SAFE_RETRIES_USED}")"
    send_once
  done
}

# describe_status: the last send's outcome, for errors.
describe_status() {
  if [[ "${STATUS}" == "000" ]]; then
    echo "no HTTP response (curl exit ${CURL_EXIT})"
  else
    echo "HTTP status ${STATUS}"
  fi
}

# find_created: looks in the API_PATH collection for the entity a POST with an
# unknown outcome may have created. When exactly one item matches CREATED_JQ,
# writes it to RESPONSE_FILE and succeeds. Looks a few times before failing
# when none matches, so a POST still in flight can land. Exits the script when
# several match or the collection cannot be listed.
find_created() {
  local list matches count lookup
  for lookup in 1 2 3; do
    if ! list="$(METHOD=GET BODY='' EXPECTED_STATUS='' EXPECTED_JQ='' RETRY_COUNT=10 \
      bash "${SCRIPT_DIR}/konnect_list_all_entities.sh")"; then
      fail "cannot list the collection to find what a POST with an unknown outcome created: $(jq -r '.error // empty' <<<"${list}" 2>/dev/null || echo "${list}")"
    fi
    if ! matches="$(jq -c "[(.body | if type == \"array\" then . else .data end)[] | select(${CREATED_JQ})]" \
      <<<"${list}" 2>&1)"; then
      fail "CREATED_JQ is not a valid jq condition: ${matches}"
    fi
    count="$(jq length <<<"${matches}")"
    if [[ "${count}" -eq 1 ]]; then
      jq -c '.[0]' <<<"${matches}" >"${RESPONSE_FILE}"
      return 0
    fi
    if [[ "${count}" -gt 1 ]]; then
      fail "${count} entities match CREATED_JQ: $(jq -c '[.[].id]' <<<"${matches}")"
    fi
    if [[ "${lookup}" -lt 3 ]]; then
      sleep $((RETRY_DELAY * lookup))
    fi
  done
  return 1
}

# send_create: sends the POST and, while its outcome is unknown (or, after
# such an outcome, it is refused as already existing), looks for what it
# created and sends it again only while nothing is found. Sets FOUND_CREATED
# when the result is the entity found.
UNKNOWN_SEEN=false
UNKNOWN_RETRIES_USED=0
send_create() {
  send_request
  while outcome_unknown || { [[ "${UNKNOWN_SEEN}" == true ]] && already_exists; }; do
    UNKNOWN_SEEN=true
    if find_created; then
      FOUND_CREATED=true
      STATUS=200
      return
    fi
    if [[ "${UNKNOWN_RETRIES_USED}" -ge "${UNKNOWN_RETRIES}" ]]; then
      return
    fi
    UNKNOWN_RETRIES_USED=$((UNKNOWN_RETRIES_USED + 1))
    send_request
  done
}

LAST_ERROR=""
for ATTEMPT in $(seq 1 "${RETRY_COUNT}"); do
  FOUND_CREATED=false
  if [[ "${METHOD}" == "POST" && -n "${CREATED_JQ}" ]]; then
    send_create
  else
    send_request
  fi
  # The entity found after an unknown outcome is the POST's result, whatever
  # EXPECTED_STATUS lists.
  if [[ "${FOUND_CREATED}" != true ]] && ! status_accepted "${STATUS}"; then
    LAST_ERROR="$(describe_status), expected ${EXPECTED_STATUS:-2xx}"
  elif [[ -n "${EXPECTED_JQ}" ]] && ! jq -e "${EXPECTED_JQ}" "${RESPONSE_FILE}" >/dev/null 2>&1; then
    LAST_ERROR="response does not satisfy: ${EXPECTED_JQ}"
  else
    RESPONSE_BODY="$(jq -c . "${RESPONSE_FILE}" 2>/dev/null || echo null)"
    jq -n \
      --argjson status "${STATUS}" \
      --argjson body "${RESPONSE_BODY:-null}" \
      --argjson attempt "${ATTEMPT}" \
      '{status: $status, body: $body, retry_attempt: $attempt}'
    exit 0
  fi
  if [[ "${ATTEMPT}" -lt "${RETRY_COUNT}" ]]; then
    sleep "${RETRY_DELAY}"
  fi
done
fail "${LAST_ERROR}"
