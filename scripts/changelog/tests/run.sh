#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.." # repo root
here="scripts/changelog/tests/testdata"
fail=0

check() { # name actual expected
  if diff -u "$3" "$2" >/dev/null; then
    echo "ok   - $1"
  else
    echo "FAIL - $1"; diff -u "$3" "$2" || true; fail=1
  fi
}

# --- merge test ---
tmp="$(mktemp)"
cp "$here/merge/input-changelog.md" "$tmp"
scripts/changelog/merge-changelog.sh "$tmp" "$here/merge/section.md" "v2.4.0"
check "merge-changelog" "$tmp" "$here/merge/expected-changelog.md"
rm -f "$tmp"

# The post-fragments template has no version section yet: the first release
# must still land under the Table of Contents.
tmp="$(mktemp)"
cp "$here/merge/input-empty-changelog.md" "$tmp"
scripts/changelog/merge-changelog.sh "$tmp" "$here/merge/section.md" "v2.4.0"
check "merge-changelog: empty template" "$tmp" "$here/merge/expected-empty-changelog.md"
rm -f "$tmp"

# --- normalize test ---
out="$(mktemp)"
scripts/changelog/normalize-section.sh "$here/normalize/raw.md" "v2.4.0" "2026-08-01" > "$out"
check "normalize-section" "$out" "$here/normalize/expected.md"
rm -f "$out"

# --- generate test (uses stub tool + isolated work dir) ---
work="$(mktemp -d)"
repo_root="$PWD"
mkdir -p "$work/changelog/unreleased"
cat > "$work/CHANGELOG.md" <<'EOF'
# Changelog

## Table of Contents

## Unreleased

### Fixes

- Old unreleased fix.
EOF
cat > "$work/CHANGELOG_old.md" <<'EOF'
# Changelog

## Table of Contents

