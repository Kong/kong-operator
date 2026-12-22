#!/usr/bin/env bash
# Merge the archived pre-fragment changelog into CHANGELOG.md.
# Usage: merge-old-changelog.sh <changelog-file> <old-source-file>
#
# The source file delimits its Table of Contents entries and its release
# sections (with link reference definitions) with HTML comments. This script
# replaces any legacy regions from an earlier run, so it is idempotent.
set -euo pipefail

changelog="${1:?changelog file}"
old="${2:?old changelog source file}"

[ -f "$old" ] || {
  echo "ERROR: old changelog source not found: $old" >&2
  exit 1
}

for marker in \
  '<!-- BEGIN LEGACY TOC -->' \
  '<!-- END LEGACY TOC -->' \
  '<!-- BEGIN LEGACY CHANGELOG -->' \
  '<!-- END LEGACY CHANGELOG -->'; do
  if ! grep -qxF "$marker" "$old"; then
    echo "ERROR: $old: missing marker: $marker" >&2
    exit 1
  fi
done

toc_file="$(mktemp)"
body_file="$(mktemp)"
cleaned="$(mktemp)"
out="$(mktemp)"
trap 'rm -f "$toc_file" "$body_file" "$cleaned" "$out"' EXIT

awk '
  /^<!-- BEGIN LEGACY TOC -->$/ { in_toc = 1; next }
  /^<!-- END LEGACY TOC -->$/ { in_toc = 0; next }
  in_toc { print }
' "$old" > "$toc_file"

awk '
  /^<!-- BEGIN LEGACY CHANGELOG -->$/ { in_body = 1 }
  in_body { print }
  /^<!-- END LEGACY CHANGELOG -->$/ { in_body = 0 }
' "$old" > "$body_file"

# Remove any legacy TOC lines and legacy body from an earlier run, and insert
# the source TOC entries after the current (new) TOC entries.
awk -v tocfile="$toc_file" '
  BEGIN {
    n_old_toc = 0
    while ((getline line < tocfile) > 0) {
      n_old_toc++
      old_toc_lines[n_old_toc] = line
      old_toc[line] = 1
    }
    close(tocfile)
  }
  function flush_toc(    i) {
    print ""
    for (i = 1; i <= toc_count; i++) print toc_buf[i]
    for (i = 1; i <= n_old_toc; i++) print old_toc_lines[i]
    print ""
    toc_count = 0
  }
  {
    if (in_toc) {
      if ($0 ~ /^- / || $0 ~ /^[[:space:]]*$/) {
        if ($0 != "" && !($0 in old_toc)) toc_buf[++toc_count] = $0
        next
      }
      flush_toc()
      in_toc = 0
    }
  }
  /^<!-- BEGIN LEGACY CHANGELOG -->$/ { skip_legacy = 1; next }
  /^<!-- END LEGACY CHANGELOG -->$/ { skip_legacy = 0; next }
  skip_legacy { next }
  /^## Table of Contents$/ {
    in_toc = 1
    toc_count = 0
    print
    next
  }
  { print }
  END {
    if (in_toc) flush_toc()
  }
' "$changelog" > "$cleaned"

# Append the legacy body at the end, with exactly one blank line before it.
# Link reference definitions added by merge-changelog stay after the legacy
# block, at the bottom of the file.
awk -v bodyfile="$body_file" '
  { lines[NR] = $0 }
  END {
    last = NR
    while (last > 0 && lines[last] ~ /^[[:space:]]*$/) last--
    head = last
    first_def = 0
    while (head > 0) {
      if (lines[head] ~ /^\[[^]]+\]: [^[:space:]]/) {
        first_def = head
        head--
      } else if (lines[head] ~ /^[[:space:]]*$/) {
        head--
      } else {
        break
      }
    }
    for (i = 1; i <= head; i++) print lines[i]
    if (head > 0) print ""
    while ((getline line < bodyfile) > 0) print line
    close(bodyfile)
    if (first_def > 0) {
      print ""
      for (i = first_def; i <= last; i++) print lines[i]
    }
  }
' "$cleaned" > "$out"

mv "$out" "$changelog"
