#!/usr/bin/env bash
# Helpers of the on-prem Event Gateway e2e tests, run from a test directory:
# ../onprem-shared/onprem.sh <command> [args...]
#
# Required env:
#   NAMESPACE      Namespace of the data plane and of its OnPremEventGateway.
# Required env of roundtrip:
#   HEADER_KEY     Header the consume policy injects.
#   HEADER_VALUE   Its value.
set -euo pipefail

ns() { echo "${NAMESPACE:?NAMESPACE must be set}"; }
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# Every command prints one JSON object: see json_output.sh.
[ -n "${JSON_OUTPUT_INNER:-}" ] || exec bash "$SCRIPT_DIR/../../common/scripts/json_output.sh" "$0" "$@"
# shellcheck source=../../common/scripts/json_output_lib.sh
source "$SCRIPT_DIR/../../common/scripts/json_output_lib.sh"
CLIENT_CA_ANNOTATION=konghq.com/gw-admin-cp-client-ca
GWADMIN_NAMESPACE_LABEL=gateway-operator.konghq.com/gwadmin-namespace
GWADMIN_NAME_LABEL=gateway-operator.konghq.com/gwadmin-name

# kill_tree pid: kills the process and all its descendants. The process is
# stopped first, so it can't start new children while they are killed.
kill_tree() {
  local child
  kill -STOP "$1" 2>/dev/null || return 0
  for child in $(pgrep -P "$1"); do kill_tree "$child"; done
  kill -KILL "$1" 2>/dev/null || true
}

# bounded seconds command...: runs the command, killing it and its descendants
# after seconds. kubectl run -i can stay attached forever to a pod that already
# finished, and the timeout of a chainsaw script doesn't help: chainsaw kills the
# shell of the script, then waits for the processes left behind, which still
# hold its output. Killing only the command would leave behind the kubectl of a
# script.
bounded() {
  local seconds=$1 pid watchdog status=0
  shift
  "$@" &
  pid=$!
  (
    sleep "$seconds"
    echo "timed out after ${seconds}s: $*" >&2
    kill_tree "$pid"
  ) >/dev/null &
  watchdog=$!
  # Without the notice of the shell about the killed command, the timeout is the
  # last line of stderr.
  wait "$pid" 2>/dev/null || status=$?
  kill_tree "$watchdog"
  return "$status"
}

# fingerprint ca_file: prints the SHA-256 fingerprint of the certificate, in
# hex, as the GWAdmin compares it with the client CA annotation of the data
# planes.
fingerprint() { openssl x509 -in "$1" -outform der | openssl dgst -sha256 -r | cut -d' ' -f1; }

# dp_client_ca dp: prints the cp client CA the Pod template of the Deployment
# of the data plane records its client certificate comes from.
dp_client_ca() {
  kubectl get deployment -n "$(ns)" "$1" -o json | jq -r --arg a "$CLIENT_CA_ANNOTATION" '.spec.template.metadata.annotations[$a] // ""'
}

dp_client_ca_is() { [ "$(dp_client_ca "$1")" = "$2" ]; }

# dp_labelled dp: the Deployment of the data plane is labelled for a GWAdmin.
dp_labelled() {
  kubectl get deployment -n "$(ns)" "$1" -o json |
    jq -e --arg n "$GWADMIN_NAMESPACE_LABEL" --arg m "$GWADMIN_NAME_LABEL" '.metadata.labels | has($n) or has($m)' >/dev/null
}

dp_unlabelled() { ! dp_labelled "$1"; }

TRAFFIC_IMAGE=deviceinsight/kafkactl:v5.21.0

# traffic_log pod: prints the log of the traffic pod.
traffic_log() { kubectl logs -n "$(ns)" "$1" 2>/dev/null; }

# traffic_acked_at_least pod count: the traffic pod got count records
# acknowledged.
traffic_acked_at_least() { [ "$(traffic_log "$1" | grep -c '^ok ')" -ge "$2" ]; }

# traffic_stopped pod: the traffic pod stopped producing.
traffic_stopped() { traffic_log "$1" | grep -q '^stopped '; }

PROBE_IMAGE=alpine/k8s:1.33.4
OPERATOR_NAMESPACE=kong-system
OPERATOR_SELECTOR=app.kubernetes.io/name=kong-operator
# Records, on the Deployment of Kong Operator, its replicas before
# operator-stop, for operator-start.
OPERATOR_REPLICAS_ANNOTATION=chainsaw.konghq.com/replicas-before-stop

# gwadmin_replaced gwadmin_ns gwadmin old_pods...: none of the old gw-admin
# pods is left, and the Deployment has every replica Ready.
gwadmin_replaced() {
  local gw_ns=$1 gw=$2 d want ready
  shift 2
  for p in "$@"; do
    if kubectl get pod -n "$gw_ns" "$p" >/dev/null 2>&1; then return 1; fi
  done
  d=$(kubectl get deployment -n "$gw_ns" "$gw" -o json)
  want=$(printf '%s' "$d" | jq '.spec.replicas')
  ready=$(printf '%s' "$d" | jq '.status.readyReplicas // 0')
  [ "$ready" = "$want" ]
}

# no_operator_pod: no Kong Operator pod runs.
no_operator_pod() {
  [ -z "$(kubectl get pods -n "$OPERATOR_NAMESPACE" -l "$OPERATOR_SELECTOR" -o name)" ]
}

# pods_deleted ns pod...: none of the pods exists anymore.
pods_deleted() {
  local pod_ns=$1 p
  shift
  for p in "$@"; do
    if kubectl get pod -n "$pod_ns" "$p" >/dev/null 2>&1; then return 1; fi
  done
}

# accepted_config_stored gateway: Kong Operator stored the last configuration
# gw-admin accepted of the OnPremEventGateway, in its namespace.
accepted_config_stored() {
  kubectl get secrets -n "$OPERATOR_NAMESPACE" -l eventgateway.konghq.com/accepted-configuration=true -o json |
    jq -e --arg gateway "$(ns)/$1" 'any(.items[]; .metadata.annotations["eventgateway.konghq.com/onpremeventgateway"] == $gateway)' >/dev/null
}

# scale_operator deployment replicas: scales Kong Operator, trying again when
# the API server doesn't answer: other tests share it.
scale_operator() {
  local MAX_RETRIES=10 RETRY_DELAY=3 attempt
  for attempt in $(seq 1 "$MAX_RETRIES"); do
    if kubectl scale deployment -n "$OPERATOR_NAMESPACE" "$1" --replicas="$2" >/dev/null; then
      return 0
    fi
    echo "scaling Kong Operator to $2 failed, attempt $attempt of $MAX_RETRIES" >&2
    sleep "$RETRY_DELAY"
  done
  return 1
}

# keg_log_since dp since: prints the log of the data plane since the time.
keg_log_since() { kubectl logs -n "$(ns)" "deploy/$1" --since-time="$2" 2>/dev/null; }

# keg_dropped_since dp since: the data plane removed a listener or a virtual
# cluster since the time, as when a control plane serves it an empty
# configuration.
keg_dropped_since() { keg_log_since "$1" "$2" | grep -qE '"removing (listener|virtual cluster)"'; }

# cp_config_status cert_dir gateway: prints the HTTP status gw-admin answers
# the request of the configuration of the gateway with the client
# certificate in cert_dir (see save-dp-cert), through the cp Service of its
# GWAdmin, from a pod in the cluster, as keg 1.3.0 makes it: the signals of a
# node, which stream the configuration, so the request is cut short once answered.
# gw-admin answers 400 without the X-Node-Version header keg sends.
cp_config_status() {
  local gateway gw_ns gw uid bundle ca pod
  gateway=$(kubectl get onpremeventgateway -n "$(ns)" "$2" -o json)
  uid=$(printf '%s' "$gateway" | jq -r '.metadata.uid')
  gw=$(printf '%s' "$gateway" | jq -r '.spec.gwAdminRef.name')
  gw_ns=$(printf '%s' "$gateway" | jq -r --arg ns "$(ns)" '.spec.gwAdminRef.namespace // $ns')
  bundle=$(kubectl get gwadmin -n "$gw_ns" "$gw" -o json | jq -er '.status.tls.cpServerCABundleSecretName')
  ca=$(kubectl get secret -n "$gw_ns" "$bundle" -o json | jq -er '.data["ca.crt"]')
  pod="cp-probe-$(date +%s)-$RANDOM"
  # The status is read from the logs of the completed pod: kubectl run --rm -i
  # loses the output of a container that exits before it attaches, as one
  # answered 401 does. The probe exits 0, also when curl times out on a stream.
  kubectl run -n "$(ns)" "$pod" --image="$PROBE_IMAGE" --restart=Never \
    --env="CA=$ca" --env="CRT=$(base64 <"$1/tls.crt" | tr -d '\n')" --env="KEY=$(base64 <"$1/tls.key" | tr -d '\n')" \
    --env="URL=https://$gw-cp.$gw_ns.svc:8099/v1/data-planes/event-gateway/$uid/nodes" \
    --command -- sh -c 'echo "$CA" | base64 -d >/tmp/ca.crt; echo "$CRT" | base64 -d >/tmp/c.crt; echo "$KEY" | base64 -d >/tmp/c.key
      NODE=$(cat /proc/sys/kernel/random/uuid)
      curl -s -o /dev/null -w "%{http_code}" --max-time 5 --cacert /tmp/ca.crt --cert /tmp/c.crt --key /tmp/c.key \
        -H "X-Node-Id: $NODE" -H "X-Node-Version: 1.3.0" \
        "$URL/$NODE/signals?capabilities%5Bconfig_sync%5D%5Bversion%5D=v1&capabilities%5Bconfig_sync%5D%5Boffset%5D=INIT" || true' >/dev/null
  kubectl wait -n "$(ns)" "pod/$pod" --for=jsonpath='{.status.phase}'=Succeeded --timeout=60s >/dev/null &&
    kubectl logs -n "$(ns)" "$pod"
  kubectl delete pod -n "$(ns)" "$pod" --ignore-not-found --wait=false >/dev/null
}

