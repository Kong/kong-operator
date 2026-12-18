---
name: "🚀 Release"
about: 'Tracking a new release of the Kong Operator'
title: ''
labels: 'area/release'
assignees: ''

---

## Steps

This release pipeline is under continuous improvement. If you encounter any problem, please refer to the [troubleshooting](#troubleshooting) section of this document.
If the troubleshooting section does not contain the answer to the problem you encountered, please create an issue to improve either the pipeline (if the problem is a bug), or this document (if the problem is caused by human error).

- [ ] Check the existing [releases][releases] and determine the next version number.
- [ ] Check [default versions](#verify-default-hardcoded-versions) of images (see below).
- [ ] Check that the fragments under `changelog/unreleased` are complete. The release workflow generates the new version section in `CHANGELOG.md`. Older entries are in `CHANGELOG_old.md`.
  - [ ] Make sure to add any changes to already supported resources (e.g. changing labels of managed `DataPlane`s) which might cause other resources (e.g. Pods) to be recreated.
- [ ] Ensure that dependencies in `go.mod` reference released tags (no unreleased main snapshots).
- [ ] Ensure that all generators have run properly (e.g. `make generate manifests`) so that updates to things like CRDs are handled for the release, double check that all manifests from `config/samples/` still work as intended.
- [ ] From [GitHub release action][release-action], start a new workflow run:
  - Set the `Use workflow from` to the release branch: e.g. `release/1.2.x`
    - If you want to release a major or minor version, set the `Use workflow from` to the `main` branch otherwise set it to the release branch (e.g. `release/1.2.x`).
  - Set the `tag` input set to the target version (e.g. `v1.2.0`).
  - Set the `latest` input to indicate whether this release should be tagged as `latest`.
  - Set the `release_type` input to `release` or `prerelease`.
  - Set `release_issue_number` to this issue's number so that the workflow can comment back with the docs PR link.
- [ ] Wait for the workflow to complete.
- [ ] The CI should create a PR in the [Kong Operator][ko-prs] repo that bumps KO version in `VERSION` file and manifests. Merge it.
- [ ] After the PR is merged, [release-bot][release-bot-workflow] workflow will be triggered. It will create a new GH release, as well as a release branch (if not patch or prerelease):
  - [ ] Check the [releases][releases] page and confirm the `latest` badge is on the expected release (this now follows the `latest` workflow input automatically, no manual step needed).
  - [ ] If the release is not a patch or prerelease, check the `release/N.M.x` release branch exists.
- [ ] Update the official documentation at [https://github.com/Kong/developer.konghq.com/][docs_repo]
  - [ ] **Changelog, CLI configuration options, and CRD reference**: Automatically synced by the release workflow (when `latest=true`). A docs PR will be created in the [docs repo][docs_repo] and a comment will be posted in this issue. Review and merge the PR when ready.
  - [ ] When the release is performed from a release branch (e.g. `release/2.2.x`), backport the changelog entry of the release to the `main` branch.
  - [ ] Update supported releases table at <https://github.com/Kong/developer.konghq.com/blob/main/app/_data/products/operator.yml>
- [ ] Major/Minor only:
  - [ ] Update `renovate.json` config which targets the latest release branch (e.g. `release/2.1.x`) to update the `matchBaseBranches` field to the new release branch (e.g. `release/2.2.x`).
  - [ ] Update `.github/workflows/charts-sync.yaml` workflow by replacing the old release branch (e.g. `release/2.1.x`) with the new one (e.g. `release/2.2.x`) in the `branches` section.
  - [ ] Remove `.github/workflows/charts-sync.yaml` from the old release branch (e.g. `release/2.1.x`) if it exists.
  - [ ] Update `.github/govulncheck_branches.yaml` by adding the new release branch (e.g. `release/2.2.x`) and its artifact name.

## Conformance tests report

Trigger for released version CI workflow [Generate Kubernetes Gateway API conformance tests report](https://github.com/Kong/kong-operator/actions/workflows/conformance_tests_report.yaml), verify artifacts and submit them via pull request to [Kubernetes Gateway API Conformance Reports](https://github.com/kubernetes-sigs/gateway-api/tree/main/conformance/reports).

**Only for major and minor releases**:

- [ ] After the release tag is created, bump the `fromVersion` in the `upgrade from one before latest to latest minor` [upgrade E2E test][helm_upgrade_test] to the one before the latest minor release.
- [ ] When the release contains breaking changes which precludes an automated upgrade make sure this is documented in the release notes and the Helm chart's [UPGRADE.md][helm-chart-upgrade].
- [ ] Schedule a retro meeting. Invite the team (team-kubernetes@konghq.com) and a Product Manager. Remember to link to [retro notes](https://docs.google.com/document/d/15gDtl425zyttbDwA8qQrh5yBgTD5OpnhjOquqfSJUx4/edit#heading=h.biunbyheelys) in the invite description

[docs_repo]: https://github.com/Kong/developer.konghq.com/
[helm_upgrade_test]: https://github.com/Kong/kong-operator/blob/54c3badf91c4205029c1a247cba09ad55d984f3d/test/e2e/helm_install_upgrade_test.go
[release-bot-workflow]: ../workflows/release-bot.yaml
[helm-chart-upgrade]: ../../charts/kong-operator/UPGRADE.md

## Verify default hardcoded versions

> **NOTE**: These versions should be automatically updated via Renovate.
> As part of the release workflow please verify that this is indeed the case and the automation still works.

The packages [pkg/consts][consts-pkg] contains a list of default versions for the operator.
These versions should be up to date to match the new release.

The example consts to look for:

- `DefaultDataPlaneTag`

## GitHub App

The release workflows authenticate as Kong's Team k8s GitHub App, minting a short-lived installation
token in every job that needs one (`actions/create-github-app-token`, fed by the
`GH_APP__KONG_K8S__APP_ID` variable and the `GH_APP__KONG_K8S__PRIVATE_KEY` secret). Release PRs, docs
PRs, release branches and cherry-pick PRs are all created with that token: there is no personal access
token involved, so nothing has to be rotated.

The step that creates the GitHub release and its tag, in `release-bot`, mints its own token the same
way, so no step in the release flow writes with the built-in Actions token.

## Troubleshooting

### The release needs to be started again with the same tag

If the release workflow needs to be started again with the same input version, the release branch needs to be deleted. The release branch is created by the CI and it's named `release/v<version>`. For example, if the release version is `v0.1.0`, the release branch will be `release/v0.1.0`.

It's only safe to start a release workflow with the version that was previously used if:

- The release PR to the gateway-operator repo is not merged yet.
- The external hub PRs are not merged yet.
- The tag that matches the release version does not exist.

Otherwise, if the above conditions are not meet, the release cannot be restarted. A new release needs to be started with an input version that would be next in semantic versioning.

Steps:

1. Delete the PR created by a release workflow.
1. Update the repository with the correct changes.
1. Start a new release workflow run.

[releases]: https://github.com/kong/kong-operator/releases
[release-action]: https://github.com/kong/kong-operator/actions/workflows/release.yaml
[consts-pkg]: https://github.com/kong/kong-operator/blob/main/pkg/consts/consts.go
[ko-prs]: https://github.com/kong/kong-operator/pulls
