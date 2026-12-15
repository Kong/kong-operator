# Changelog fragments

We generate `CHANGELOG.md` at release time from per-PR fragment files. Do not edit `CHANGELOG.md` directly in feature PRs. The entries written before the fragment workflow are archived in [CHANGELOG_old.md](../CHANGELOG_old.md) and are included at the end of `CHANGELOG.md` so older anchor links keep working.

## When a fragment is required

By default a PR needs no changelog fragment. When the change needs a release note, a maintainer adds the `required/changelog` label. A PR with that label must contain `changelog/unreleased/kong-operator/<PR-number>.yml`, and CI (`changelog-gate`) fails while the file is missing.

You write the fragment yourself. It is not generated from the PR title.

## Writing a fragment

Copy `changelog/unreleased/kong-operator/CHANGELOG_TEMPLATE.yaml` to `<PR-number>.yml` and fill it in. Use the `.yml` extension because the release generator silently skips `.yaml` files.

- `message` (required): the release note. It can span multiple lines.
- `type` (required): `feature`, `bugfix`, `dependency`, `deprecation`, `breaking_change`, or `performance`.
- `scope` (optional): `dataplane`, `controlplane`, `gateway`, `hybridgateway`, `konnect`, `aigateway`, `eventgateway`, `crd`, or `deps`.

CI schema-lints every fragment in the directory. A malformed fragment fails even without the label.

## Re-running the gate

Commit and push the fragment. That push runs `changelog-gate` again. If a label changed after the last run, a user with write access must click "Re-run all jobs" on the `tests` workflow.

## Generating (release time only)

`make changelog VERSION=vX.Y.Z` assembles the version section into `CHANGELOG.md`, merges the archived entries from `CHANGELOG_old.md` at the end, and moves consumed fragments to `changelog/<version>/`. The release workflow runs this automatically.

Entries under `## Unreleased` in `CHANGELOG.md` predate the fragment workflow. The generator does not consume them. Move them to fragments before the first fragment-based release.