# cp_config_status_is cert_dir gateway status: gw-admin answers status, or,
# for !status, anything else but a failure to answer.
cp_config_status_is() {
  local got
  got=$(cp_config_status "$1" "$2") || true
  case $3 in
  !*) [ -n "$got" ] && [ "$got" != 000 ] && [ "$got" != "${3#!}" ] && return 0 ;;
  *) [ "$got" = "$3" ] && return 0 ;;
  esac
  echo "gw-admin answers ${got:-nothing} for the configuration of $2, waiting for $3" >&2
  return 1
}

# operator_idle: the Kong Operator has reconciled at least once since it started
# the data planes and the gateways, and nothing of those is queued or running.
# Its first reconciles are all queued before its first worker starts. A kind
# without objects in the cluster gets no reconcile: only nothing queued or
# running counts for it, e.g. KegDataPlanes for a test without a data plane,
# running alone. Other tests running at once only delay this.
operator_idle() {
  local pod metrics controller resource objects
  pod=$(kubectl get pods -n kong-system -l app.kubernetes.io/name=kong-operator -o json |
    jq -er '[.items[] | select(.metadata.deletionTimestamp == null and .status.phase == "Running")][0].metadata.name')
  metrics=$(kubectl get --raw "/api/v1/namespaces/kong-system/pods/$pod:8080/proxy/metrics")
  for controller in kegdataplane onpremeventgateway; do
    resource="${controller}s.eventgateway.konghq.com"
    objects=$(kubectl get "$resource" -A -o name) || return 1
    objects=$(printf '%s' "$objects" | grep -c . || true)
    printf '%s\n' "$metrics" | awk -v label="controller=\"$controller\"" -v objects="$objects" '
      /^(workqueue_depth|controller_runtime_active_workers)\{/ && index($0, label) { busy += $NF }
      /^controller_runtime_reconcile_total\{/ && index($0, label) { done += $NF }
      END { exit !(busy == 0 && (done > 0 || objects == 0)) }' || return 1
  done
}

# operator_settled: operator_idle holds three times in a row, a second apart:
# what a reconcile changes takes a moment to queue the next one.
operator_settled() {
  operator_idle && sleep 1 && operator_idle && sleep 1 && operator_idle
}

# long_traffic_file pod file: prints the file of the long-lived traffic pod.
long_traffic_file() { kubectl exec -n "$(ns)" "$1" -- cat "$2" 2>/dev/null; }

long_traffic_running() { [ -n "$(long_traffic_file "$1" /tmp/produced)" ] && [ "$(long_traffic_file "$1" /tmp/produced)" -ge "$2" ]; }

long_traffic_stopped() { [ -n "$(long_traffic_file "$1" /tmp/producer.exit)" ]; }

# long_traffic_consumed pod count: the consumer of the pod read the records 1
# to count.
long_traffic_consumed() {
  local consumed n
  consumed=$(long_traffic_file "$1" /tmp/consumed)
  for n in $(seq 1 "$2"); do
    printf '%s\n' "$consumed" | grep -E "(^|[[:space:]#])seq-$n\$" | grep -q "${HEADER_KEY:?}:${HEADER_VALUE:?}" ||
      { echo "record seq-$n not consumed with the header yet" >&2; return 1; }
  done
}

# dp_certificates dp: prints the names of the EventGatewayDataPlaneCertificates
# the data plane controls.
dp_certificates() {
  kubectl get eventgatewaydataplanecertificates.configuration.konghq.com -n "$(ns)" -o json |
    jq -r --arg dp "$1" '.items[] | select(any(.metadata.ownerReferences[]?; .kind == "KegDataPlane" and .name == $dp)) | .metadata.name'
}

# dp_revoked dp: the data plane holds no certificate material the operator
# created: no EventGatewayDataPlaneCertificate, no Automatic client certificate
# Secret and no copy of a Manual one it controls.
dp_revoked() {
  local certs secrets
  certs=$(dp_certificates "$1")
  secrets=$(kubectl get secrets -n "$(ns)" -o json | jq -r --arg dp "$1" '.items[]
    | select(.metadata.labels["konghq.com/keg-dp-cert"] == "true" or .metadata.labels["gateway-operator.konghq.com/secret-copy"] == "manual-certificate")
    | select(any(.metadata.ownerReferences[]?; .kind == "KegDataPlane" and .name == $dp))
    | .metadata.name')
  [ -z "$certs" ] && [ -z "$secrets" ] || { echo "$1 still holds certificates [$certs] and Secrets [$secrets]" >&2; return 1; }
}

# dp_cert_mounted dp: the Secret of the client certificate the Deployment of
# the data plane mounts exists, e.g. once a revoked data plane got a new one.
dp_cert_mounted() {
  local secret
  secret=$(kubectl get deployment -n "$(ns)" "$1" -o json | jq -er '.spec.template.spec.volumes[] | select(.name == "konnect-cert") | .secret.secretName') &&
    kubectl get secret -n "$(ns)" "$secret" >/dev/null 2>&1
}

# dp_cert_fingerprint dp: prints the fingerprint of the client certificate of the
# Secret the Deployment of the data plane mounts.
dp_cert_fingerprint() {
  local secret
  secret=$(kubectl get deployment -n "$(ns)" "$1" -o json | jq -er '.spec.template.spec.volumes[] | select(.name == "konnect-cert") | .secret.secretName')
  kubectl get secret -n "$(ns)" "$secret" -o json | jq -er '.data["tls.crt"] | @base64d' | openssl x509 -outform der | openssl dgst -sha256 -r | cut -d' ' -f1
}

dp_cert_is() { [ "$(dp_cert_fingerprint "$1")" = "$2" ]; }

# manual_copies_are dp secret cert_dir...: the data plane has one
# EventGatewayDataPlaneCertificate for each certificate of the cert_dirs, each
# registered from a Secret of its own: a copy of the certificate of the Manual
# Secret, with its key, marked as such, and controlled by the data plane.
manual_copies_are() {
  local dp=$1 secret=$2 cert copy got='' want=''
  shift 2
  for dir in "$@"; do want+="$(fingerprint "$dir/tls.crt")"$'\n'; done
  for cert in $(dp_certificates "$dp"); do
    ref=$(kubectl get eventgatewaydataplanecertificates.configuration.konghq.com -n "$(ns)" "$cert" -o json | jq -r '.spec.apiSpec.certificate.secretRef.name // ""')
    [ "$ref" = "$cert" ] || { echo "the certificate $cert is registered from the Secret '$ref', not from its copy" >&2; return 1; }
    copy=$(kubectl get secret -n "$(ns)" "$ref" -o json) || { echo "the copy $ref doesn't exist" >&2; return 1; }
    printf '%s' "$copy" | jq -e --arg dp "$dp" --arg from "$(ns)/$secret" '
      .metadata.labels["gateway-operator.konghq.com/secret-copy"] == "manual-certificate"
      and .metadata.annotations["gateway-operator.konghq.com/copied-from"] == $from
      and (.data | has("tls.crt") and has("tls.key"))
      and any(.metadata.ownerReferences[]?; .kind == "KegDataPlane" and .name == $dp and .controller == true)' >/dev/null ||
      { echo "the copy $ref isn't marked as a copy of $secret, lacks the certificate or the key, or isn't controlled by $dp" >&2; return 1; }
    got+="$(printf '%s' "$copy" | jq -er '.data["tls.crt"] | @base64d' | openssl x509 -outform der | openssl dgst -sha256 -r | cut -d' ' -f1)"$'\n'
  done
  [ "$(printf '%s' "$got" | sort)" = "$(printf '%s' "$want" | sort)" ] ||
    { echo "the certificates of $dp are registered from copies of [$got], not of [$want]" >&2; return 1; }
}

# gwadmin_entities gateway: prints the entities gw-admin serves for the gateway,
# read from its API from a pod in the cluster, as Kong Operator reads them: under
# the name of the API Service, with the operator client certificate.
gwadmin_entities() { gwadmin_api GET "$1"; }

# gwadmin_api method gateway [body]: sends the request to the entities of the
# gateway on gw-admin, through its Service, as Kong Operator does, and prints
# the response.
gwadmin_api() {
  local gateway uid gw gw_ns gwadmin svc port bundle ca client
  gateway=$(kubectl get onpremeventgateway -n "$(ns)" "$2" -o json)
  uid=$(printf '%s' "$gateway" | jq -er '.metadata.uid')
  gw=$(gwadmin_ref_name "$gateway")
  gw_ns=$(gwadmin_ref_namespace "$gateway")
  gwadmin=$(kubectl get gwadmin -n "$gw_ns" "$gw" -o json)
  svc=$(printf '%s' "$gwadmin" | jq -er '.status.api.serviceName')
  port=$(printf '%s' "$gwadmin" | jq -er '.status.api.port')
  bundle=$(printf '%s' "$gwadmin" | jq -er '.status.tls.apiCABundleSecretName')
  ca=$(kubectl get secret -n "$gw_ns" "$bundle" -o json | jq -er '.data["ca.crt"]')
  client=$(kubectl get secret -n "$OPERATOR_NAMESPACE" "gwadmin-$(printf '%s' "$gwadmin" | jq -er '.metadata.uid')-operator-client-tls" -o json)
  # The TLS material and the body go through stdin, not the environment: the
  # pod spec would show the operator client key.
  printf '%s\n%s\n%s\n%s\n' "$ca" "$(printf '%s' "$client" | jq -er '.data["tls.crt"]')" "$(printf '%s' "$client" | jq -er '.data["tls.key"]')" "$(printf '%s' "${3:-}" | base64 | tr -d '\n')" |
    bounded 60 env kubectl run -n "$(ns)" "gwadmin-api-$(date +%s)-$RANDOM" --image="$PROBE_IMAGE" --rm -i --restart=Never --quiet \
      --env="URL=https://$svc.$gw_ns.svc:$port/v1/event-gateways/$uid/entities" --env="METHOD=$1" \
      --command -- sh -c 'read -r CA; read -r CRT; read -r KEY; read -r BODY
        echo "$CA" | base64 -d >/tmp/ca.crt; echo "$CRT" | base64 -d >/tmp/c.crt; echo "$KEY" | base64 -d >/tmp/c.key
        if [ "$METHOD" = GET ]; then
          curl -sS --fail-with-body --max-time 20 --cacert /tmp/ca.crt --cert /tmp/c.crt --key /tmp/c.key "$URL"
        else
          echo "$BODY" | base64 -d >/tmp/body.json
          curl -sS --fail-with-body --max-time 20 --cacert /tmp/ca.crt --cert /tmp/c.crt --key /tmp/c.key -X "$METHOD" \
            -H "Content-Type: application/json" --data-binary @/tmp/body.json "$URL"
        fi' 2>/dev/null
}

# gwadmin_pods gateway: the names of the gw-admin pods of the GWAdmin of the
# gateway, not being deleted.
gwadmin_pods() {
  local gateway gw gw_ns sel
  gateway=$(kubectl get onpremeventgateway -n "$(ns)" "$1" -o json)
  gw=$(printf '%s' "$gateway" | jq -er '.spec.gwAdminRef.name')
  gw_ns=$(printf '%s' "$gateway" | jq -r --arg ns "$(ns)" '.spec.gwAdminRef.namespace // $ns')
  sel=$(kubectl get deployment -n "$gw_ns" "$gw" -o json | jq -r '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")')
  kubectl get pods -n "$gw_ns" -l "$sel" -o json | jq -r '.items[] | select(.metadata.deletionTimestamp == null) | .metadata.name'
}

# gwadmin_entities_match gateway filter: the jq filter holds on the entities
# gw-admin serves for the gateway. kubectl run can print the output of the pod
# twice: only the first document counts.
gwadmin_entities_match() {
  local got
  got=$(gwadmin_entities "$1") || { echo "gw-admin can't be read for $1" >&2; return 1; }
  printf '%s' "$got" | jq -se ".[0] | $2" >/dev/null || { echo "gw-admin serves $(printf '%s' "$got" | jq -sc '.[0].entities | map_values(length)'), not matching: $2" >&2; return 1; }
}

# gwadmin_ref_name gateway_json, gwadmin_ref_namespace gateway_json: print the
# name and the namespace of the GWAdmin of the gateway given as JSON.
gwadmin_ref_name() { printf '%s' "$1" | jq -er '.spec.gwAdminRef.name'; }
gwadmin_ref_namespace() { printf '%s' "$1" | jq -r --arg ns "$(ns)" '.spec.gwAdminRef.namespace // $ns'; }

# deployment_selector namespace name: prints the label selector of the pods of
# the Deployment.
deployment_selector() {
  kubectl get deployment -n "$1" "$2" -o json | jq -r '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")'
}

# gwadmin_pod_ips gateway: prints the addresses of the gw-admin pods of the
# GWAdmin of the gateway that aren't terminating, on one line.
gwadmin_pod_ips() {
  local gateway gw gw_ns sel
  gateway=$(kubectl get onpremeventgateway -n "$(ns)" "$1" -o json)
  gw=$(gwadmin_ref_name "$gateway")
  gw_ns=$(gwadmin_ref_namespace "$gateway")
  sel=$(deployment_selector "$gw_ns" "$gw")
  kubectl get pods -n "$gw_ns" -l "$sel" -o json |
    jq -er '[.items[] | select(.metadata.deletionTimestamp == null) | .status.podIP // empty] | if length == 0 then error("no gw-admin pod") else join(" ") end'
}

# gwadmin_every_pod_matches gateway filter: the jq filter holds on the entities
# each gw-admin pod serves for the gateway, read from each pod, not from any
# of them as gwadmin_entities_match does. $revision is the revision the
# gateway records.
gwadmin_every_pod_matches() {
  local ips revision out
  ips=$(gwadmin_pod_ips "$1") || return 1
  revision=$(kubectl get onpremeventgateway -n "$(ns)" "$1" -o jsonpath='{.status.configRevision}')
  out=$(gwadmin_run "$1" "$GWADMIN_EVERY_POD" "POD_IPS=$ips" "FILTER=$2" "REVISION=${revision:-0}") || { echo "$out" >&2; return 1; }
}

# stored_config_secret gateway: prints the name of the Secret Kong Operator
# stores the last configuration gw-admin accepted of the gateway in.
stored_config_secret() {
  echo "onpremeventgateway-config-$(kubectl get onpremeventgateway -n "$(ns)" "$1" -o jsonpath='{.metadata.uid}')"
}

# revision_raised gateway: Kong Operator told it set the revision of the
# gateway above a newer one a gw-admin pod held, and every gw-admin pod holds
# the revision the gateway records since.
revision_raised() {
  kubectl get events -n "$(ns)" --field-selector "reason=ConfigRevisionRaised,involvedObject.name=$1" -o json | jq -e '.items | length > 0' >/dev/null ||
    { echo "no ConfigRevisionRaised event of $1" >&2; return 1; }
  gwadmin_every_pod_matches "$1" '.config_version.data_version == $revision'
}

# replace_gwadmin_pods_operator_stopped gwadmin_ns gwadmin dp timeout one|all [gateway]:
# with Kong Operator stopped, deletes one, or every, gw-admin pod of the
# GWAdmin, and the configuration stored of the gateway when one is given, then
# starts Kong Operator again and waits for the replacements to be Ready. Fails
# if the data plane dp removed a listener or a virtual cluster by then.
replace_gwadmin_pods_operator_stopped() {
  local op replicas sel pods=() p since secret
  op=$(kubectl get deployment -n "$OPERATOR_NAMESPACE" -l "$OPERATOR_SELECTOR" -o jsonpath='{.items[0].metadata.name}')
  replicas=$(kubectl get deployment -n "$OPERATOR_NAMESPACE" "$op" -o jsonpath='{.spec.replicas}')
  # One left stopped, e.g. by a run that was killed, is started all the same.
  [ "$replicas" -gt 0 ] || replicas=1
  # Kong Operator runs again whatever happens: other tests share it.
  # shellcheck disable=SC2064 # expanded now: the variables are local
  trap "scale_operator '$op' '$replicas'" EXIT
  scale_operator "$op" 0
  until_true "$4" "no Kong Operator pod runs" no_operator_pod
  if [ -n "${6:-}" ]; then
    secret=$(stored_config_secret "$6")
    kubectl delete secret -n "$OPERATOR_NAMESPACE" "$secret" >/dev/null
  fi
  sel=$(deployment_selector "$1" "$2")
  while IFS= read -r p; do pods+=("$p"); done < <(kubectl get pods -n "$1" -l "$sel" -o json | jq -r '.items[] | select(.metadata.deletionTimestamp == null) | .metadata.name')
  [ "${#pods[@]}" -gt 0 ] || { echo "no gw-admin pod" >&2; return 1; }
  [ "$5" = all ] || pods=("${pods[0]}")
  kubectl delete pod -n "$1" "${pods[@]}" --wait=false >/dev/null
  until_true "$4" "the gw-admin pods ${pods[*]} are gone" pods_deleted "$1" "${pods[@]}"
  since=$(date -u +%FT%TZ)
  scale_operator "$op" "$replicas"
  trap - EXIT
  until_true "$4" "the gw-admin pods ${pods[*]} are replaced by Ready ones" gwadmin_replaced "$1" "$2" "${pods[@]}"
  if keg_dropped_since "$3" "$since"; then
    echo "the data plane $3 dropped the configuration it ran: $(keg_log_since "$3" "$since" | grep -E '"removing (listener|virtual cluster)"' | head -2)" >&2
    return 1
  fi
  REPLACED_PODS="${pods[*]}"
}

# gwadmin_run gateway script [NAME=value...]: runs the sh script in a pod in the
# cluster, with curl set up to call the API of gw-admin as Kong Operator does
# (see gwadmin_entities): api METHOD PATH [BODY_FILE] calls the path under the
# gateway, writes the answer to /tmp/out and prints its HTTP status. The
# script gets the variables given, and jq.
gwadmin_run() {
  local name=$1 gateway uid gw gw_ns gwadmin svc port bundle ca client script e envs=()
  gateway=$(kubectl get onpremeventgateway -n "$(ns)" "$name" -o json)
  script=$2
  shift 2
  for e in "$@"; do envs+=("--env=$e"); done
  uid=$(printf '%s' "$gateway" | jq -er '.metadata.uid')
  gw=$(gwadmin_ref_name "$gateway")
  gw_ns=$(gwadmin_ref_namespace "$gateway")
  gwadmin=$(kubectl get gwadmin -n "$gw_ns" "$gw" -o json)
  svc=$(printf '%s' "$gwadmin" | jq -er '.status.api.serviceName')
  port=$(printf '%s' "$gwadmin" | jq -er '.status.api.port')
  bundle=$(printf '%s' "$gwadmin" | jq -er '.status.tls.apiCABundleSecretName')
  ca=$(kubectl get secret -n "$gw_ns" "$bundle" -o json | jq -er '.data["ca.crt"]')
  client=$(kubectl get secret -n "$OPERATOR_NAMESPACE" "gwadmin-$(printf '%s' "$gwadmin" | jq -er '.metadata.uid')-operator-client-tls" -o json)
  printf '%s\n%s\n%s\n' "$ca" "$(printf '%s' "$client" | jq -er '.data["tls.crt"]')" "$(printf '%s' "$client" | jq -er '.data["tls.key"]')" |
    bounded 120 env kubectl run -n "$(ns)" "gwadmin-run-$(date +%s)-$RANDOM" --image="$PROBE_IMAGE" --rm -i --restart=Never --quiet \
      --env="BASE=https://$svc.$gw_ns.svc:$port/v1/event-gateways/$uid" \
      --env="API_HOST=$svc.$gw_ns.svc:$port" --env="GATEWAY_NAME=$name" --env="GATEWAY_CREATED=$(printf '%s' "$gateway" | jq -er '.metadata.creationTimestamp')" ${envs[@]+"${envs[@]}"} \
      --command -- sh -c 'set -eu
        read -r CA; read -r CRT; read -r KEY
        echo "$CA" | base64 -d >/tmp/ca.crt; echo "$CRT" | base64 -d >/tmp/c.crt; echo "$KEY" | base64 -d >/tmp/c.key
        api() {
          if [ -n "${3:-}" ]; then set -- "$1" "$2" -H "Content-Type: application/json" --data-binary "@$3"; fi
          m=$1 path=$2; shift 2
          # $RESOLVE, a pod address, calls that pod rather than any of them.
          if [ -n "${RESOLVE:-}" ]; then set -- "$@" --resolve "$API_HOST:$RESOLVE"; fi
          curl -sS --max-time 20 --cacert /tmp/ca.crt --cert /tmp/c.crt --key /tmp/c.key -o /tmp/out -w "%{http_code}" -X "$m" "$@" "$BASE$path"
        }
        # sendable FILE: the entities as gw-admin returns them, without what it
        # only returns: the fields unset, and the empty condition and
        # description of a policy.
        sendable() { jq "walk(if type == \"object\" then with_entries(select(.value != null and ((.key != \"condition\" and .key != \"description\") or .value != \"\"))) else . end)" "$1"; }
        '"$script" 2>&1
}

# The scripts of gwadmin_run.
#
# GWADMIN_REFUSES_OLDER: sends gw-admin the entities it holds of the gateway at
# the revision before theirs. It prints the revision held once it refused it,
# naming the revision, and still holds the one it held.
# shellcheck disable=SC2016 # expanded in the pod
GWADMIN_REFUSES_OLDER='
  [ "$(api GET /entities)" = 200 ] || { echo "the entities of the gateway cannot be read: $(cat /tmp/out)"; exit 1; }
  held=$(jq -er .config_version.data_version /tmp/out)
  sendable /tmp/out | jq ".config_version.data_version = $held - 1" >/tmp/older.json
  code=$(api PUT /entities /tmp/older.json)
  [ "$code" = 400 ] || { echo "gw-admin answers $code, not 400, to revision $((held - 1)) while it holds $held: $(cat /tmp/out)"; exit 1; }
  jq -e "any(.invalid_parameters[]?; .field == \"config_version.data_version\")" /tmp/out >/dev/null ||
    { echo "gw-admin refuses revision $((held - 1)) for another reason than its revision: $(cat /tmp/out)"; exit 1; }
  [ "$(api GET /entities)" = 200 ] && [ "$(jq -er .config_version.data_version /tmp/out)" = "$held" ] ||
    { echo "gw-admin no longer holds revision $held: $(cat /tmp/out)"; exit 1; }
  echo "$held"'
# GWADMIN_SERVE_REVISION: makes gw-admin hold the entities it holds of the
# gateway at their revision plus $DELTA, with $VALUE as the value of the
# header its consume policies set. For an older revision, which gw-admin
# refuses over the one it holds, it is first made to forget the gateway, as a
# gw-admin pod restarted has, then given it again with its data plane
# certificates. It prints the revision held then.
# shellcheck disable=SC2016 # expanded in the pod
GWADMIN_SERVE_REVISION='
  [ "$(api GET /entities)" = 200 ] || { echo "the entities of the gateway cannot be read: $(cat /tmp/out)"; exit 1; }
  held=$(jq -er .config_version.data_version /tmp/out)
  sendable /tmp/out | jq --arg v "$VALUE" ".config_version.data_version = $held + $DELTA |
    (.entities.virtual_clusters[].consume_policies[]?.config.actions[]? | select(.op == \"set\") | .value) = \$v" >/tmp/entities.json
  if [ "$DELTA" -lt 0 ]; then
    [ "$(api GET /data-plane-certificates)" = 200 ] || { echo "the data plane certificates cannot be read: $(cat /tmp/out)"; exit 1; }
    cp /tmp/out /tmp/certs.json
    code=$(api DELETE ""); [ "$code" = 204 ] || { echo "gw-admin answers $code to the deletion of the gateway: $(cat /tmp/out)"; exit 1; }
    jq -n --arg n "$GATEWAY_NAME" --arg c "$GATEWAY_CREATED" "{name: \$n, created_at: \$c}" >/tmp/gateway.json
    code=$(api PUT "" /tmp/gateway.json); [ "$code" = 200 ] || { echo "gw-admin answers $code to the gateway: $(cat /tmp/out)"; exit 1; }
    for id in $(jq -r ".data[].id" /tmp/certs.json); do
      jq --arg i "$id" ".data[] | select(.id == \$i) | del(.id) | with_entries(select(.value != null))" /tmp/certs.json >/tmp/cert.json
      code=$(api PUT "/data-plane-certificates/$id" /tmp/cert.json)
      [ "$code" = 200 ] || { echo "gw-admin answers $code to the data plane certificate $id: $(cat /tmp/out)"; exit 1; }
    done
  fi
  code=$(api PUT /entities /tmp/entities.json)
  [ "$code" = 200 ] || { echo "gw-admin answers $code to revision $((held + DELTA)) while it holds $held: $(cat /tmp/out)"; exit 1; }
  echo "$((held + DELTA))"'

# GWADMIN_EVERY_POD: checks the jq filter $FILTER holds on the entities each
# gw-admin pod of $POD_IPS serves for the gateway, with $revision bound to
# $REVISION.
# shellcheck disable=SC2016 # expanded in the pod
GWADMIN_EVERY_POD='
  for ip in $POD_IPS; do
    RESOLVE=$ip
    code=$(api GET /entities)
    [ "$code" = 200 ] || { echo "the gw-admin pod $ip answers $code: $(cat /tmp/out)"; exit 1; }
    jq -e --argjson revision "$REVISION" "$FILTER" /tmp/out >/dev/null ||
      { echo "the gw-admin pod $ip serves $(jq -c "{revision: .config_version.data_version, entities: (.entities | map_values(length))}" /tmp/out), not matching: $FILTER"; exit 1; }
  done
  echo ok'

# kafka_headers topic: the records of the topic as Kafka holds them, encrypted,
# with their headers, read straight from Kafka, not through a data plane.
kafka_headers() {
  local inner='cat >/tmp/k.yml <<EOF
contexts:
  kafka:
    brokers: ["$KAFKA_DIRECT"]
EOF
kafkactl -C /tmp/k.yml --context kafka consume "$KAFKA_TOPIC" --from-beginning --exit --print-headers'
  bounded 120 env kubectl run -n "$(ns)" "kafka-headers-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="KAFKA_DIRECT=kafka-bootstrap.kafka-shared.svc:9092" --env="KAFKA_TOPIC=$(ns)_$1" \
    --command -- sh -c "$inner"
}

# record_key_id topic: the id of the static key the first record of the topic
# names, in its kong/enc header.
record_key_id() {
  local records id
  records=$(kafka_headers "$1") || return 1
  id=$(grep -m 1 -aoE 'static://[0-9a-f-]{36}' <<<"$records" || true)
  [ -n "$id" ] || { echo "the records of $1 name no static key: $records" >&2; return 1; }
  # -o prints every match of the first matching line: the first counts.
  id=${id%%$'\n'*}
  echo "${id#static://}"
}

# save_record_key_id topic file: saves to the file the id of the static key
# the first record of the topic names. Retried with until_true: kafka_headers
# can come back empty although the topic holds records.
save_record_key_id() {
  local id
  id=$(record_key_id "$1") || return 1
  mkdir -p "$(dirname "$2")"
  echo "$id" >"$2"
}

# record_names_key topic id: the records of the topic in Kafka name the static
# key by the id, in their kong/enc header. Retried with until_true, as
# save_record_key_id.
record_names_key() {
  local records
  records=$(kafka_headers "$1") || return 1
  grep -aqF "static://$2" <<<"$records" || { echo "the records of $1 do not name the key $2: $records" >&2; return 1; }
}

# saved_id file: the id saved in the file, failing when the file holds none.
saved_id() {
  local id
  id=$(cat "$1" 2>/dev/null) || { echo "no id saved in $1" >&2; return 1; }
  [[ "$id" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] || { echo "$1 holds no id: $id" >&2; return 1; }
  echo "$id"
}

# record_refused dp topic error: consuming the topic through the data plane
# fails with the error, e.g. as the data plane can't decrypt a record.
record_refused() {
  local got inner='cat >/tmp/k.yml <<EOF
contexts:
  keg:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
EOF
kafkactl -C /tmp/k.yml --context keg consume "$TOPIC" --from-beginning --exit 2>&1 || true'
  got=$(bounded 60 env kubectl run -n "$(ns)" "record-refused-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="TOPIC=$2" \
    --command -- sh -c "$inner") || return 1
  grep -qF "$3" <<<"$got" || { echo "consuming $2 doesn't fail with \"$3\", the data plane answers: $got" >&2; return 1; }
}

cmd=$1
shift
case $cmd in
bounded) # seconds command...: runs the command, killing it and its descendants after seconds, and reports its output
  output=$(bounded "$@") || { status=$?; printf '%s\n' "$output"; exit "$status"; }
  result output "$output"
  ;;
wait-dp-cert) # dp cert_dir timeout: waits for the Deployment of the data plane to mount the client certificate of cert_dir
  want=$(fingerprint "$2/tls.crt")
  until_true "$3" "$1 mounts the certificate of $2" dp_cert_is "$1" "$want"
  until_result data_plane "$1" certificate "$want"
  ;;
assert-dp-cert) # dp cert_dir: the Deployment of the data plane mounts the client certificate of cert_dir right now
  want=$(fingerprint "$2/tls.crt")
  got=$(dp_cert_fingerprint "$1")
  [ "$got" = "$want" ] || { echo "$1 mounts the certificate $got, not the one of $2 ($want)" >&2; exit 1; }
  result data_plane "$1" certificate "$got"
  ;;
replace-dp-pods) # dp timeout: deletes the pods of the data plane, as a restart or a drain does, and waits for new ones to be Ready, which takes the configuration of gw-admin
  selector=$(kubectl get deployment -n "$(ns)" "$1" -o json | jq -er '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")')
  old=$(kubectl get pods -n "$(ns)" -l "$selector" -o json | jq -r '.items[].metadata.name' | tr '\n' ' ')
  kubectl delete pods -n "$(ns)" -l "$selector" --wait=false >/dev/null
  # shellcheck disable=SC2086 # one word per pod name
  until_true "$2" "the pods of $1 are replaced and Ready" gwadmin_replaced "$(ns)" "$1" $old
  until_result data_plane "$1" replaced_pods "$old"
  ;;
wait-manual-copies) # dp secret timeout cert_dir...: waits for the data plane to register exactly the certificates of the cert_dirs, each from its copy of the Manual Secret (see manual_copies_are)
  dp=$1 secret=$2 timeout=$3
  shift 3
  until_true "$timeout" "$dp registers exactly the certificates of $*, from copies of $secret" manual_copies_are "$dp" "$secret" "$@"
  until_result data_plane "$dp" secret "$secret" certificates "$#"
  ;;
gen-intermediate-ca) # root_dir common-name dir: writes to dir/tls.key the key of an intermediate CA signed by the CA in root_dir, and to dir/tls.crt the chain: the intermediate, then the root
  mkdir -p "$3"
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$2" \
    -keyout "$3/tls.key" -out "$3/tls.csr" 2>/dev/null
  openssl x509 -req -in "$3/tls.csr" -CA "$1/tls.crt" -CAkey "$1/tls.key" -CAcreateserial -days 30 \
    -extfile <(printf 'basicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\n') \
    -out "$3/intermediate.crt" 2>/dev/null
  cat "$3/intermediate.crt" "$1/tls.crt" >"$3/tls.crt"
  result chain_file "$3/tls.crt" key_file "$3/tls.key"
  ;;
assert-cert-issuer) # cert_dir common-name: the certificate in cert_dir is signed by the certificate authority of that common name
  issuer=$(openssl x509 -in "$1/tls.crt" -noout -issuer -nameopt multiline | sed -n 's/^ *commonName *= //p')
  [ "$issuer" = "$2" ] || { echo "the certificate of $1 is issued by '$issuer', not by '$2'" >&2; exit 1; }
  result cert_file "$1/tls.crt" issuer "$issuer"
  ;;
