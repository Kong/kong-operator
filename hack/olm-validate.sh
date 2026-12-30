#!/usr/bin/env bash
# Installs the operator through OLM from a test catalog image and checks the
# parts that a successful CSV does not prove: the conversion webhook and the
# validating webhooks are reachable through the Service and certificates that
# OLM creates. Optionally runs `preflight check operator` afterwards.
#
# Run it before a certified-operators submission, against an OpenShift cluster
# (or any cluster with OLM) in the current kubeconfig context. Build and push
# the images first with `make catalog.push`.
#
# Usage: CATALOG_IMAGE=<image> hack/olm-validate.sh
#
# Environment:
#   CATALOG_IMAGE      Catalog image to install from (required).
#   BUNDLE_IMAGE       Bundle image. Required only when PREFLIGHT is set.
#   PACKAGE            Package name. Default: kong-operator.
#   CHANNEL            Channel to subscribe to. Default: stable.
#   NAMESPACE          Namespace for the catalog, the OperatorGroup and the
#                      operator. It is created and, on teardown, deleted.
#                      Default: kong-olm-validate.
#   TIMEOUT            Wait time for each step, in seconds. Default: 600.
#   KEEP               Set to true to skip the teardown, for debugging.
#   PREFLIGHT          Path to the preflight binary. When set, preflight runs
#                      after the teardown, because it installs the operator itself.
#   ARTIFACTS          Directory for preflight results. Default: ./olm-validate-artifacts.
#   KUBECTL            kubectl or oc binary. Default: kubectl.
set -euo pipefail

CATALOG_IMAGE="${CATALOG_IMAGE:?set CATALOG_IMAGE to the catalog image built by make catalog.push}"
BUNDLE_IMAGE="${BUNDLE_IMAGE:-}"
PACKAGE="${PACKAGE:-kong-operator}"
CHANNEL="${CHANNEL:-stable}"
NAMESPACE="${NAMESPACE:-kong-olm-validate}"
TIMEOUT="${TIMEOUT:-600}"
KEEP="${KEEP:-false}"
PREFLIGHT="${PREFLIGHT:-}"
ARTIFACTS="${ARTIFACTS:-$PWD/olm-validate-artifacts}"
KUBECTL="${KUBECTL:-kubectl}"

CATALOG_NAME="${PACKAGE}-validate"
CHECK_NAME="olm-validate"

log() { echo "olm-validate: $*"; }
fail() {
	echo "olm-validate: FAIL: $*" >&2
	exit 1
}

# Polls a command until it prints a non-empty value or TIMEOUT expires.
wait_for_value() {
	local what="$1"
	shift
	local deadline=$((SECONDS + TIMEOUT)) value=""
	while [ "$SECONDS" -lt "$deadline" ]; do
		value="$("$@" 2>/dev/null || true)"
		if [ -n "$value" ]; then
			echo "$value"
			return 0
		fi
		sleep 5
	done
	fail "timed out after ${TIMEOUT}s waiting for $what"
}

teardown() {
	if [ "$KEEP" = "true" ]; then
		log "KEEP=true: the install in namespace $NAMESPACE is not removed"
		return
	fi
	log "removing the test install"
	# The test objects go first, while the operator still runs and can remove
	# its finalizers.
	"$KUBECTL" delete gatewayconfigurations.v2beta1.gateway-operator.konghq.com "$CHECK_NAME" \
		-n "$NAMESPACE" --ignore-not-found --wait=true --timeout=60s >/dev/null 2>&1 || true
	"$KUBECTL" delete subscriptions.operators.coreos.com "$PACKAGE" -n "$NAMESPACE" --ignore-not-found >/dev/null 2>&1 || true
	"$KUBECTL" delete clusterserviceversions.operators.coreos.com --all -n "$NAMESPACE" --ignore-not-found >/dev/null 2>&1 || true
	"$KUBECTL" delete namespace "$NAMESPACE" --ignore-not-found --wait=true --timeout="${TIMEOUT}s" >/dev/null 2>&1 ||
		log "WARNING: namespace $NAMESPACE was not removed in time"
	# OLM does not remove CRDs on uninstall, and deleting them would delete
	# every object of these kinds in the cluster, so they stay.
	log "the CRDs stay in the cluster; remove them by hand on a dedicated test cluster"
}

