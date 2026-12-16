#!/usr/bin/env bash
# Decide whether a PR needs a changelog fragment. The fragment is written by
# the PR author; it is never generated from the Conventional Commit title.
#
# Changelog notes are required by default: a PR needs a fragment unless it
# carries the `changelog/not-require` label. Pure function: no git, no `gh`,
# no filesystem access beyond an optional PR_JSON_FILE. Always exits 0 --
# policy (failing a check, etc.) belongs to callers.
#
# Inputs (env only):
#   PR_JSON_FILE   Path to a GitHub PR JSON object (.labels[].name, .number).
#                  Used by CI, since it avoids passing PR data through shell
#                  variables. If set, PR_LABELS/PR_NUMBER are ignored. An
#                  unreadable file or invalid JSON is reported as
#                  status=error (see below), not a non-zero exit -- a
#                  transient `gh api` hiccup must not abort the caller.
#   PR_LABELS      Newline-separated label names (default "").
#   PR_NUMBER      PR number (default "").
#   FRAGMENT_DIR   Fragment directory (default changelog/unreleased/kong-operator).
#
# Outputs: `key=value` lines on stdout, and appended to $GITHUB_OUTPUT when
# that env var is set.
#   status         required | exempt | error
#   reason         human string, safe to reuse verbatim in logs/errors
#   fragment_path  <FRAGMENT_DIR>/<PR_NUMBER>.yml (empty if PR_NUMBER is
#                  unset, including for status=error, which never resolves a
#                  PR number)
set -euo pipefail

fragment_dir="${FRAGMENT_DIR:-changelog/unreleased/kong-operator}"

emit() { # key value
  local key="$1" value="$2"
  printf '%s=%s\n' "$key" "$value"
  if [ -n "${GITHUB_OUTPUT:-}" ]; then
    printf '%s=%s\n' "$key" "$value" >> "$GITHUB_OUTPUT"
  fi
}

if [ -n "${PR_JSON_FILE:-}" ]; then
  if [ ! -r "${PR_JSON_FILE}" ]; then
    emit status error
    emit reason "PR_JSON_FILE '${PR_JSON_FILE}' does not exist or is not readable"
    emit fragment_path ""
    exit 0
  fi
  # Validate + parse in one step so a malformed PR_JSON_FILE degrades to
  # status=error instead of aborting the script under `set -e` (jq's
  # non-zero exit on a parse error would otherwise kill the whole process
  # mid-run, e.g. because of a transient/malformed `gh api` response).
  if ! pr_json="$(jq -e -c '.' "${PR_JSON_FILE}" 2>/dev/null)"; then
    emit status error
    emit reason "PR_JSON_FILE '${PR_JSON_FILE}' is not valid JSON"
    emit fragment_path ""
    exit 0
  fi
  labels="$(jq -r '.labels[]?.name // empty' <<< "$pr_json")"
  number="$(jq -r '.number // "" | tostring' <<< "$pr_json")"
else
  labels="${PR_LABELS:-}"
  number="${PR_NUMBER:-}"
fi

fragment_path=""
if [ -n "$number" ]; then
  fragment_path="${fragment_dir}/${number}.yml"
fi

while IFS= read -r label; do
  if [ "$label" = "changelog/not-require" ]; then
    emit status exempt
    emit reason "changelog/not-require label present"
    emit fragment_path "$fragment_path"
    exit 0
  fi
done <<< "$labels"

emit status required
emit reason "changelog/not-require label absent: changelog fragment is required"
emit fragment_path "$fragment_path"