gwadmin-replace-pods) # gwadmin_ns gwadmin one|all timeout: deletes one, or every, gw-admin pod of the GWAdmin, and waits for their replacements to be Ready, which takes Kong Operator provisioning them, as gw-admin keeps nothing across a restart
  sel=$(kubectl get deployment -n "$1" "$2" -o json | jq -r '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")')
  pods=()
  while IFS= read -r p; do pods+=("$p"); done < <(kubectl get pods -n "$1" -l "$sel" -o json | jq -r '.items[] | select(.metadata.deletionTimestamp == null) | .metadata.name')
  [ "${#pods[@]}" -gt 0 ] || { echo "no gw-admin pod" >&2; exit 1; }
  [ "$3" = all ] || pods=("${pods[0]}")
  kubectl delete pod -n "$1" "${pods[@]}" --wait=false >/dev/null
  until_true "$4" "the gw-admin pods ${pods[*]} are replaced by Ready ones" gwadmin_replaced "$1" "$2" "${pods[@]}"
  until_result gwadmin "$2" replaced_pods "${pods[*]}"
  ;;
gwadmin-replace-pods-operator-stopped) # gwadmin_ns gwadmin dp timeout: with Kong Operator stopped, so that it remembers nothing of the gateways of the GWAdmin, deletes every gw-admin pod of the GWAdmin, then starts Kong Operator again and waits for the replacements to be Ready, which takes every gateway they wait for, given whole from what Kong Operator stored. Fails if the data plane dp removed a listener or a virtual cluster by then; what the new pods serve is for the caller to check (see wait-gwadmin-entities)
  replace_gwadmin_pods_operator_stopped "$1" "$2" "$3" "$4" all
  until_result gwadmin "$2" replaced_pods "$REPLACED_PODS" data_plane "$3"
  ;;
