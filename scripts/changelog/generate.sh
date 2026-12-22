#!/usr/bin/env bash
# Assemble the changelog section for a release from unreleased fragments,
# prepend it into CHANGELOG.md, and archive consumed fragments.
# Usage: generate.sh <version>
# Env: CHANGELOG_BIN (path to gateway-changelog binary, default `changelog`),
#      REPO (default Kong/kong-operator), RELEASE_DATE (default today UTC).
set -euo pipefail

version="${1:?usage: generate.sh <version>}"
# Release workflow passes the version without a leading "v"; CHANGELOG.md
# headings and anchors always use "vX.Y.Z".
case "$version" in
  v*) ;;
  *) version="v${version}" ;;
esac
here="$(cd "$(dirname "$0")" && pwd)"
frag_dir="changelog/unreleased"
archive_dir="changelog/${version}"
changelog="CHANGELOG.md"
bin="${CHANGELOG_BIN:-changelog}"
repo="${REPO:-Kong/kong-operator}"
release_date="${RELEASE_DATE:-$(date -u +%Y-%m-%d)}"

shopt -s nullglob
# The generator reads only *.yml. Reject *.yaml fragments instead of archiving
# them without an entry in the release section.
for f in "$frag_dir"/*.yaml; do
  [ -e "$f" ] || continue
  case "$(basename "$f")" in CHANGELOG_TEMPLATE.yaml) continue ;; esac
  echo "ERROR: $f: use the .yml extension; the changelog generator skips .yaml files" >&2
  exit 1
done

frags=("$frag_dir"/*.yml)
if [ "${#frags[@]}" -eq 0 ]; then
  echo "No changelog fragments in ${frag_dir}; nothing to generate."
  exit 0
fi

raw="$(mktemp)"
log="$(mktemp)"
if "$bin" generate \
  --repo-path . \
  --changelog-paths "$frag_dir" \
  --title "$version" \
  --github-issue-repo "$repo" \
  --github-api-repo "$repo" \
  > "$raw" 2> "$log"; then
  :
else
  rc=$?
  cat "$log" >&2
  rm -f "$raw" "$log"
  exit "$rc"
fi
cat "$log" >&2

# The tool exits 0 when it skips only some fragments. A valid entry then
# hides the skipped ones, which would be archived without a release note.
if grep -q '^skipped [0-9][0-9]* changelog entr' "$log"; then
  echo "ERROR: generator skipped one or more fragments; refusing to archive fragments" >&2
  rm -f "$raw" "$log"
  exit 1
fi
rm -f "$log"

section="$(mktemp)"
"$here/normalize-section.sh" "$raw" "$version" "$release_date" > "$section"

# Guard against a tool run that silently produced no entries (e.g. all
# fragments were skipped because of an unrecognized file extension). Merging
# an empty section and then archiving the fragments anyway would look like a
# successful release but silently drop every change. Fail loudly instead.
if ! grep -qE '^- ' "$section"; then
  echo "ERROR: generated section for ${version} has no entries — refusing to archive fragments; check fragment file extensions and tool output" >&2
  rm -f "$raw" "$section"
  exit 1
fi

"$here/merge-changelog.sh" "$changelog" "$section" "$version" "$repo"
"$here/merge-old-changelog.sh" "$changelog" "CHANGELOG_old.md"
rm -f "$raw" "$section"

mkdir -p "$archive_dir"
for f in "${frags[@]}"; do
  git mv "$f" "$archive_dir/" 2>/dev/null || mv "$f" "$archive_dir/"
done

echo "Generated ${version} section from ${#frags[@]} fragment(s); archived to ${archive_dir}."
