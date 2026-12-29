#!/usr/bin/env bash
###############################################################################
# Generate a PlaceSonar token (HMAC), matching the Go service auth (internal/auth).
#
# Browser token (Origin-bound — for shop frontends):
#   scripts/gen-token.sh [origin] [shopId] [ttlSeconds]
#   e.g. scripts/gen-token.sh https://my-shop.com 4242 600
#
# Server token (NO Origin — for server-to-server / scripts / cron):
#   scripts/gen-token.sh --server [clientId] [ttlSeconds] [pinnedIp]
#   e.g. scripts/gen-token.sh --server billing-cron 3600
#        scripts/gen-token.sh --server billing-cron 3600 203.0.113.10
#
#   SERVER TOKENS ARE SERVER-SIDE ONLY: a leaked server token works from
#   anywhere until it expires. Never embed one in browser JS or a mobile app.
#
# The token is printed on stdout; a ready-to-run curl command on stderr.
###############################################################################
set -euo pipefail
cd "$(dirname "$0")/.."

ENV_FILE="$(pwd)/.env"
SECRET="$(grep -E '^PLACESONAR_HMAC_SECRET=' "$ENV_FILE" 2>/dev/null | head -n1 | cut -d= -f2-)"
if [ -z "${SECRET}" ]; then
  echo "ERROR: PLACESONAR_HMAC_SECRET not found in ${ENV_FILE}" >&2
  exit 1
fi

b64url() { openssl base64 -A | tr '+/' '-_' | tr -d '='; }

if [ "${1:-}" = "--server" ]; then
  # ---- Server token (no Origin) ----
  CLIENT_ID="${2:-server}"
  TTL="${3:-3600}"
  PINNED_IP="${4:-}"
  EXP=$(( $(date +%s) + TTL ))
  if [ -n "${PINNED_IP}" ]; then
    PAYLOAD="{\"aud\":\"server\",\"sid\":\"${CLIENT_ID}\",\"exp\":${EXP},\"ip\":\"${PINNED_IP}\"}"
  else
    PAYLOAD="{\"aud\":\"server\",\"sid\":\"${CLIENT_ID}\",\"exp\":${EXP}}"
  fi
  P="$(printf '%s' "${PAYLOAD}" | b64url)"
  SIG="$(printf '%s' "${P}" | openssl dgst -sha256 -hmac "${SECRET}" -binary | b64url)"
  TOKEN="${P}.${SIG}"
  printf '%s\n' "${TOKEN}"
  {
    echo
    echo "# SERVER token  client=${CLIENT_ID}  ttl=${TTL}s  ${PINNED_IP:+ip=${PINNED_IP}}"
    echo "# No Origin header needed:"
    echo "curl -H 'X-PlaceSonar-Token: ${TOKEN}' 'http://localhost:8080/suggestion?q=paris&limit=1'"
  } >&2
else
  # ---- Browser token (Origin-bound) ----
  ORIGIN="${1:-https://shop.example}"
  SHOP_ID="${2:-shop123}"
  TTL="${3:-600}"
  EXP=$(( $(date +%s) + TTL ))
  PAYLOAD="{\"o\":\"${ORIGIN}\",\"sid\":\"${SHOP_ID}\",\"exp\":${EXP}}"
  P="$(printf '%s' "${PAYLOAD}" | b64url)"
  SIG="$(printf '%s' "${P}" | openssl dgst -sha256 -hmac "${SECRET}" -binary | b64url)"
  TOKEN="${P}.${SIG}"
  printf '%s\n' "${TOKEN}"
  {
    echo
    echo "# BROWSER token  origin=${ORIGIN}  shopId=${SHOP_ID}  ttl=${TTL}s"
    echo "# The Origin header MUST match the token origin:"
    echo "curl -H 'Origin: ${ORIGIN}' -H 'X-PlaceSonar-Token: ${TOKEN}' \\"
    echo "  'http://localhost:8080/suggestion?q=12+rue+de+la+paix&limit=1'"
  } >&2
fi