gwadmin-replace-pod-nothing-stored) # gwadmin_ns gwadmin dp gateway timeout: with Kong Operator stopped, deletes the configuration stored of the gateway and one gw-admin pod of the GWAdmin, then starts Kong Operator again and waits for the replacement to be Ready: the last configuration gw-admin accepted is then only held by the gw-admin pods left. Fails if the data plane dp removed a listener or a virtual cluster by then; what the pods serve is for the caller to check (see wait-gwadmin-pods-entities)
  replace_gwadmin_pods_operator_stopped "$1" "$2" "$3" "$5" one "$4"
  until_result gwadmin "$2" replaced_pods "$REPLACED_PODS" data_plane "$3" gateway "$4"
  ;;
delete-accepted-config) # gateway: deletes the Secret Kong Operator stores the last configuration gw-admin accepted of the gateway in, which it writes again (see wait-accepted-config)
  secret=$(stored_config_secret "$1")
  kubectl delete secret -n "$OPERATOR_NAMESPACE" "$secret" >/dev/null
  result gateway "$1" deleted_secret "$secret"
  ;;
wait-gwadmin-pods-entities) # gateway timeout filter: waits for the jq filter to hold on what each gw-admin pod serves for the gateway, with $revision the revision the gateway records, e.g. .config_version.data_version == $revision
  until_true "$2" "every gw-admin pod serves for $1: $3" gwadmin_every_pod_matches "$1" "$3"
  until_result gateway "$1"
  ;;
