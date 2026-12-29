#!/usr/bin/env bash
# Try PlaceSonar on one country: writes a .env, starts everything and prints the
# address of the test page.
#   scripts/quickstart.sh                          Luxembourg (67 MB)
#   scripts/quickstart.sh europe/france-monacco    France (5 GB)
# The areas are listed on https://download1.graphhopper.com/public/europe/
set -euo pipefail
cd "$(dirname "$0")/.."

AREA="${1:-europe/luxemburg}"
URL="https://download1.graphhopper.com/public/${AREA}/photon-db-${AREA##*/}-1.0-latest.tar.bz2"

for tool in docker curl openssl; do
  command -v "$tool" > /dev/null || { echo "$tool is needed" >&2; exit 1; }
done
if [ -e .env ]; then
  echo ".env already exists: the quick start would replace your settings." >&2
  echo "Start with: docker compose --profile demo up -d --build" >&2
  exit 1
fi
curl -fsSIL --max-time 30 -o /dev/null "$URL" || { echo "no such area: ${AREA} (${URL})" >&2; exit 1; }

# Small settings: the ones of .env.example are for the whole planet.
(
  umask 077
  sed -e "s|^PLACESONAR_HMAC_SECRET=.*|PLACESONAR_HMAC_SECRET=$(openssl rand -hex 32)|" \
      -e "s|^PHOTON_HEAP=.*|PHOTON_HEAP=2G|" \
      -e "s|^PLACESONAR_REDIS_MAXMEMORY=.*|PLACESONAR_REDIS_MAXMEMORY=256mb|" \
      -e "s|^PLACESONAR_REDIS_MEMORY_LIMIT=.*|PLACESONAR_REDIS_MEMORY_LIMIT=384mb|" \
      -e "s|^# DUMP_URL=.*|DUMP_URL=${URL}|" .env.example > .env
)

docker compose --profile demo up -d --build

echo "Waiting for the ${AREA##*/} index (docker compose logs -f photon)…"
until docker compose exec -T placesonar /placesonar -healthcheck > /dev/null 2>&1; do
  sleep 2
done

port="$(sed -n 's/^PLACESONAR_DEMO_PORT=//p' .env)"
token="$(scripts/gen-token.sh --server demo 86400 2> /dev/null)"
cat <<TXT

PlaceSonar is ready. Test page (the link is valid for one day):

  http://localhost:${port:-8081}/#token=${token}

To stop it and delete everything it downloaded:

  docker compose --profile demo down -v && rm .env
TXT
