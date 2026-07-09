#!/usr/bin/env sh

set -eu

ROOT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
OUT_DIR=${1:-"$ROOT_DIR/.tmp/certs"}
KEY_FILE="$OUT_DIR/control.key"
CERT_FILE="$OUT_DIR/control.crt"
CONFIG_FILE="$OUT_DIR/openssl.cnf"

mkdir -p "$OUT_DIR"

cat >"$CONFIG_FILE" <<EOF
[req]
default_bits = 2048
prompt = no
default_md = sha256
x509_extensions = v3_req
distinguished_name = dn

[dn]
CN = netscale-dev-control

[v3_req]
subjectAltName = @alt_names
keyUsage = critical, digitalSignature, keyEncipherment
extendedKeyUsage = serverAuth

[alt_names]
DNS.1 = localhost
IP.1 = 127.0.0.1
IP.2 = ::1
EOF

openssl req \
  -x509 \
  -nodes \
  -newkey rsa:2048 \
  -keyout "$KEY_FILE" \
  -out "$CERT_FILE" \
  -days 365 \
  -config "$CONFIG_FILE"

rm -f "$CONFIG_FILE"

printf 'generated:\n- %s\n- %s\n' "$CERT_FILE" "$KEY_FILE"
