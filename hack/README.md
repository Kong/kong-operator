# Red Hat certification runbook for 2.4.1

Certification of `kong-operator` 2.4.1 from the `cert/2.4.1` branch. The
branch is a throwaway workspace: it carries the bundle tooling from #6860
and an image-push workflow, because `release/2.4.x` has no `-redhat`
release chain. Do not merge this branch.

## Prerequisites

- Partner Connect projects and their component IDs:
  - operator container image
  - Kong Gateway container image (owned by team-gateway)
  - operator bundle (a separate project type). Add the GitHub account that
    opens the certified-operators PR to the authorized GitHub users of this
    project.
- A Pyxis API token from catalog.redhat.com (personal, not a repo secret)
- Triage or write access to `Kong/kong-operator`, to add the PR label
- `preflight`, `docker` with buildx, `jq`, and `mise` (`make` uses it to get
  `operator-sdk`, `opm`, `kustomize` and `yq`)
- For step 5 only: a personal registry account that you can push to, for
  example quay.io, with public `kong-operator-bundle` and
  `kong-operator-catalog` repositories. They hold test images: Red Hat
  builds the published bundle and catalog images. The test cluster pulls
  them without a pull secret. Do not use `docker.io/kong`.
- An OpenShift 4.21 or later cluster for the install validation. The bundle
  declares `com.redhat.openshift.versions: v4.21`, which means 4.21 and later.

## 1. Push the UBI operator image

The Go code of the image must be the code of the 2.4.1 release. If
`release/2.4.x` gets more commits before the `v2.4.1` tag, rebase
`cert/2.4.1` on it and push the branch first. Then add the
`cert-push-ubi` label to PR #7038:

```sh
git fetch origin
git diff origin/release/2.4.x origin/cert/2.4.1 --stat   # only the bundle tooling
# once, if the label does not exist
gh label create cert-push-ubi --repo Kong/kong-operator \
  --description "Build and push the -redhat image of a cert branch"
gh pr edit 7038 --repo Kong/kong-operator --add-label cert-push-ubi
```

The label starts the `cert-push-ubi` workflow on the PR head commit. It
pushes `docker.io/kong/kong-operator:2.4.1-redhat` for amd64 and arm64, and
stops if the image tag exists already. To run it again, remove the label and
add it again. The run summary shows the commit and the index digest. Record both in the certification issue. Use the index digest,
not a per-architecture digest, as `<OPERATOR_DIGEST>` below.

```sh
docker buildx imagetools inspect docker.io/kong/kong-operator:2.4.1-redhat
```

## 2. Certify the operator image

Run the dry run first: the release branch has no per-PR preflight job, so
the first check of this image happens here. `--submit` pairs the tag with
the digest and cannot be undone.

preflight exits with 0 also when a check fails. Read the result line of
each run: it must be `Preflight result: PASSED`.

```sh
export PFLT_PYXIS_API_TOKEN=<PYXIS_TOKEN>
IMAGE=docker.io/kong/kong-operator:2.4.1-redhat

# dry run
preflight check container "$IMAGE" --platform amd64
preflight check container "$IMAGE" --platform arm64

# submit
preflight check container "$IMAGE" --platform amd64 \
  --submit --certification-component-id <OPERATOR_IMAGE_PROJECT_ID>
preflight check container "$IMAGE" --platform arm64 \
  --submit --certification-component-id <OPERATOR_IMAGE_PROJECT_ID>
```

Wait for the certification to publish in Partner Connect.

## 3. Certify the Kong Gateway image

Same procedure with the `-rhel` tag of Kong Gateway and the gateway project
ID: dry run first, then one submission for each architecture that the image
has. Coordinate with team-gateway: they own the project and answer CVE
exception requests.

```sh
preflight check container <GATEWAY_RHEL_IMAGE> --platform amd64
preflight check container <GATEWAY_RHEL_IMAGE> --platform amd64 \
  --submit --certification-component-id <GATEWAY_PROJECT_ID>
```

Steps 2 and 3 can run in parallel. Both must be published before the
bundle submission.

## 4. Generate the bundle

Set the variables once, in the shell that runs steps 4 and 5. Every bundle
target regenerates the bundle, and without these variables it uses the
VERSION file (2.4.0) and an unpinned operator image.

```sh
export BUNDLE_VERSION=2.4.1
export OPERATOR_IMAGE=docker.io/kong/kong-operator:2.4.1-redhat@sha256:<OPERATOR_DIGEST>
# test images, in your personal registry
export BUNDLE_IMAGE=quay.io/<USER>/kong-operator-bundle:2.4.1
export CATALOG_IMAGE=quay.io/<USER>/kong-operator-catalog:2.4.1
```

Write the digest of the certified `-rhel` gateway image into both files
that hold the gateway image. `verify-bundle.sh` fails if they differ.

```sh
# value of RELATED_IMAGE_KONG
$EDITOR config/olm/manager_olm_patch.yaml
# image of the kong-gateway entry in spec.relatedImages
$EDITOR config/manifests/bases/kong-operator.clusterserviceversion.yaml

make bundle bundle.validate
```

`OPERATOR_IMAGE` must carry the digest: `verify-bundle.sh` fails on a tag,
and Red Hat rejects a bundle whose operator image is not digest-pinned.

## 5. Validate the install

In the same shell as step 4:

```sh
make catalog.push   # builds and pushes the bundle image, then the catalog image
make test.olm
```

`test.olm` installs the operator through OLM and checks the conversion
webhook and the four validating webhooks. Set `KEEP=true` to keep the
install for debugging. Set `PREFLIGHT=<path to preflight>` to also run
`preflight check operator`.

## 6. Submit to certified-operators

certified-operators uses the file-based catalog (FBC) workflow. A release
has two steps: the bundle PR releases the bundle image, then a catalog PR
adds the bundle to the OpenShift catalogs. With `release-config.yaml`, the
Red Hat pipeline opens the catalog PR itself.

Fork `redhat-openshift-ecosystem/certified-operators` and open a PR with
the title `operator kong-operator (v2.4.1)` that adds:

```text
operators/kong-operator/
  ci.yaml
  v2.4.1/
    manifests/            # copy of bundle/manifests
    metadata/             # copy of bundle/metadata
    release-config.yaml
```

`ci.yaml`:

```yaml
---
cert_project_id: <OPERATOR_BUNDLE_PROJECT_ID>
fbc:
  enabled: true
  catalog_mapping:
    - template_name: basic.yaml
      type: olm.template.basic
      catalog_names: ["v4.21", "v4.22", "v4.23", "v5.0", "v5.1"]
```

`catalog_names` must match the directories in `catalogs/` from v4.21 up.

`v2.4.1/release-config.yaml`:

```yaml
---
catalog_templates:
  - template_name: basic.yaml
    channels: [stable, fast]
    defaultChannel: stable
```

The pipeline creates `catalog-templates/basic.yaml` when it adds the first
bundle. Use the basic template: the semver template accepts only the
channel names `Fast`, `Stable` and `Candidate`.

The bundle PR merges when its checks pass. Then check that the catalog PR
opens, passes, and merges. Archive the old `kong-gateway-operator` package
in Partner Connect once.

## 7. Acceptance

On a fresh OpenShift 4.21 cluster, install `kong-operator` from
OperatorHub, create a Gateway, and verify that it serves traffic with the
certified Kong Gateway image.
