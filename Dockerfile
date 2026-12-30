# ------------------------------------------------------------------------------
# Builder
# ------------------------------------------------------------------------------

FROM --platform=$BUILDPLATFORM golang:1.27.5@sha256:69a66737734b5ce5a8fd0d5f4a6f2cfa052d4c5771d9617947b0603680551deb AS builder

WORKDIR /workspace
ARG GOPATH
ARG GOCACHE
ARG PREBUILT=false
# Use cache mounts to cache Go dependencies and bind mounts to avoid unnecessary
# layers when using COPY instructions for go.mod and go.sum.
# https://docs.docker.com/build/guide/mounts/
RUN --mount=type=cache,target=$GOPATH/pkg/mod \
    --mount=type=cache,target=$GOCACHE \
    --mount=type=bind,source=go.sum,target=go.sum \
    --mount=type=bind,source=go.mod,target=go.mod \
    --mount=type=bind,source=third_party,target=third_party \
    if [ "${PREBUILT}" != "true" ]; then \
        go mod download -x; \
    fi

COPY ingress-controller/ ingress-controller/
COPY cmd/main.go cmd/main.go
COPY modules/ modules/
COPY controller/ controller/
COPY pkg/ pkg/
COPY api/ api/
COPY internal/ internal/
COPY Makefile Makefile

ARG TARGETPLATFORM
ARG TARGETOS
ARG TARGETARCH
ARG TAG
ARG COMMIT
ARG REPO_INFO
ARG CGO_ENABLED=0

RUN printf "Building for TARGETPLATFORM=${TARGETPLATFORM}" \
    && printf ", TARGETARCH=${TARGETARCH}" \
    && printf ", TARGETOS=${TARGETOS}" \
    && printf ", TARGETVARIANT=${TARGETVARIANT} \n" \
    && printf "With 'uname -s': $(uname -s) and 'uname -m': $(uname -m)"

# Use cache mounts to cache Go dependencies and bind mounts to avoid unnecessary
# layers when using COPY instructions for go.mod and go.sum.
# https://docs.docker.com/build/guide/mounts/
RUN --mount=type=bind,source=.,target=/prebuilt \
    --mount=type=cache,target=$GOPATH/pkg/mod \
    --mount=type=cache,target=$GOCACHE \
    --mount=type=bind,source=go.sum,target=go.sum \
    --mount=type=bind,source=go.mod,target=go.mod \
    --mount=type=bind,source=third_party,target=third_party \
    mkdir -p bin; \
    if [ "${PREBUILT}" = "true" ]; then \
        cp "/prebuilt/bin/manager-linux-${TARGETARCH}" bin/manager; \
    else \
        make build.operator; \
    fi

# ------------------------------------------------------------------------------
# UBI (Red Hat certification)
# ------------------------------------------------------------------------------

# UBI minimal is used instead of UBI micro because it ships the RHEL CA bundle
# needed for outbound TLS (Konnect, Kubernetes API, OIDC, etc.). Keep this image
# at the latest UBI 9.8 digest so certification does not detect unapplied errata.
FROM registry.access.redhat.com/ubi9/ubi-minimal:1797412520@sha256:cdad2bb34938366adda32bf0577b401825b78c0f07bcf2bbd3242b684320a5eb AS ubi

ARG TAG
ARG NAME="Kong Operator"
ARG DESCRIPTION="Kong Operator the ultimate Kubernetes Operator for Kong"
ARG MAINTAINER="Kong Inc."
ARG RELEASE="1"

LABEL name="${NAME}" \
    description="${DESCRIPTION}" \
    org.opencontainers.image.description="${DESCRIPTION}" \
    vendor="Kong" \
    maintainer="${MAINTAINER}" \
    version="${TAG}" \
    release="${RELEASE}" \
    url="https://github.com/kong/kong-operator" \
    summary="A Kubernetes Operator for the Kong Gateway."

WORKDIR /
COPY --from=builder /workspace/bin/manager /manager
# Red Hat certification requires licensing information in /licenses. WORKDIR
# creates the directory with mode 0755, while --chmod makes the files read-only.
WORKDIR /licenses
COPY --chmod=0444 LICENSE LICENSES .
WORKDIR /
USER 65532:65532

ENTRYPOINT ["/manager"]

# ------------------------------------------------------------------------------
# Distroless (default)
# ------------------------------------------------------------------------------

# Use distroless as minimal base image to package the operator binary
# Refer to https://github.com/GoogleContainerTools/distroless for more details
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS distroless

ARG TAG
ARG NAME="Kong Operator"
ARG DESCRIPTION="Kong Operator the ultimate Kubernetes Operator for Kong"

LABEL name="${NAME}" \
    description="${DESCRIPTION}" \
    org.opencontainers.image.description="${DESCRIPTION}" \
    vendor="Kong" \
    version="${TAG}" \
    release="1" \
    url="https://github.com/kong/kong-operator" \
    summary="A Kubernetes Operator for the Kong Gateway."

WORKDIR /
COPY --from=builder /workspace/bin/manager .
USER 65532:65532

ENTRYPOINT ["/manager"]
