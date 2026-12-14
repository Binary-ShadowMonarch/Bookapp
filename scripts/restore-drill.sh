#!/usr/bin/env bash
# restore-drill.sh - Restore drill for off-site backups
# Restores latest snapshot to throwaway containers and validates.

set -euo pipefail

: "${RESTIC_REPOSITORY:?set RESTIC_REPOSITORY}"
: "${RESTIC_PASSWORD:?set RESTIC_PASSWORD}"

LATEST=$(restic snapshots --latest 1 --json | jq -r '.[0].id')
echo "Restoring snapshot: $LATEST"

# 1. Restore Postgres dump to throwaway container
echo "Restoring Postgres..."
CONTAINER_NAME="bookapp-restore-drill-$(date +%s)"
docker run -d --name "$CONTAINER_NAME" -e POSTGRES_PASSWORD=test postgres:15

# Wait for Postgres to be ready
for i in {1..30}; do
  if docker exec "$CONTAINER_NAME" pg_isready -U postgres >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

echo "  Streaming dump into throwaway Postgres..."
restic restore "$LATEST" --target - --path bookapp.dump \
  | docker exec -i "$CONTAINER_NAME" pg_restore -U postgres -d postgres --clean --if-exists

# Sanity checks
USER_COUNT=$(docker exec "$CONTAINER_NAME" psql -U postgres -t -c "SELECT count(*) FROM users;" | xargs)
echo "  User count: $USER_COUNT"
if [ "$USER_COUNT" -eq 0 ]; then
  echo "ERROR: no users in restored DB"
  docker rm -f "$CONTAINER_NAME"
  exit 1
fi

TABLES=$(docker exec "$CONTAINER_NAME" psql -U postgres -t -c "SELECT count(*) FROM information_schema.tables WHERE table_schema='public';" | xargs)
echo "  Tables: $TABLES"
if [ "$TABLES" -lt 5 ]; then
  echo "ERROR: too few tables"
  docker rm -f "$CONTAINER_NAME"
  exit 1
fi

docker rm -f "$CONTAINER_NAME"
echo "Postgres restore: OK"

# 2. Restore books to temp dir and verify count
echo "Restoring books..."
TMPDIR=$(mktemp -d)
trap 'rm -rf "$TMPDIR"' EXIT

restic restore "$LATEST" --target "$TMPDIR" --path users

BOOK_COUNT=$(find "$TMPDIR/users" -type f -name "*.epub" -o -name "*.pdf" 2>/dev/null | wc -l)
echo "  Book files restored: $BOOK_COUNT"
if [ "$BOOK_COUNT" -eq 0 ]; then
  echo "WARNING: no books restored"
fi

echo "=== Restore drill PASSED ==="
echo "  Snapshot: $LATEST"
echo "  DB users: $USER_COUNT"
echo "  DB tables: $TABLES"
echo "  Book files: $BOOK_COUNT"
echo "  Elapsed: $SECONDS seconds"