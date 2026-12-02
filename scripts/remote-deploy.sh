#!/usr/bin/env bash
# Runs ON the production host, called over SSH by .github/workflows/cd.yml.
set -euo pipefail
cd "$(dirname "$0")/.."

: "${GHCR_OWNER:?}" "${IMAGE_TAG:?}" "${GHCR_ACTOR:?}"
[[ "$GHCR_OWNER" =~ ^[a-z0-9-]+$ ]]      || { echo "bad GHCR_OWNER" >&2; exit 1; }
[[ "$IMAGE_TAG"  =~ ^[A-Za-z0-9._-]+$ ]] || { echo "bad IMAGE_TAG" >&2; exit 1; }
[ -f .env ] || { echo "missing $(pwd)/.env (see plan A.1)" >&2; exit 1; }

export GHCR_OWNER IMAGE_TAG
dc() { docker compose --env-file .env -f docker-compose.yml -f docker-compose.prod.yml "$@"; }

trap 'docker logout ghcr.io >/dev/null 2>&1 || true' EXIT
docker login ghcr.io -u "$GHCR_ACTOR" --password-stdin >/dev/null

dc pull frontend backend
dc up -d --no-build --remove-orphans

# nginx.conf is bind-mounted: validate, then reload so config changes apply without a restart
dc exec -T nginx nginx -t
dc exec -T nginx nginx -s reload

for entry in "frontend|http://localhost:4353/" "backend|http://localhost:4353/api/healthz"; do
  name="${entry%%|*}"; url="${entry#*|}"; ok=0
  for attempt in $(seq 1 20); do
    if curl --fail --silent --show-error --connect-timeout 5 --max-time 10 -H "Host: localhost" "$url" >/dev/null; then ok=1; break; fi
    echo "$name smoke attempt $attempt/20 failed, retrying in 3s..."; sleep 3
  done
  [ "$ok" = 1 ] || { echo "$name smoke check failed: $url" >&2; dc ps; exit 1; }
done

dc ps
docker image prune -f >/dev/null