wait-revision-raised) # gateway timeout: waits for Kong Operator to tell it set the revision of the gateway above a newer one a gw-admin pod held, and for every gw-admin pod to hold the revision the gateway records
  until_true "$2" "the revision of $1 is raised above the one gw-admin held, and every gw-admin pod holds it" revision_raised "$1"
  until_result gateway "$1" revision "$(kubectl get onpremeventgateway -n "$(ns)" "$1" -o jsonpath='{.status.configRevision}')"
  ;;
gwadmin-refuses-older) # gateway: gw-admin refuses the entities it holds of the gateway at an older revision than theirs, and keeps the ones it holds
  revision=$(gwadmin_run "$1" "$GWADMIN_REFUSES_OLDER") || { echo "$revision" >&2; exit 1; }
  result gateway "$1" held_revision "$(printf '%s' "$revision" | head -n1)"
  ;;
gwadmin-serve-revision) # gateway delta value: makes gw-admin hold the entities of the gateway at their revision plus delta, with value as the header its consume policies set; for an older revision, as a gw-admin pod restarted and given it does (see GWADMIN_SERVE_REVISION)
  revision=$(gwadmin_run "$1" "$GWADMIN_SERVE_REVISION" "DELTA=$2" "VALUE=$3") || { echo "$revision" >&2; exit 1; }
  result gateway "$1" held_revision "$(printf '%s' "$revision" | head -n1)" header_value "$3"
  ;;
keg-keeps-revision) # dp gateway value seconds: makes gw-admin serve the gateway an older revision than the one the data plane runs, with value as the header its consume policies set (see gwadmin-serve-revision), and checks the data plane removed no listener or virtual cluster seconds later, with gw-admin still holding the older revision. What the data plane runs then is for the caller to check (see roundtrip)
  since=$(date -u +%FT%TZ)
  revision=$(gwadmin_run "$2" "$GWADMIN_SERVE_REVISION" DELTA=-1 "VALUE=$3") || { echo "$revision" >&2; exit 1; }
  revision=$(printf '%s' "$revision" | head -n1)
  sleep "$4"
  if keg_dropped_since "$1" "$since"; then
    echo "the data plane $1 dropped the configuration it ran: $(keg_log_since "$1" "$since" | grep -E '"removing (listener|virtual cluster)"' | head -2)" >&2
    exit 1
  fi
  gwadmin_entities_match "$2" ".config_version.data_version == $revision" ||
    { echo "gw-admin no longer holds revision $revision of $2: the data plane wasn't served it for ${4}s" >&2; exit 1; }
  result data_plane "$1" gateway "$2" older_revision "$revision"
  ;;