# Sends a server-side dry-run create. The API server calls the matching
# validating webhook; with failurePolicy Fail, a webhook that OLM did not wire
# correctly makes the request fail with "failed calling webhook".
check_webhook() {
	local what="$1" manifest="$2" out
	if ! out="$(echo "$manifest" | "$KUBECTL" create --dry-run=server -f - 2>&1)"; then
		fail "the validating webhook for $what is not reachable: $out"
	fi
	log "OK: validating webhook for $what"
}

"$KUBECTL" get crd catalogsources.operators.coreos.com >/dev/null 2>&1 ||
	fail "OLM is not installed in the cluster of the current kubeconfig context"
if [ -n "$PREFLIGHT" ] && [ -z "$BUNDLE_IMAGE" ]; then
	fail "PREFLIGHT is set, so BUNDLE_IMAGE is required"
fi
if "$KUBECTL" get namespace "$NAMESPACE" >/dev/null 2>&1; then
	fail "namespace $NAMESPACE already exists; remove it or set NAMESPACE"
fi

trap teardown EXIT

log "installing $PACKAGE from $CATALOG_IMAGE, channel $CHANNEL, namespace $NAMESPACE"
"$KUBECTL" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: ${NAMESPACE}
---
apiVersion: operators.coreos.com/v1alpha1
kind: CatalogSource
metadata:
  name: ${CATALOG_NAME}
  namespace: ${NAMESPACE}
spec:
  sourceType: grpc
  image: ${CATALOG_IMAGE}
  displayName: ${PACKAGE} validation
  grpcPodConfig:
    securityContextConfig: restricted
---
# The CSV supports only the AllNamespaces install mode: no targetNamespaces.
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: ${PACKAGE}
  namespace: ${NAMESPACE}
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: ${PACKAGE}
  namespace: ${NAMESPACE}
spec:
  name: ${PACKAGE}
  channel: ${CHANNEL}
  source: ${CATALOG_NAME}
  sourceNamespace: ${NAMESPACE}
  installPlanApproval: Automatic
EOF

wait_for_value "catalog ${CATALOG_NAME} to be READY" sh -c \
	"'$KUBECTL' get catalogsource '$CATALOG_NAME' -n '$NAMESPACE' -o jsonpath='{.status.connectionState.lastObservedState}' | grep -x READY" >/dev/null
log "OK: catalog is READY"

if ! csv="$(wait_for_value "the Subscription to resolve a CSV" \
	"$KUBECTL" get subscriptions.operators.coreos.com "$PACKAGE" -n "$NAMESPACE" -o jsonpath='{.status.installedCSV}')"; then
	"$KUBECTL" get subscriptions.operators.coreos.com "$PACKAGE" -n "$NAMESPACE" \
		-o jsonpath='{range .status.conditions[*]}{.type}{"="}{.status}{": "}{.message}{"\n"}{end}' >&2 || true
	# InstallPlans with no status mean that OLM cannot write the plan. The
	# catalog-operator log then shows the reason, for example
	# "etcdserver: request is too large".
	fail "no CSV was installed; see the Subscription conditions above and the OLM catalog-operator log"
fi
log "waiting for $csv to reach Succeeded"
if ! "$KUBECTL" wait --for=jsonpath='{.status.phase}'=Succeeded "clusterserviceversions.operators.coreos.com/$csv" \
	-n "$NAMESPACE" --timeout="${TIMEOUT}s" >/dev/null; then
	"$KUBECTL" get "clusterserviceversions.operators.coreos.com/$csv" -n "$NAMESPACE" \
		-o jsonpath='{.status.phase}{": "}{.status.message}{"\n"}' >&2 || true
	fail "$csv did not reach Succeeded"
