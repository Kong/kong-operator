#!/usr/bin/env bash
# Schema-lint changelog fragments in a directory.
# Usage: verify.sh [dir]   (default: changelog/unreleased)
set -euo pipefail

dir="${1:-changelog/unreleased}"
allowed="feature bugfix dependency deprecation breaking_change performance"
allowed_scopes="dataplane controlplane gateway hybridgateway konnect aigateway eventgateway crd deps"
rc=0

shopt -s nullglob
for f in "$dir"/*.yaml; do
  case "$(basename "$f")" in CHANGELOG_TEMPLATE.yaml) continue ;; esac
  echo "ERROR: $f: use the .yml extension; the release generator skips .yaml files"; rc=1
done

for f in "$dir"/*.yml; do

  msg="$(yq -r '.message // ""' "$f")"
  if [ -z "$msg" ] || [ "$msg" = "null" ]; then
    echo "ERROR: $f: missing required 'message'"; rc=1
  fi

  typ="$(yq -r '.type // ""' "$f")"
  if [ -z "$typ" ] || [ "$typ" = "null" ]; then
    echo "ERROR: $f: missing required 'type'"; rc=1
  else
    # Intentional word-splitting: iterate the words to match exactly.
    type_ok=""
    for a in $allowed; do
      [ "$a" = "$typ" ] && type_ok=1
    done
    if [ -z "$type_ok" ]; then
      echo "ERROR: $f: invalid type '$typ' (allowed: $allowed)"; rc=1
    fi
  fi

  scope="$(yq -r '.scope // ""' "$f")"
  if [ -n "$scope" ] && [ "$scope" != "null" ]; then
    scope_ok=""
    for a in $allowed_scopes; do
      [ "$a" = "$scope" ] && scope_ok=1
    done
    if [ -z "$scope_ok" ]; then
      echo "ERROR: $f: invalid scope '$scope' (allowed: $allowed_scopes)"; rc=1
    fi
  fi
done

exit "$rc"