wait-accepted-config) # gateway timeout: waits for Kong Operator to store the last configuration gw-admin accepted of the gateway, which the gateway is kept on while it can't be pushed
  until_true "$2" "the configuration gw-admin accepted of $1 is stored" accepted_config_stored "$1"
  until_result gateway "$1" accepted_configuration stored
  ;;
save-dp-cert) # dp dir: saves the client certificate the Deployment of the data plane mounts to dir/tls.crt and dir/tls.key, and the keg version it runs, which keg sends along, to dir/version
  d=$(kubectl get deployment -n "$(ns)" "$1" -o json)
  secret=$(printf '%s' "$d" | jq -er '.spec.template.spec.volumes[] | select(.name == "konnect-cert") | .secret.secretName')
  mkdir -p "$2"
  kubectl get secret -n "$(ns)" "$secret" -o json | jq -er '.data["tls.crt"] | @base64d' >"$2/tls.crt"
  kubectl get secret -n "$(ns)" "$secret" -o json | jq -er '.data["tls.key"] | @base64d' >"$2/tls.key"
  printf '%s' "$d" | jq -er '.spec.template.spec.containers[] | select(.name == "keg") | .image | split(":") | last' >"$2/version"
  result cert_file "$2/tls.crt" key_file "$2/tls.key" keg_version "$(cat "$2/version")"
  ;;
expect-cp-config) # cert_dir gateway status timeout: waits for gw-admin to answer status to the request of the configuration of the gateway with the client certificate in cert_dir
  until_true "$4" "gw-admin answers $3 for the configuration of $2 with $1" cp_config_status_is "$1" "$2" "$3"
  until_result gateway "$2" expected_status "$3"
  ;;
expect-blocked) # dp topic timeout: waits for producing through the data plane to fail ten times in a row, e.g. once it no longer forwards its listener
  inner='cat >/tmp/k.yml <<EOF
contexts:
  vc:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
EOF
end=$(($(date +%s) + DEADLINE)); failures=0
while [ "$(date +%s)" -lt "$end" ]; do
  # Kafka creates no topic on first use: a missing topic must not count as blocked.
  kafkactl -C /tmp/k.yml --context vc create topic "$TOPIC" >/dev/null 2>&1
  if kafkactl -C /tmp/k.yml --context vc produce "$TOPIC" --value blocked >/dev/null 2>&1; then failures=0; else failures=$((failures + 1)); fi
  [ "$failures" -ge 10 ] && { echo "producing fails"; exit 0; }
  sleep 1
done
echo "producing still succeeds" >&2; exit 1'
  output=$(bounded $(($3 + 120)) env kubectl run -n "$(ns)" "blocked-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="TOPIC=$2" --env="DEADLINE=$3" \
    --command -- sh -c "$inner")
  result data_plane "$1" topic "$2" kubectl_output "$output"
  ;;
acl-blocked) # dp topic: creates the topic through the data plane, and waits for the ACL policy to deny producing to it
  inner='cat >/tmp/k.yml <<EOF
contexts:
  vc:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
EOF
for i in $(seq 1 180); do
  kafkactl -C /tmp/k.yml --context vc create topic "$TOPIC" >/dev/null 2>&1
  out=$(kafkactl -C /tmp/k.yml --context vc produce "$TOPIC" --value blocked 2>&1)
  echo "$out" | grep -qi "not authorized" && { echo "ok: denied: $out"; exit 0; }
  sleep 1
done
echo "producing is not denied: $out" >&2; exit 1'
  output=$(bounded 300 env kubectl run -n "$(ns)" "acl-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="TOPIC=$2" \
    --command -- sh -c "$inner")
  result data_plane "$1" topic "$2" kubectl_output "$output"
  ;;
traffic-start) # pod dp topic: starts producing a record every half second through the data plane, from the pod, and waits for the first records to be acknowledged
  kubectl run -n "$(ns)" "$1" --image="$TRAFFIC_IMAGE" --restart=Never \
    --env="GATEWAY_ADDR=$2-kafka.$(ns).svc:19092" --env="TOPIC=$3" --env="TRAFFIC_INTERVAL=0.5" \
    --command -- sh -c "$(cat "$SCRIPT_DIR/traffic_inner.sh")" >/dev/null
  until_true 180 "the traffic pod $1 gets records acknowledged" traffic_acked_at_least "$1" 5
  until_result pod "$1" data_plane "$2" topic "$3"
  ;;
long-traffic-start) # pod dp topic: starts a long-lived producer session, producing a record every half second through the data plane, and a long-lived consumer session, from the pod, and waits for the first records
  kubectl run -n "$(ns)" "$1" --image="$TRAFFIC_IMAGE" --restart=Never \
    --env="GATEWAY_ADDR=$2-kafka.$(ns).svc:19092" --env="TOPIC=$3" --env="TRAFFIC_INTERVAL=0.5" \
    --command -- sh -c "$(cat "$SCRIPT_DIR/long_traffic_inner.sh")" >/dev/null
  until_true 180 "the long-lived traffic pod $1 produces" long_traffic_running "$1" 5
  until_true 120 "the long-lived consumer of $1 reads the first records" long_traffic_consumed "$1" 3
  until_result pod "$1" data_plane "$2" topic "$3"
  ;;
long-traffic-check) # pod: stops the long-lived producer of the pod, fails when it didn't get every record acknowledged, and checks the consumer group read every record, with the header the consume policy injects
  kubectl exec -n "$(ns)" "$1" -- touch /tmp/stop
  until_true 90 "the long-lived producer of $1 stops" long_traffic_stopped "$1"
  code=$(long_traffic_file "$1" /tmp/producer.exit)
  produced=$(long_traffic_file "$1" /tmp/produced)
  if [ "$code" != 0 ]; then
    echo "the long-lived producer failed after $produced records (exit $code):" >&2
    long_traffic_file "$1" /tmp/producer.log | tail -20 >&2
    exit 1
  fi
  if ! until_true 120 "the long-lived consumer of $1 reads the $produced records" long_traffic_consumed "$1" "$produced"; then
    echo "consumer sessions restarted: $(long_traffic_file "$1" /tmp/consumer.restarts || true), last consumer errors:" >&2
    long_traffic_file "$1" /tmp/consumer.log | tail -20 >&2 || true
    echo "the long-lived consumer of $1 did not read the $produced records" >&2
    exit 1
  fi
  restarts=$(long_traffic_file "$1" /tmp/consumer.restarts)
  jq -n --arg pod "$1" --argjson records "$produced" --argjson restarts "${restarts:-0}" \
    '{pod: $pod, records_acknowledged: $records, records_consumed: $records, consumer_restarts: $restarts}'
  ;;
traffic-check) # pod: stops the traffic of the pod, fails when a record wasn't acknowledged, and checks every record acknowledged is consumed, with the header the consume policy injects
  kubectl exec -n "$(ns)" "$1" -- touch /tmp/stop
  until_true 60 "the traffic pod $1 stops" traffic_stopped "$1"
  log=$(traffic_log "$1")
  acked=$(printf '%s\n' "$log" | grep -c '^ok ' || true)
  failed=$(printf '%s\n' "$log" | grep '^fail ' || true)
  if [ -n "$failed" ]; then
    echo "records not acknowledged through the data plane, out of $(printf '%s\n' "$log" | grep '^stopped ' | cut -d' ' -f2):" >&2
    printf '%s\n' "$failed" >&2
    exit 1
  fi
  topic=$(kubectl get pod -n "$(ns)" "$1" -o json | jq -r '.spec.containers[0].env[] | select(.name == "TOPIC") | .value')
  consumed=$(bounded 120 env kubectl exec -n "$(ns)" "$1" -- kafkactl -C /tmp/kafkactl.yml --context vc consume "$topic" --from-beginning --exit --print-headers)
  missing=""
  for n in $(printf '%s\n' "$log" | sed -n 's/^ok //p'); do
    printf '%s\n' "$consumed" | grep -E "(^|[[:space:]#])seq-$n\$" | grep -q "${HEADER_KEY:?}:${HEADER_VALUE:?}" || missing="$missing $n"
  done
  [ -z "$missing" ] || { echo "records acknowledged but not consumed with the header:$missing" >&2; exit 1; }
  jq -n --arg pod "$1" --argjson records "$acked" '{pod: $pod, records_acknowledged: $records, records_consumed: $records}'
  ;;
roundtrip) # dp topic record: produces the record through the data plane and consumes it back, with the header the consume policy injects
  output=$(
    cd "$SCRIPT_DIR/../../eventgateway/proxy-roundtrip"
    GATEWAY_ADDR="$1-kafka.$(ns).svc:19092" TOPIC=$2 RECORD_VALUE=$3 bounded 270 bash scripts/kafkactl_roundtrip.sh
  )
  result data_plane "$1" topic "$2" record "$3" kafkactl_output "$output"
  ;;
gen-client-cert) # ca_dir common-name dir: writes a client certificate signed by the CA in ca_dir to dir/tls.crt and dir/tls.key, as a user provides one for a Manual data plane certificate
  mkdir -p "$3"
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$2" \
    -keyout "$3/tls.key" -out "$3/tls.csr" 2>/dev/null
  openssl x509 -req -in "$3/tls.csr" -CA "$1/tls.crt" -CAkey "$1/tls.key" -CAcreateserial -days 30 \
    -extfile <(printf 'basicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=clientAuth\n') \
    -out "$3/tls.crt" 2>/dev/null
  result cert_file "$3/tls.crt" key_file "$3/tls.key"
  ;;