fi
log "OK: $csv is Succeeded"

# OLM can roll out the Deployment again after the CSV is Succeeded, for
# example to add the webhook certificate. During the rollout, the webhook
# Service can have no ready endpoint.
for deployment in $("$KUBECTL" get "clusterserviceversions.operators.coreos.com/$csv" -n "$NAMESPACE" \
	-o jsonpath='{.spec.install.spec.deployments[*].name}'); do
	"$KUBECTL" rollout status "deployment/$deployment" -n "$NAMESPACE" --timeout="${TIMEOUT}s" >/dev/null ||
		fail "the rollout of deployment $deployment did not complete"
done

# Conversion: create the object in v1beta1, which the API server converts to
# the v2beta1 storage version, and read it back in both versions. The first
# call is retried for a short time, because the webhook server can start some
# seconds after the pod is ready.
conversion_manifest="$(
	cat <<EOF
apiVersion: gateway-operator.konghq.com/v1beta1
kind: GatewayConfiguration
metadata:
  name: ${CHECK_NAME}
  namespace: ${NAMESPACE}
spec: {}
EOF
)"
deadline=$((SECONDS + 60))
until out="$(echo "$conversion_manifest" | "$KUBECTL" apply -f - 2>&1)"; do
	[ "$SECONDS" -lt "$deadline" ] ||
		fail "creating a v1beta1 GatewayConfiguration failed; the conversion webhook is not reachable: $out"
	sleep 5
done
for version in v2beta1 v1beta1; do
	"$KUBECTL" get "gatewayconfigurations.${version}.gateway-operator.konghq.com" "$CHECK_NAME" -n "$NAMESPACE" >/dev/null ||
		fail "reading the GatewayConfiguration as $version failed; the conversion webhook is not reachable"
done
log "OK: conversion webhook"

check_webhook "configuration.konghq.com (KongPlugin)" "$(
	cat <<EOF
apiVersion: configuration.konghq.com/v1
kind: KongPlugin
metadata:
  name: ${CHECK_NAME}
  namespace: ${NAMESPACE}
plugin: correlation-id
EOF
)"
check_webhook "networking.k8s.io (Ingress)" "$(
	cat <<EOF
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: ${CHECK_NAME}
  namespace: ${NAMESPACE}
spec:
  defaultBackend:
    service:
      name: ${CHECK_NAME}
      port:
        number: 80
EOF
)"
check_webhook "credential Secrets (konghq.com/secret label)" "$(
	cat <<EOF
apiVersion: v1
kind: Secret
metadata:
  name: ${CHECK_NAME}
  namespace: ${NAMESPACE}
  labels:
    konghq.com/secret: "true"
    konghq.com/credential: key-auth
stringData:
  key: ${CHECK_NAME}
EOF
)"
if "$KUBECTL" get crd httproutes.gateway.networking.k8s.io >/dev/null 2>&1; then
	check_webhook "gateway.networking.k8s.io (HTTPRoute)" "$(
		cat <<EOF
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: ${CHECK_NAME}
  namespace: ${NAMESPACE}
spec: {}
EOF
	)"
else
	log "SKIP: Gateway API CRDs are not installed, the gateway.networking.k8s.io webhook is not checked"
fi

teardown
trap - EXIT

if [ -n "$PREFLIGHT" ]; then
	log "running preflight check operator; results go to $ARTIFACTS"
	mkdir -p "$ARTIFACTS"
	PFLT_INDEXIMAGE="$CATALOG_IMAGE" PFLT_CHANNEL="$CHANNEL" PFLT_ARTIFACTS="$ARTIFACTS" \
		"$PREFLIGHT" check operator "$BUNDLE_IMAGE"
fi

log "OK"
