#!/bin/bash
set -euo pipefail

# Generates a self-signed ECDSA P-384 CA certificate and its private key and
# outputs JSON: {"cert": "<pem>", "key": "<pem>"}.
# Usage: generate_ca_keypair.sh <common-name>

if [[ $# -ne 1 || -z "$1" ]]; then
  echo "Usage: $0 <common-name>" >&2
  exit 1
fi

tmp_key=$(mktemp)
tmp_crt=$(mktemp)
trap 'rm -f "$tmp_key" "$tmp_crt"' EXIT

if ! OPENSSL_OUTPUT=$(openssl req -x509 -nodes -days 3650 \
  -newkey ec -pkeyopt ec_paramgen_curve:P-384 \
  -sha384 \
  -keyout "$tmp_key" \
  -out "$tmp_crt" \
  -subj "/CN=$1" \
  -addext "basicConstraints=critical,CA:TRUE" \
  -addext "keyUsage=critical,keyCertSign,cRLSign" \
  -addext "subjectKeyIdentifier=hash" 2>&1); then
  jq -n \
    --arg error "OpenSSL CA key pair generation failed" \
    --arg openssl_output "$OPENSSL_OUTPUT" \
    '{error: $error, openssl_output: $openssl_output}'
  exit 1
fi

jq -n \
  --arg cert "$(cat "$tmp_crt")" \
  --arg key "$(cat "$tmp_key")" \
  '{cert: $cert, key: $key}'
