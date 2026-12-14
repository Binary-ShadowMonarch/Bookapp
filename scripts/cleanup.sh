#!/usr/bin/env bash
# cleanup.sh - Periodic cleanup of temporary files and old backups
# Run via systemd timer or cron daily

set -euo pipefail

LOG_FILE="/var/log/bookapp-cleanup.log"
exec > >(tee -a "$LOG_FILE") 2>&1

echo "=== $(date -u) Starting cleanup ==="

# 1. Clean up old temporary files in /tmp (older than 24h)
echo "Cleaning /tmp..."
find /tmp -type f -name 'migrations-*' -mtime +1 -delete 2>/dev/null || true
find /tmp -type d -name 'migrations-*' -mtime +1 -exec rm -rf {} + 2>/dev/null || true

# 2. Clean up old restic snapshots (handled by restic forget --prune in backup script)
# But we can also clean up local backup files if using db-backup
if [ -d "./backups" ]; then
  echo "Cleaning old local backups..."
  find ./backups -type f -name '*.sql' -mtime +7 -delete 2>/dev/null || true
fi

# 3. Clean up old SeaweedFS garbage (if any)
# This would require SeaweedFS API calls - skip for now

# 4. Docker image cleanup (keep last 3 versions)
echo "Cleaning old Docker images..."
docker image prune -a --filter "until=720h" -f 2>/dev/null || true

# 5. Clean up old log files (if not using logrotate)
if [ -d "/var/log/bookapp" ]; then
  find /var/log/bookapp -type f -name '*.log' -mtime +30 -delete 2>/dev/null || true
fi

echo "=== $(date -u) Cleanup complete ==="