#!/usr/bin/env bash
# Every check of the project, in parallel. Only needs Docker, bash and python3.
#   scripts/check.sh            all of them (1 to 3 minutes)
#   scripts/check.sh go         the Go service only: format, vet, tests, quality of the suggestions
#   scripts/check.sh deploy     docker-compose.yml, scripts and images
#   scripts/check.sh photon     the Photon supervisor (download, update, rollback)
#   scripts/check.sh widget     the JavaScript widget, in a real browser
set -uo pipefail
cd "$(dirname "$0")/.."
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT

check_go() {
  docker run --rm -v "$PWD":/repo:ro -v placesonar-go-cache:/cache -e GOCACHE=/cache/build \
    -e GOMODCACHE=/cache/mod -w /repo/placesonar golang:1.27 sh -ec '
      test -z "$(gofmt -l .)" || { echo "not formatted:"; gofmt -l .; exit 1; }
      go vet ./...
      go mod tidy -diff
      go test -race ./...'
}

check_config() {
  python3 -I - "$1" <<'PY'
import json, sys
services = json.load(open(sys.argv[1]))["services"]
errors = []
for name, s in services.items():
    if name != "placesonar" and "must-stay-in-placesonar" in json.dumps(s):
        errors.append(f"{name} receives the HMAC secret")
    for p in s.get("ports", []):
        if p.get("host_ip") != "127.0.0.1":
            errors.append(f"{name} publishes port {p['published']} outside this machine")
    if not int(s.get("mem_limit", 0)) and name != "photon":
        errors.append(f"{name} has no memory limit")
if "must-stay-in-placesonar" not in json.dumps(services["placesonar"]):
    errors.append("placesonar does not receive the HMAC secret")
sys.exit("\n".join(errors) or 0)
PY
}

check_deploy() (
  set -e
  for f in photon/entrypoint.sh ban/entrypoint.sh scripts/*.sh; do bash -n "$f"; done
  sh -n ban/update.sh

  # Same files as a real deployment, with a recognizable secret: once with the whole
  # .env.example, once with a bare .env, where the defaults of the compose file apply.
  mkdir "$OUT/deploy"
  cp docker-compose.yml "$OUT/deploy/"
  for env in "$(sed '/^PLACESONAR_HMAC_SECRET=/d' .env.example)" ""; do
    printf '%s\nPLACESONAR_HMAC_SECRET=must-stay-in-placesonar\n' "$env" > "$OUT/deploy/.env"
    docker compose --project-directory "$OUT/deploy" --profile '*' config --format json > "$OUT/config.json"
    check_config "$OUT/config.json"
  done
  docker build -q placesonar
  docker build -q ban
)

check_photon() { python3 photon/tests/run.py; }

# The tests drive the browser through its debugging port, in the same network.
check_widget() (
  set -e
  python3 -I widget/tests/example_server_test.py
  browser="$(docker run -d --rm --shm-size=1g chromedp/headless-shell:160.0.8195.45)"
  trap 'docker rm -f "$browser" > /dev/null 2>&1' EXIT
  docker run --rm --network "container:$browser" -v "$PWD/widget":/widget:ro node:24-alpine \
    node --test --test-reporter=spec /widget/tests/widget.test.mjs
)

checks=("$@")
[ $# -gt 0 ] || checks=(go deploy photon widget)
for c in "${checks[@]}"; do
  declare -F "check_$c" > /dev/null || { echo "unknown check: $c" >&2; exit 2; }
done
pids=()
for c in "${checks[@]}"; do
  "check_$c" > "$OUT/$c.log" 2>&1 &
  pids+=($!)
done
failed=0
for i in "${!checks[@]}"; do
  if wait "${pids[$i]}"; then
    echo "ok      ${checks[$i]}"
  else
    failed=1
    echo "FAILED  ${checks[$i]}"
    sed 's/^/    /' "$OUT/${checks[$i]}.log"
  fi
done
exit "$failed"