encryption-check) # dp topic: produces a record through the data plane, and checks keg hands it back as it was, while Kafka holds it encrypted
  inner='cat >/tmp/k.yml <<EOF
contexts:
  keg:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
  kafka:
    brokers: ["$KAFKA_DIRECT"]
EOF
value="plaintext-$(date +%s)"
i=0
until kafkactl -C /tmp/k.yml --context keg create topic "$TOPIC" >/dev/null 2>&1 ||
  kafkactl -C /tmp/k.yml --context keg describe topic "$TOPIC" >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -ge 180 ] && { echo "creating the topic through keg fails" >&2; exit 1; }; sleep 1
done
i=0
until kafkactl -C /tmp/k.yml --context keg produce "$TOPIC" --value "$value" >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -ge 180 ] && { echo "producing through keg fails" >&2; exit 1; }; sleep 1
done
# Consuming right after the first produce to a new topic can find it empty.
i=0
until through_keg=$(kafkactl -C /tmp/k.yml --context keg consume "$TOPIC" --from-beginning --exit 2>&1); echo "$through_keg" | grep -qx "$value"; do
  i=$((i + 1)); [ "$i" -ge 180 ] && { echo "keg hands back: $through_keg" >&2; exit 1; }; sleep 1
done
in_kafka=$(kafkactl -C /tmp/k.yml --context kafka consume "$KAFKA_TOPIC" --from-beginning --exit 2>&1)
[ -n "$in_kafka" ] || { echo "Kafka holds nothing" >&2; exit 1; }
echo "$in_kafka" | grep -q "$value" && { echo "Kafka holds the record in plaintext: $in_kafka" >&2; exit 1; }
echo "ok: keg hands back $value, which Kafka holds encrypted"'
  # The virtual cluster prefixes the topic with the namespace on the shared
  # Kafka cluster (onprem-shared/entities.yaml).
  output=$(bounded 300 env kubectl run -n "$(ns)" "encryption-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="KAFKA_DIRECT=kafka-bootstrap.kafka-shared.svc:9092" \
    --env="TOPIC=$2" --env="KAFKA_TOPIC=$(ns)_$2" \
    --command -- sh -c "$inner")
  result data_plane "$1" topic "$2" kubectl_output "$output"
  ;;
mtls-check) # dp server_ca_dir client_dir|none ok|rejected: produces through the TLS listener of the data plane, verifying it with the CA in server_ca_dir, with the client certificate in client_dir, or none, and checks it is accepted, or rejected every time
  if [ "$3" = none ]; then crt=""; key=""; else crt=$(base64 <"$3/tls.crt" | tr -d '\n'); key=$(base64 <"$3/tls.key" | tr -d '\n'); fi
  inner='echo "$CA" | base64 -d >/tmp/ca.crt
tls="    tls:
      enabled: true
      ca: /tmp/ca.crt"
if [ -n "$CRT" ]; then
  echo "$CRT" | base64 -d >/tmp/c.crt; echo "$KEY" | base64 -d >/tmp/c.key
  tls="$tls
      cert: /tmp/c.crt
      certKey: /tmp/c.key"
fi
cat >/tmp/k.yml <<EOF
contexts:
  keg:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
$tls
EOF
ok=0; failed=0
for i in $(seq 1 180); do
  # Kafka creates no topic on first use: a missing topic must not count as rejected.
  kafkactl -C /tmp/k.yml --context keg create topic "$TOPIC" >/dev/null 2>&1
  if kafkactl -C /tmp/k.yml --context keg produce "$TOPIC" --value "mtls-$i" >/tmp/out 2>&1; then ok=$((ok + 1)); else failed=$((failed + 1)); fi
  case $EXPECT in
  ok) [ "$ok" -ge 3 ] && { echo "ok: accepted"; exit 0; } ;;
  rejected) [ "$failed" -ge 10 ] && [ "$ok" -eq 0 ] && { echo "ok: rejected: $(cat /tmp/out)"; exit 0; } ;;
  esac
  [ "$EXPECT" = rejected ] && [ "$ok" -gt 0 ] && { echo "accepted, although expected to be rejected" >&2; exit 1; }
  sleep 1
done
echo "expected $EXPECT, got $ok accepted and $failed rejected: $(cat /tmp/out)" >&2; exit 1'
  output=$(bounded 300 env kubectl run -n "$(ns)" "mtls-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="TOPIC=mtls" --env="EXPECT=$4" \
    --env="CA=$(base64 <"$2/tls.crt" | tr -d '\n')" --env="CRT=$crt" --env="KEY=$key" \
    --command -- sh -c "$inner")
  result data_plane "$1" expected "$4" kubectl_output "$output"
  ;;
operator-stop) # timeout: stops Kong Operator, scaling its Deployment to 0, its replicas recorded for operator-start, and waits for no pod of it to run. Run operator-start in a finally block: other tests share it
  op=$(kubectl get deployment -n "$OPERATOR_NAMESPACE" -l "$OPERATOR_SELECTOR" -o jsonpath='{.items[0].metadata.name}')
  replicas=$(kubectl get deployment -n "$OPERATOR_NAMESPACE" "$op" -o jsonpath='{.spec.replicas}')
  [ "$replicas" -gt 0 ] || { echo "Kong Operator is already stopped: $op has no replicas" >&2; exit 1; }
  kubectl annotate deployment -n "$OPERATOR_NAMESPACE" "$op" "$OPERATOR_REPLICAS_ANNOTATION=$replicas" >/dev/null
  kubectl scale deployment -n "$OPERATOR_NAMESPACE" "$op" --replicas=0 >/dev/null
  until_true "$1" "no Kong Operator pod runs" no_operator_pod
  until_result operator "$op" replicas "$replicas"
  ;;
operator-start) # timeout: starts Kong Operator again, with the replicas operator-stop recorded, and waits for it to be rolled out. Scales nothing when operator-stop recorded none
  op=$(kubectl get deployment -n "$OPERATOR_NAMESPACE" -l "$OPERATOR_SELECTOR" -o jsonpath='{.items[0].metadata.name}')
  replicas=$(kubectl get deployment -n "$OPERATOR_NAMESPACE" "$op" -o json | jq -r --arg k "$OPERATOR_REPLICAS_ANNOTATION" '.metadata.annotations[$k] // ""')
  if [ -n "$replicas" ]; then
    kubectl scale deployment -n "$OPERATOR_NAMESPACE" "$op" --replicas="$replicas" >/dev/null
    kubectl annotate deployment -n "$OPERATOR_NAMESPACE" "$op" "$OPERATOR_REPLICAS_ANNOTATION-" >/dev/null
  fi
  kubectl rollout status deployment -n "$OPERATOR_NAMESPACE" "$op" --timeout="$1s" >/dev/null
  result operator "$op" replicas "$(kubectl get deployment -n "$OPERATOR_NAMESPACE" "$op" -o jsonpath='{.spec.replicas}')"
  ;;
gwadmin-rewrite-entities) # gateway filter: with Kong Operator stopped, rewrites what gw-admin holds for the gateway with the jq filter, as a configuration an earlier Kong Operator sent: at the next revision, which the gateway then records, as gw-admin takes no other entities at the same one. Check it with wait-gwadmin-entities. Fails unless the GWAdmin runs one pod: every pod would have to be rewritten
  no_operator_pod || { echo "Kong Operator runs: it would push the gateway again" >&2; exit 1; }
  pods=$(gwadmin_pods "$1")
  [ "$(printf '%s\n' "$pods" | grep -c .)" -eq 1 ] || { echo "the GWAdmin runs $(printf '%s\n' "$pods" | grep -c .) pods, not one" >&2; exit 1; }
  held=$(gwadmin_entities "$1" | jq -s '.[0]')
  rewritten=$(printf '%s' "$held" | jq -c "$2")
  [ "$rewritten" != "$(printf '%s' "$held" | jq -c .)" ] || { echo "the filter changes nothing: $2" >&2; exit 1; }
  revision=$(($(printf '%s' "$held" | jq -er '.config_version.data_version') + 1))
  rewritten=$(printf '%s' "$rewritten" | jq -c --argjson r "$revision" '.config_version.data_version = $r')
  out=$(gwadmin_api PUT "$1" "$rewritten") || { echo "gw-admin refused the rewritten entities: $out" >&2; exit 1; }
  kubectl patch onpremeventgateway -n "$(ns)" "$1" --subresource=status --type=merge -p "{\"status\":{\"configRevision\":$revision}}" >/dev/null
  result gateway "$1" revision "$revision"
  ;;
wait-gwadmin-entities) # gateway timeout filter: waits for the jq filter to hold on what gw-admin serves for the gateway, e.g. .entities.static_keys | length == 1
  until_true "$2" "gw-admin serves for $1: $3" gwadmin_entities_match "$1" "$3"
  until_result gateway "$1"
  ;;
record-produce) # dp topic value: produces a record through the data plane
  inner='cat >/tmp/k.yml <<EOF
contexts:
  keg:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
EOF
i=0
until kafkactl -C /tmp/k.yml --context keg create topic "$TOPIC" >/dev/null 2>&1 ||
  kafkactl -C /tmp/k.yml --context keg describe topic "$TOPIC" >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -ge 60 ] && { echo "creating the topic through keg fails" >&2; exit 1; }; sleep 1
