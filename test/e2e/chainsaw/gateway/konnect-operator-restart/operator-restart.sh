#!/usr/bin/env bash
# Helpers for the gateway-konnect-operator-restart test.
#
# probe-start pod gateway: starts a pod that sends requests to /r0 and /r4 on
#   each DataPlane pod of the gateway, about 5 times per second, and waits
#   until each DataPlane pod answers 401.
# restart gateway count settle: deletes the Kong Operator pod count times. After
#   each restart, waits until a new pod is Ready, then watches the Gateway for
#   settle seconds and records each check where it is not Programmed.
# check pod: stops the probe pod. Fails if a DataPlane pod answered 404 or if
#   the Gateway was not Programmed at a check.
set -euo pipefail

: "${NAMESPACE:?}"
OPERATOR_NAMESPACE=${OPERATOR_NAMESPACE:-kong-system}
OPERATOR_SELECTOR=${OPERATOR_SELECTOR:-app.kubernetes.io/name=kong-operator}
PROBE_IMAGE=${PROBE_IMAGE:-curlimages/curl:8.11.1}
NOT_PROGRAMMED_FILE=${NOT_PROGRAMMED_FILE:-/tmp/operator-restart-$NAMESPACE.not-programmed}

# until_true timeout description command...: retries command every second.
until_true() {
  local timeout=$1 what=$2 start=$SECONDS
  shift 2
  until "$@"; do
    if ((SECONDS - start >= timeout)); then
      echo "timed out after ${timeout}s waiting for: $what" >&2
      return 1
    fi
    sleep 1
  done
}

dataplane_pod_ips() {
  kubectl get pods -n "$NAMESPACE" -l "gateway.networking.k8s.io/gateway-name=$1" \
    -o jsonpath='{range .items[?(@.status.phase=="Running")]}{.status.podIP}{" "}{end}'
}

probe_log() { kubectl exec -n "$NAMESPACE" "$1" -- cat /tmp/probe.log 2>/dev/null; }

# every_target_answers pod code: the last line of the probe log has the code
# for each target.
every_target_answers() {
  local last others
  last=$(probe_log "$1" | tail -1)
  [ -n "$last" ] || return 1
  others=$(tr ' ' '\n' <<<"$last" | grep ':' | grep -v ":$2/$2\$" || true)
  [ -z "$others" ]
}

new_operator_ready() {
  kubectl get pods -n "$OPERATOR_NAMESPACE" -l "$OPERATOR_SELECTOR" -o json | jq -e --arg old "$1" '
    ($old | split(" ")) as $old | any(.items[];
      .metadata.deletionTimestamp == null and
      (.metadata.name as $n | $old | index($n) | not) and
      any(.status.conditions[]?; .type == "Ready" and .status == "True"))' >/dev/null
}

gateway_programmed() {
  kubectl get gateway -n "$NAMESPACE" "$1" \
    -o jsonpath='{.status.conditions[?(@.type=="Programmed")].status}'
}

case "${1:-}" in
probe-start)
  pod=$2 gateway=$3
  ips=$(dataplane_pod_ips "$gateway")
  [ -n "$ips" ] || { echo "no running DataPlane pod for Gateway $gateway" >&2; exit 1; }
  echo "probing DataPlane pods: $ips" >&2
  # Each line: epoch, then ip:code_r0/code_r4 for each DataPlane pod.
  kubectl run -n "$NAMESPACE" "$pod" --image="$PROBE_IMAGE" --restart=Never --env="TARGETS=$ips" \
    --command -- sh -c '
      while [ ! -e /tmp/stop ]; do
        line=$(date +%s)
        for ip in $TARGETS; do
          case $ip in *:*) host="[$ip]" ;; *) host="$ip" ;; esac
          a=$(curl -s -m 2 -o /dev/null -w "%{http_code}" "http://$host:8000/r0/probe")
          b=$(curl -s -m 2 -o /dev/null -w "%{http_code}" "http://$host:8000/r4/probe")
          line="$line $ip:$a/$b"
        done
        echo "$line" >> /tmp/probe.log
        sleep 0.2
      done
      touch /tmp/stopped
      sleep 3600' >/dev/null
  until_true 180 "each DataPlane pod answers 401 to the probe pod $pod" every_target_answers "$pod" 401
  ;;
restart)
  gateway=$2 count=$3 settle=$4
  : >"$NOT_PROGRAMMED_FILE"
  for i in $(seq 1 "$count"); do
    old=$(kubectl get pods -n "$OPERATOR_NAMESPACE" -l "$OPERATOR_SELECTOR" -o jsonpath='{.items[*].metadata.name}')
    [ -n "$old" ] || { echo "no Kong Operator pod in $OPERATOR_NAMESPACE" >&2; exit 1; }
    echo "restart $i/$count: deleting Kong Operator pod(s) $old" >&2
    # shellcheck disable=SC2086 # One argument per pod name.
    kubectl delete pods -n "$OPERATOR_NAMESPACE" $old --wait=false >/dev/null
    until_true 300 "a new Kong Operator pod is Ready" new_operator_ready "$old"
    end=$((SECONDS + settle))
    while ((SECONDS < end)); do
      status=$(gateway_programmed "$gateway" || true)
      if [ "$status" != True ]; then
        echo "restart-$i@$(date +%T)=${status:-unknown}" >>"$NOT_PROGRAMMED_FILE"
      fi
      sleep 1
    done
  done
  ;;
check)
  pod=$2
  kubectl exec -n "$NAMESPACE" "$pod" -- touch /tmp/stop
  until_true 30 "the probe pod $pod stops" kubectl exec -n "$NAMESPACE" "$pod" -- test -e /tmp/stopped
  log=$(probe_log "$pod")
  rounds=$(printf '%s\n' "$log" | grep -c . || true)
  failed=$(printf '%s\n' "$log" | grep -E ':(404/|[0-9]{3}/404)' || true)
  echo "probe rounds: $rounds" >&2
  echo "answers other than 401:" >&2
  printf '%s\n' "$log" | tr ' ' '\n' | grep ':' | grep -v ':401/401$' | sort | uniq -c >&2 || true
  result=0
  if [ -n "$failed" ]; then
    echo "DataPlane pods answered 404 in $(printf '%s\n' "$failed" | wc -l | tr -d ' ') rounds, first and last:" >&2
    printf '%s\n' "$failed" | sed -n '1p;$p' >&2
    result=1
  fi
  if [ -s "$NOT_PROGRAMMED_FILE" ]; then
    echo "the Gateway was not Programmed after an operator restart:" >&2
    tr '\n' ' ' <"$NOT_PROGRAMMED_FILE" >&2
    echo >&2
    result=1
  fi
  rm -f "$NOT_PROGRAMMED_FILE"
  exit "$result"
  ;;
*)
  echo "usage: $0 probe-start pod gateway | restart gateway count settle | check pod" >&2
  exit 2
  ;;
esac
