#!/usr/bin/env bash
# backup.sh - Off-site encrypted backup using restic
# Run via compose service or systemd timer. Requires:
#   RESTIC_REPOSITORY - e.g., b2:bucket-name/path or r2:bucket-name/path
#   RESTIC_PASSWORD - strong passphrase (keep copy in password manager)
#   AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY - credentials for S3-compatible backend
#   POSTGRES_DSN - database connection string
#   HEARTBEAT_URL - optional Uptime Kuma push URL

set -euo pipefail

LOG_FILE="/var/log/bookapp-backup.log"
exec > >(tee -a "$LOG_FILE") 2>&1

echo "=== $(date -u) Starting backup ==="

# Validate required env vars
: "${RESTIC_REPOSITORY:?set RESTIC_REPOSITORY}"
: "${RESTIC_PASSWORD:?set RESTIC_PASSWORD}"
: "${POSTGRES_DSN:?set POSTGRES_DSN}"

# 1. Postgres dump -> restic (no intermediate file on disk)
echo "Dumping PostgreSQL..."
pg_dump --format=custom "$POSTGRES_DSN" \
  | restic backup --stdin --stdin-filename bookapp.dump --tag postgres

# 2. Books from SeaweedFS filer
echo "Backing up books from SeaweedFS..."
FILER_URL="${SEAWEEDFS_FILER_URL:-http://filer:8888}"
BASE_PATH="${SEAWEEDFS_BASE_PATH:-/bookapp}"
TMPDIR=$(mktemp -d)
trap 'rm -rf "$TMPDIR"' EXIT

# List all user directories
users=$(curl -s "${FILER_URL}${BASE_PATH}/users/" | grep -oP '(?<=href=")[^"]+' | grep -E '^[0-9]+/$' || true)

for user in $users; do
  userid="${user%/}"
  echo "  Backing up user $userid..."
  mkdir -p "$TMPDIR/users/$userid"

  # List objects in user's directory
  objects=$(curl -s "${FILER_URL}${BASE_PATH}/users/${user}?limit=10000" | \
    jq -r '.Entries[] | select(.IsDirectory==false) | .Name' 2>/dev/null || true)

  for obj in $objects; do
    curl -s "${FILER_URL}${BASE_PATH}/users/${userid}/${obj}" \
      -o "$TMPDIR/users/${userid}/${obj}"
  done
done

if [ -d "$TMPDIR/users" ] && [ "$(ls -A "$TMPDIR/users")" ]; then
  restic backup "$TMPDIR" --tag books
else
  echo "  No books to back up"
fi

# 3. Heartbeat
if [ -n "${HEARTBEAT_URL:-}" ]; then
  echo "Sending heartbeat..."
  curl -fsS --retry 3 "$HEARTBEAT_URL" >/dev/null || echo "WARNING: heartbeat failed"
fi

echo "=== $(date -u) Backup complete ==="
restic snapshots --latest 1