done
i=0
until kafkactl -C /tmp/k.yml --context keg produce "$TOPIC" --value "$VALUE" >/tmp/out 2>&1; do
  i=$((i + 1)); [ "$i" -ge 60 ] && { echo "producing through keg fails: $(cat /tmp/out)" >&2; exit 1; }; sleep 1
done
echo "ok: produced"'
  output=$(bounded 180 env kubectl run -n "$(ns)" "record-produce-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="TOPIC=$2" --env="VALUE=$3" \
    --command -- sh -c "$inner")
  result data_plane "$1" topic "$2" kubectl_output "$output"
  ;;
record-consumed) # dp topic value timeout: waits for the data plane to hand back the value, decrypted
  inner='cat >/tmp/k.yml <<EOF
contexts:
  keg:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
EOF
start=$(date +%s)
until got=$(kafkactl -C /tmp/k.yml --context keg consume "$TOPIC" --from-beginning --exit 2>&1) && echo "$got" | grep -qF "$VALUE"; do
  [ $(($(date +%s) - start)) -ge "$LIMIT" ] && { echo "keg does not hand back $VALUE after ${LIMIT}s, it answers: $got" >&2; exit 1; }
  sleep 2
done
echo "ok: keg hands back $VALUE"'
  output=$(bounded "$(($4 + 60))" env kubectl run -n "$(ns)" "record-consume-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="TOPIC=$2" --env="VALUE=$3" --env="LIMIT=$4" \
    --command -- sh -c "$inner")
  result data_plane "$1" topic "$2" kubectl_output "$output"
  ;;
record-refused) # dp topic error timeout: waits for consuming the topic through the data plane to fail with the error, e.g. once the static key it decrypts with has another value
  until_true "$4" "consuming $2 through $1 fails with \"$3\"" record_refused "$1" "$2" "$3"
  until_result data_plane "$1" topic "$2" error "$3"
  ;;
wait-encrypts) # dp probe_topic timeout [file]: waits for a record produced through the data plane to the probe topic to reach Kafka encrypted with the static key of the id saved in the file, or any, e.g. once the data plane has a new configuration
  id=""
  pattern='[0-9a-f-]{36}'
  [ -z "${4:-}" ] || { id=$(saved_id "$4"); pattern=$id; }
  inner='cat >/tmp/k.yml <<EOF
contexts:
  keg:
    brokers: ["$GATEWAY_ADDR"]
    requestTimeout: 1s
  kafka:
    brokers: ["$KAFKA_DIRECT"]
EOF
start=$(date +%s)
until kafkactl -C /tmp/k.yml --context keg create topic "$TOPIC" >/dev/null 2>&1; kafkactl -C /tmp/k.yml --context keg produce "$TOPIC" --value probe >/dev/null 2>&1 &&
  kafkactl -C /tmp/k.yml --context kafka consume "$KAFKA_TOPIC" --from-beginning --exit --print-headers 2>/dev/null | grep -aqE "static://$ID"; do
  [ $(($(date +%s) - start)) -ge "$LIMIT" ] && { echo "records keg produces to $TOPIC name no static key $ID after ${LIMIT}s" >&2; exit 1; }
  sleep 2
done
echo "ok: encrypted with $ID"'
  output=$(bounded "$(($3 + 60))" env kubectl run -n "$(ns)" "wait-encrypts-$(date +%s)" --image="$TRAFFIC_IMAGE" --rm -i --restart=Never --quiet \
    --env="GATEWAY_ADDR=$1-kafka.$(ns).svc:19092" --env="KAFKA_DIRECT=kafka-bootstrap.kafka-shared.svc:9092" \
    --env="TOPIC=$2" --env="KAFKA_TOPIC=$(ns)_$2" --env="ID=$pattern" --env="LIMIT=$3" \
    --command -- sh -c "$inner")
  result data_plane "$1" topic "$2" id "${id:-any}" kubectl_output "$output"
  ;;
remove-dir) # dir: removes the directory, e.g. the work dir of a test holding client keys
  rm -rf "$1"
  result removed "$1"
  ;;
save-record-key-id) # topic file: saves to the file the id of the static key the first record of the topic names, in its kong/enc header
  until_true 60 "the records of $1 name a static key" save_record_key_id "$1" "$2"
  until_result topic "$1" id "$(saved_id "$2")" file "$2"
  ;;
record-key-id-is) # topic file: the records of the topic in Kafka name the static key by the id saved in the file, in their kong/enc header
  id=$(saved_id "$2")
  until_true 60 "the records of $1 name the key $id" record_names_key "$1" "$id"
  until_result topic "$1" id "$id"
  ;;
save-uid) # kind name file: saves the UID of the object to the file
  uid=$(kubectl get "$1" -n "$(ns)" "$2" -o jsonpath='{.metadata.uid}')
  [ -n "$uid" ] || { echo "$1 $2 has no UID" >&2; exit 1; }
  mkdir -p "$(dirname "$3")"
  echo "$uid" >"$3"
  result kind "$1" name "$2" uid "$uid" file "$3"
  ;;
uid-changed) # kind name file: the UID of the object is not the one saved in the file, e.g. once it was created again
  saved=$(saved_id "$3")
  uid=$(kubectl get "$1" -n "$(ns)" "$2" -o jsonpath='{.metadata.uid}')
  [ -n "$uid" ] && [ "$uid" != "$saved" ] || { echo "the UID of $1 $2 is still $saved" >&2; exit 1; }
  result kind "$1" name "$2" saved_uid "$saved" uid "$uid"
  ;;
ids-differ) # file other_file: the ids saved in the files differ, e.g. the id of a static key and the UID of its object
  a=$(saved_id "$1")
  b=$(saved_id "$2")
  [ "$a" != "$b" ] || { echo "$1 and $2 both hold $a" >&2; exit 1; }
  result id "$a" other_id "$b"
  ;;
wait-operator-idle) # timeout: waits for the Kong Operator to finish what it has to do for data planes and gateways, e.g. after a change or a restart
  until_true "$1" "the Kong Operator is idle" operator_settled
  until_result
  ;;
wait-rolled-out) # dp timeout: waits for the Deployment of the data plane to roll out
  kubectl rollout status deployment -n "$(ns)" "$1" --timeout="$2s" >/dev/null
  result data_plane "$1"
  ;;
wait-dp-client-ca) # dp ca_file timeout: waits for the data plane to run a client certificate from the CA in ca_file, rolled out
  want=$(fingerprint "$2")
  until_true "$3" "$1 records a client certificate from $2" dp_client_ca_is "$1" "$want"
  kubectl rollout status deployment -n "$(ns)" "$1" --timeout="$3s" >/dev/null
  until_result data_plane "$1" client_ca "$want"
  ;;
assert-dp-client-ca) # dp ca_file: the data plane runs a client certificate from the CA in ca_file right now
  want=$(fingerprint "$2")
  got=$(dp_client_ca "$1")
  [ "$got" = "$want" ] || { echo "$1 records the client CA $got, not $want ($2)" >&2; exit 1; }
  result data_plane "$1" client_ca "$got"
  ;;
wait-dp-gateway-id) # dp gateway timeout: waits for the data plane to run keg with the UID of the OnPremEventGateway, the id gw-admin serves it under, rolled out
  dp_gateway_id_is() {
    local uid got
    uid=$(kubectl get onpremeventgateway -n "$(ns)" "$2" -o jsonpath='{.metadata.uid}')
    got=$(kubectl get deployment -n "$(ns)" "$1" -o json |
      jq -r '.spec.template.spec.containers[] | select(.name == "keg") | .env[]? | select(.name == "KONG_KONNECT_GATEWAY_CLUSTER_ID") | .value')
    [ -n "$uid" ] && [ "$got" = "$uid" ]
  }
  until_true "$3" "$1 runs keg with the UID of $2" dp_gateway_id_is "$1" "$2"
  kubectl rollout status deployment -n "$(ns)" "$1" --timeout="$3s" >/dev/null
  until_result data_plane "$1" gateway "$2"
  ;;
wait-dp-revoked) # dp timeout: waits for the data plane to hold no certificate material the operator created, e.g. once it may no longer reference its gateway
  until_true "$2" "$1 holds no certificate or certificate Secret" dp_revoked "$1"
  until_result data_plane "$1"
  ;;
wait-dp-cert-mounted) # dp timeout: waits for the Deployment of the data plane to mount an existing client certificate Secret, rolled out, e.g. once a revoked data plane is granted again
  until_true "$2" "the Deployment $1 mounts an existing client certificate Secret" dp_cert_mounted "$1"
  kubectl rollout status deployment -n "$(ns)" "$1" --timeout="$2s" >/dev/null
  until_result data_plane "$1"
  ;;
create-tls-secret) # name cert_dir: creates or replaces the TLS Secret of the certificate and key saved in cert_dir, e.g. a copy of the key of a data plane
  # Labelled konghq.com/secret: the operator only sees the Secrets an entity
  # reads that carry it.
  kubectl create secret tls "$1" -n "$(ns)" --cert="$2/tls.crt" --key="$2/tls.key" --dry-run=client -o yaml |
    kubectl label --local -f - konghq.com/secret=true -o yaml | kubectl apply -f - >/dev/null
  result secret "$1" fingerprint "$(fingerprint "$2/tls.crt")"
  ;;
wait-dp-unlabelled) # dp timeout: waits for the Deployment of the data plane not to be labelled for a GWAdmin
  until_true "$2" "the Deployment $1 is no longer labelled for its GWAdmin" dp_unlabelled "$1"
  until_result data_plane "$1"
  ;;
*)
  echo "unknown command $cmd" >&2
  exit 1
  ;;
esac
