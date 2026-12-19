#!/bin/sh
set -eu

if [ "$#" -gt 0 ]; then
  exec /usr/local/bin/ssh-gateway "$@"
fi

DATA_DIR="${GATEWAY_DATA_DIR:-/data}"
SSH_LISTEN="${GATEWAY_SSH_LISTEN:-0.0.0.0:2222}"
WEB_LISTEN="${GATEWAY_WEB_LISTEN:-0.0.0.0:8080}"
WEB_ORIGIN="${GATEWAY_WEB_ORIGIN:-}"
TLS_CERT="${GATEWAY_TLS_CERT:-}"
TLS_KEY="${GATEWAY_TLS_KEY:-}"

set -- /usr/local/bin/ssh-gateway \
  -data "$DATA_DIR" \
  -listen "$SSH_LISTEN" \
  -web "$WEB_LISTEN"

if [ -n "$WEB_ORIGIN" ]; then
  set -- "$@" -web-origin "$WEB_ORIGIN"
fi
if [ -n "$TLS_CERT" ]; then
  set -- "$@" -tls-cert "$TLS_CERT"
fi
if [ -n "$TLS_KEY" ]; then
  set -- "$@" -tls-key "$TLS_KEY"
fi

exec "$@" serve
