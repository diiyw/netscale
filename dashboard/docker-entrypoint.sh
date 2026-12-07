#!/bin/sh
set -eu

if [ "$(id -u)" = "0" ]; then
  chown netscale:netscale /data
  for file in /data/netscale.db /data/netscale.db-* /data/netscale.json; do
    if [ -f "$file" ]; then
      chown -h netscale:netscale "$file"
    fi
  done
  exec su-exec netscale "$@"
fi

exec "$@"