<!-- BEGIN LEGACY TOC -->
- [v2.3.0](#v230)
<!-- END LEGACY TOC -->

<!-- BEGIN LEGACY CHANGELOG -->
## [v2.3.0]

> Release date: 2026-07-01

### Fixes

- Old fix.
  [#1](https://github.com/Kong/kong-operator/pull/1)

[v2.3.0]: https://github.com/Kong/kong-operator/compare/v2.2.0..v2.3.0
<!-- END LEGACY CHANGELOG -->
EOF
"$repo_root/scripts/changelog/merge-old-changelog.sh" "$work/CHANGELOG.md" "$work/CHANGELOG_old.md"
cat > "$work/changelog/unreleased/99.yml" <<'EOF'
message: Stub feature entry.
type: feature
EOF
(
  cd "$work"
  CHANGELOG_BIN="$repo_root/scripts/changelog/tests/stub-changelog" \
  RELEASE_DATE="2026-08-01" \
  "$repo_root/scripts/changelog/generate.sh" "2.4.0"
)
# fragment archived
[ -f "$work/changelog/v2.4.0/99.yml" ] && echo "ok   - generate: fragment archived" || { echo "FAIL - generate: fragment not archived"; fail=1; }
[ -z "$(ls -A "$work/changelog/unreleased" | grep -v '^\.gitkeep$' || true)" ] && echo "ok   - generate: unreleased drained" || { echo "FAIL - generate: unreleased not drained"; fail=1; }
# section + TOC present
grep -q '^- \[v2.4.0\](#v240)$' "$work/CHANGELOG.md" && echo "ok   - generate: toc entry" || { echo "FAIL - generate: no toc entry"; fail=1; }
grep -q '^## \[v2.4.0\]$' "$work/CHANGELOG.md" && echo "ok   - generate: section heading" || { echo "FAIL - generate: no section heading"; fail=1; }
grep -q '^> Release date: 2026-08-01$' "$work/CHANGELOG.md" && echo "ok   - generate: release date" || { echo "FAIL - generate: no release date"; fail=1; }
# legacy entries and anchors carried into the generated changelog
grep -q '^## \[v2.3.0\]$' "$work/CHANGELOG.md" && echo "ok   - generate: legacy section heading" || { echo "FAIL - generate: legacy heading missing"; fail=1; }
grep -q '^\[v2.3.0\]: ' "$work/CHANGELOG.md" && echo "ok   - generate: legacy link reference" || { echo "FAIL - generate: legacy link reference missing"; fail=1; }
awk '/^## \[v2\.4\.0\]$/{n=NR} /^<!-- BEGIN LEGACY CHANGELOG -->$/{l=NR} /^## \[v2\.3\.0\]$/{o=NR} END{exit !(n && l && o && n < l && l < o)}' "$work/CHANGELOG.md" && echo "ok   - generate: new section above legacy block" || { echo "FAIL - generate: section order wrong"; fail=1; }
grep -q '^\[v2\.4\.0\]: https://github.com/Kong/kong-operator/compare/.*\.\.v2\.4\.0$' "$work/CHANGELOG.md" && echo "ok   - generate: new link reference" || { echo "FAIL - generate: new link reference missing"; fail=1; }
awk '/^<!-- END LEGACY CHANGELOG -->$/{e=NR} /^\[v2\.4\.0\]: /{d=NR} END{exit !(e && d && e < d)}' "$work/CHANGELOG.md" && echo "ok   - generate: new link reference below legacy block" || { echo "FAIL - generate: new link reference not at bottom"; fail=1; }
awk '/^## Unreleased$/{u=NR} /^## \[v2\.4\.0\]$/{n=NR} END{exit !(u && n && u < n)}' "$work/CHANGELOG.md" && echo "ok   - generate: unreleased section above new release" || { echo "FAIL - generate: unreleased section order wrong"; fail=1; }
[ "$(grep -c '^## Unreleased$' "$work/CHANGELOG.md")" -eq 1 ] && echo "ok   - generate: unreleased section not duplicated" || { echo "FAIL - generate: unreleased section duplicated"; fail=1; }
awk '/^- \[v2\.4\.0\]\(#v240\)$/{n=NR} /^- \[v2\.3\.0\]\(#v230\)$/{o=NR} END{exit !(n && o && n < o)}' "$work/CHANGELOG.md" && echo "ok   - generate: new toc above legacy toc" || { echo "FAIL - generate: toc order wrong"; fail=1; }
# a later release stays above earlier releases and legacy entries
cat > "$work/changelog/unreleased/100.yml" <<'EOF'
message: Stub fix entry.
type: fix
EOF
(
  cd "$work"
  CHANGELOG_BIN="$repo_root/scripts/changelog/tests/stub-changelog" \
  RELEASE_DATE="2026-09-01" \
  "$repo_root/scripts/changelog/generate.sh" "v2.5.0"
)
[ "$(grep -c '^<!-- BEGIN LEGACY CHANGELOG -->$' "$work/CHANGELOG.md")" -eq 1 ] && echo "ok   - generate: legacy block not duplicated" || { echo "FAIL - generate: legacy block duplicated"; fail=1; }
[ "$(grep -c '^- \[v2\.3\.0\](#v230)$' "$work/CHANGELOG.md")" -eq 1 ] && echo "ok   - generate: legacy toc entry not duplicated" || { echo "FAIL - generate: legacy toc entry duplicated"; fail=1; }
[ "$(grep -c '^## \[v2\.3\.0\]$' "$work/CHANGELOG.md")" -eq 1 ] && echo "ok   - generate: legacy section not duplicated" || { echo "FAIL - generate: legacy section duplicated"; fail=1; }
awk '/^## \[v2\.5\.0\]$/{a=NR} /^## \[v2\.4\.0\]$/{b=NR} /^<!-- BEGIN LEGACY CHANGELOG -->$/{l=NR} /^## \[v2\.3\.0\]$/{o=NR} END{exit !(a && b && l && o && a < b && b < l && l < o)}' "$work/CHANGELOG.md" && echo "ok   - generate: subsequent release order" || { echo "FAIL - generate: subsequent release order wrong"; fail=1; }
grep -q '^\[v2\.5\.0\]: https://github.com/Kong/kong-operator/compare/v2\.4\.0\.\.v2\.5\.0$' "$work/CHANGELOG.md" && echo "ok   - generate: subsequent link reference" || { echo "FAIL - generate: subsequent link reference missing"; fail=1; }
grep -q '^\[v2\.4\.0\]: ' "$work/CHANGELOG.md" && echo "ok   - generate: earlier link reference kept" || { echo "FAIL - generate: earlier link reference lost"; fail=1; }
rm -rf "$work"

# --- generate: empty-section guard test (uses a stub that emits no entries,
# mimicking the real tool when every fragment gets skipped e.g. due to a
# wrong file extension) ---
work="$(mktemp -d)"
mkdir -p "$work/changelog/unreleased"
cat > "$work/CHANGELOG.md" <<'EOF'
# Changelog

## Table of Contents

- [v2.3.0](#v230)

## [v2.3.0]

> Release date: 2026-07-01

### Fixes

- Old fix.
  [#1](https://github.com/Kong/kong-operator/pull/1)
EOF
cp "$work/CHANGELOG.md" "$work/CHANGELOG.md.orig"
cat > "$work/changelog/unreleased/100.yml" <<'EOF'
message: Entry the empty stub will not surface.
type: feature
EOF
repo_root="$PWD"
set +e
(
  cd "$work"
  CHANGELOG_BIN="$repo_root/scripts/changelog/tests/stub-changelog-empty" \
  RELEASE_DATE="2026-08-01" \
  "$repo_root/scripts/changelog/generate.sh" "v2.4.0"
) >"$work/generate.out" 2>"$work/generate.err"
rc=$?
set -e
if [ "$rc" -ne 0 ] && grep -q "refusing to archive fragments" "$work/generate.err"; then
  echo "ok   - generate: empty section guard fails loudly"
else
  echo "FAIL - generate: empty section guard did not fail as expected (rc=$rc)"; cat "$work/generate.err"; fail=1
fi
[ -f "$work/changelog/unreleased/100.yml" ] && echo "ok   - generate: guard leaves fragment un-archived" || { echo "FAIL - generate: guard archived fragment despite empty section"; fail=1; }
[ ! -d "$work/changelog/v2.4.0" ] && echo "ok   - generate: guard creates no archive dir" || { echo "FAIL - generate: guard created archive dir despite empty section"; fail=1; }
diff -u "$work/CHANGELOG.md.orig" "$work/CHANGELOG.md" >/dev/null && echo "ok   - generate: guard leaves CHANGELOG.md untouched" || { echo "FAIL - generate: guard modified CHANGELOG.md"; fail=1; }
rm -rf "$work"

# --- generate: a valid entry must not hide a skipped fragment ---
work="$(mktemp -d)"
mkdir -p "$work/changelog/unreleased"
printf '# Changelog\n\n## Table of Contents\n' > "$work/CHANGELOG.md"
cp "$work/CHANGELOG.md" "$work/CHANGELOG.md.orig"
printf 'message: One valid and one skipped entry.\ntype: feature\n' > "$work/changelog/unreleased/100.yml"
repo_root="$PWD"
set +e
(
  cd "$work"
  STUB_SKIPPED=1 \
  CHANGELOG_BIN="$repo_root/scripts/changelog/tests/stub-changelog" \
  "$repo_root/scripts/changelog/generate.sh" "v2.4.0"
) >"$work/generate.out" 2>"$work/generate.err"
rc=$?
set -e
if [ "$rc" -ne 0 ] \
  && grep -q "refusing to archive fragments" "$work/generate.err" \
  && [ -f "$work/changelog/unreleased/100.yml" ] \
  && [ ! -d "$work/changelog/v2.4.0" ] \
  && diff -u "$work/CHANGELOG.md.orig" "$work/CHANGELOG.md" >/dev/null; then
  echo "ok   - generate: partial skip guard preserves all inputs"
else
  echo "FAIL - generate: partial skip guard did not preserve all inputs (rc=$rc)"; cat "$work/generate.err"; fail=1
fi
rm -rf "$work"

# --- generate: rejects .yaml fragments ---
work="$(mktemp -d)"
mkdir -p "$work/changelog/unreleased"
printf 'message: Wrong extension.\ntype: feature\n' > "$work/changelog/unreleased/1.yaml"
printf '# Changelog\n\n## Table of Contents\n' > "$work/CHANGELOG.md"
repo_root="$PWD"
set +e
(
  cd "$work"
  CHANGELOG_BIN="$repo_root/scripts/changelog/tests/stub-changelog" \
  "$repo_root/scripts/changelog/generate.sh" "v2.4.0"
) >"$work/generate.out" 2>"$work/generate.err"
rc=$?
set -e
if [ "$rc" -ne 0 ] && grep -q "use the .yml extension" "$work/generate.err"; then
  echo "ok   - generate: rejects .yaml fragment"
else
  echo "FAIL - generate: did not reject .yaml fragment (rc=$rc)"; cat "$work/generate.err"; fail=1
fi
[ -f "$work/changelog/unreleased/1.yaml" ] && echo "ok   - generate: rejected .yaml fragment left in place" || { echo "FAIL - generate: archived .yaml fragment"; fail=1; }
rm -rf "$work"

# --- real-tool extension filter test ---
# The pinned gateway-changelog binary only recognizes *.yml fragments and
# silently skips *.yaml ones (a debug-level "Skipping file" log line, no
# error, no warning at normal verbosity). The stub used above ignores file
# content/extension entirely, so it structurally cannot catch this. Exercise
# the real installed binary directly to pin this behavior down.
changelog_version="$(sed -n 's/^changelog:[[:space:]]*"v\{0,1\}\([^"]*\)".*/\1/p' .tools_versions.yaml | head -n 1)"
default_changelog_bin="$PWD/bin/installs/github-kong-gateway-changelog/${changelog_version:-unknown}/changelog"
real_bin="${CHANGELOG_BIN:-$default_changelog_bin}"

if [ -z "${GITHUB_TOKEN:-}" ]; then
  echo "skip - real-tool: extension filter (GITHUB_TOKEN not set)"
elif [ ! -x "$real_bin" ]; then
  echo "skip - real-tool: extension filter (binary not found at $real_bin; run 'make changelog-tool')"
else
  ext_dir=".changelog-realtool-test-$$"
  rm -rf "$ext_dir"
  mkdir -p "$ext_dir"

  # .yaml fragment: must be silently skipped, never reach processing/output.
  printf 'message: Realtool yaml marker should not appear.\ntype: bugfix\n' > "$ext_dir/1.yaml"
  yaml_out="$("$real_bin" --debug generate --repo-path . --changelog-paths "$ext_dir" \
    --title "vRealToolTest" --github-issue-repo Kong/kong-operator --github-api-repo Kong/kong-operator 2>&1)" || true
  if echo "$yaml_out" | grep -q "Realtool yaml marker"; then
    echo "FAIL - real-tool: .yaml fragment was processed (expected silent skip)"; fail=1
  elif echo "$yaml_out" | grep -q "Skipping file: 1.yaml"; then
    echo "ok   - real-tool: .yaml fragment silently skipped"
  else
    echo "FAIL - real-tool: unexpected output for .yaml fragment"; echo "$yaml_out"; fail=1
  fi
  rm -f "$ext_dir"/*.yaml

  # .yml fragment: must reach the processing path. A "no commits found" error
  # is expected and fine here (this file is untracked scratch data) -- it
  # proves the file got past the extension filter and into processing.
  printf 'message: Realtool yml marker should be processed.\ntype: bugfix\n' > "$ext_dir/1.yml"
  yml_out="$("$real_bin" --debug generate --repo-path . --changelog-paths "$ext_dir" \
    --title "vRealToolTest" --github-issue-repo Kong/kong-operator --github-api-repo Kong/kong-operator 2>&1)" || true
  if echo "$yml_out" | grep -q "processing changelog file: 1.yml"; then
    echo "ok   - real-tool: .yml fragment reaches processing path"
  else
    echo "FAIL - real-tool: .yml fragment did not reach processing path"; echo "$yml_out"; fail=1
  fi

  rm -rf "$ext_dir"
fi

# --- post-process-changelog-for-konghq test ---
work="$(mktemp -d)"
cat > "$work/in.md" <<'EOF'
# Changelog

## Table of Contents

- [v2.4.0](#v240)

## Unreleased

### Fixes

- Pending change.

## [v2.5.0]

> Release date: 2026-08-01

### Features

- New change.
  [#2](https://github.com/Kong/kong-operator/pull/2)

<!-- BEGIN LEGACY CHANGELOG -->
## [v2.4.0]

> Release date: 2026-07-01

### Fixes

- Old change.
  [#1](https://github.com/Kong/kong-operator/pull/1)

[v2.4.0]: https://github.com/Kong/kong-operator/compare/v2.3.0..v2.4.0
<!-- END LEGACY CHANGELOG -->
EOF
scripts/post-process-changelog-for-konghq.sh "$work/in.md" "$work/out.md" "2.4.0"
grep -q '^## 2\.5\.0$' "$work/out.md" && echo "ok   - post-process: new release heading" || { echo "FAIL - post-process: new release heading missing"; fail=1; }
grep -q '^\*\*Release date\*\*: 2026-08-01$' "$work/out.md" && echo "ok   - post-process: release date" || { echo "FAIL - post-process: release date missing"; fail=1; }
grep -q '^## 2\.4\.0$' "$work/out.md" && echo "ok   - post-process: legacy release heading" || { echo "FAIL - post-process: legacy release heading missing"; fail=1; }
if grep -qE 'Unreleased|LEGACY|Pending change|^\[v2\.4\.0\]:' "$work/out.md"; then
  echo "FAIL - post-process: leaked pending entries, markers, or link definition"; fail=1
else
  echo "ok   - post-process: omits pending entries, markers, and link definitions"
fi
awk '/^## 2\.5\.0$/{n=NR} /^## 2\.4\.0$/{o=NR} END{exit !(n && o && n < o)}' "$work/out.md" && echo "ok   - post-process: release order" || { echo "FAIL - post-process: release order wrong"; fail=1; }
rm -rf "$work"

# --- verify test ---
if scripts/changelog/verify.sh "$here/verify/good" >/dev/null 2>&1; then
  echo "ok   - verify: accepts good fragments"
else
  echo "FAIL - verify: rejected good fragments"; fail=1
fi
if scripts/changelog/verify.sh "$here/verify/bad" >/dev/null 2>&1; then
  echo "FAIL - verify: accepted bad fragment"; fail=1
else
  echo "ok   - verify: rejects bad fragments"
fi
if scripts/changelog/verify.sh "$here/verify/bad-scope" >/dev/null 2>&1; then
  echo "FAIL - verify: accepted invalid scope"; fail=1
else
  echo "ok   - verify: rejects invalid scope"
fi
if scripts/changelog/verify.sh "$here/verify/wrong-extension" >/dev/null 2>&1; then
  echo "FAIL - verify: accepted .yaml fragment"; fail=1
else
  echo "ok   - verify: rejects .yaml fragments"
fi

# --- pr-fragment-status: the changelog/not-required label is the only signal ---
# Changelog notes are required by default. A PR is exempt only when it
# carries the changelog/not-required label; the title does not matter.
pfs_check() { # name labels expect_status
  local name="$1" labels="$2" exp_status="$3"
  local out status fragment_path
  out="$(PR_LABELS="$labels" PR_NUMBER=1 scripts/changelog/pr-fragment-status.sh)"
  status="$(echo "$out" | sed -n 's/^status=//p')"
  fragment_path="$(echo "$out" | sed -n 's/^fragment_path=//p')"
  if [ "$status" != "$exp_status" ]; then
    echo "FAIL - pr-fragment-status: $name (status got '$status' want '$exp_status')"; echo "$out"; fail=1
    return
  fi
  if [ "$fragment_path" != "changelog/unreleased/1.yml" ]; then
    echo "FAIL - pr-fragment-status: $name (fragment_path got '$fragment_path' want 'changelog/unreleased/1.yml')"; echo "$out"; fail=1
    return
  fi
  echo "ok   - pr-fragment-status: $name"
}

pfs_check "no labels: a fragment is required" "" required
pfs_check "unrelated label: a fragment is required" "kind/enhancement" required
pfs_check "changelog/not-required label exempts the PR" "changelog/not-required" exempt
pfs_check "changelog/not-required among other labels exempts the PR" $'kind/bug\nchangelog/not-required' exempt

# A similar-looking label must not exempt the PR.
pfs_check "changelog/not-requireds label does not match" "changelog/not-requireds" required
pfs_check "required/changelog label does not exempt the PR" "required/changelog" required

# --- pr-fragment-status: fragment_path honours a FRAGMENT_DIR override ---
out="$(FRAGMENT_DIR="custom/dir" PR_LABELS="" PR_NUMBER=7 scripts/changelog/pr-fragment-status.sh)"
fragment_path="$(echo "$out" | sed -n 's/^fragment_path=//p')"
if [ "$fragment_path" = "custom/dir/7.yml" ]; then
  echo "ok   - pr-fragment-status: FRAGMENT_DIR override is reflected in fragment_path"
else
  echo "FAIL - pr-fragment-status: FRAGMENT_DIR override (fragment_path got '$fragment_path' want 'custom/dir/7.yml')"; fail=1
fi

# --- pr-fragment-status: PR_JSON_FILE mode ---
# This is the code path the changelog-gate CI job uses (via `gh api ... >
# pr.json`). Exercise it directly, including the failure shapes a
# transient/malformed `gh api` response can produce -- the script must
# always exit 0 (policy belongs to callers) even then.
pfs_json_check() { # name json_content_or_missing expect_status
  local name="$1" json="$2" exp_status="$3"
  local jf out rc status
  jf="$(mktemp)"
  if [ "$json" = "__MISSING__" ]; then
    rm -f "$jf"
    jf="/nonexistent-path/does-not-exist-$$.json"
  else
    printf '%s' "$json" > "$jf"
  fi
  set +e
  out="$(PR_JSON_FILE="$jf" scripts/changelog/pr-fragment-status.sh)"
  rc=$?
  set -e
  [ "$json" != "__MISSING__" ] && rm -f "$jf"
  if [ "$rc" -ne 0 ]; then
    echo "FAIL - pr-fragment-status(json): $name (expected exit 0, got $rc)"; echo "$out"; fail=1
    return
  fi
  status="$(echo "$out" | sed -n 's/^status=//p')"
  if [ "$status" != "$exp_status" ]; then
    echo "FAIL - pr-fragment-status(json): $name (status got '$status' want '$exp_status')"; echo "$out"; fail=1
    return
  fi
  echo "ok   - pr-fragment-status(json): $name"
}

pfs_json_check "valid PR JSON without the label requires a fragment" \
  '{"labels":[],"number":42}' required
pfs_json_check "valid PR JSON with the label is exempt" \
  '{"labels":[{"name":"changelog/not-required"}],"number":42}' exempt
pfs_json_check "missing PR_JSON_FILE degrades to error, not a crash" \
  "__MISSING__" error
pfs_json_check "malformed PR_JSON_FILE degrades to error, not a crash" \
  'not json at all {{{' error

# --- skippable-paths: table-driven golden tests ---
# Drives check-docs-only-changes.sh via the CHANGED_FILES override (no git
# needed). The NOT-skippable direction is the important half: it's what
# stops a future well-meaning broadening of the regex from silently
# disabling CI for real code.
skp_check() { # name changed_files(newline-separated) expect_docs_only
  local name="$1" files="$2" exp="$3"
  local out docs_only
  out="$(CHANGED_FILES="$files" GITHUB_OUTPUT=/dev/stdout scripts/check-docs-only-changes.sh)"
  docs_only="$(echo "$out" | sed -n 's/^docs_only=//p')"
  if [ "$docs_only" != "$exp" ]; then
    echo "FAIL - skippable-paths: $name (docs_only got '$docs_only' want '$exp')"; echo "$out"; fail=1
    return
  fi
  echo "ok   - skippable-paths: $name"
}

skp_check "per-PR fragment alone is skippable" \
  "changelog/unreleased/4999.yml" true
skp_check "a markdown file alone is skippable" \
  "docs/some-page.md" true
skp_check "fragment + markdown mix is skippable" \
  "$(printf 'changelog/unreleased/4999.yml\ndocs/some-page.md')" true
skp_check "a real script is not skippable" \
  "scripts/changelog/verify.sh" false
skp_check "a CI workflow itself is not skippable" \
  ".github/workflows/tests.yaml" false
skp_check "the schema template doc is not skippable" \
  "changelog/unreleased/CHANGELOG_TEMPLATE.yaml" false
skp_check "wrong extension (.yaml instead of .yml) is not skippable" \
  "changelog/unreleased/4999.yaml" false
skp_check "a Go file is not skippable" \
  "controller/dataplane/controller.go" false
skp_check "one non-skippable file poisons a fragment mix" \
  "$(printf 'changelog/unreleased/4999.yml\ncontroller/dataplane/controller.go')" false

exit "$fail"
