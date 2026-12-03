# Operations Runbook

## Backup & Restore

### Daily Backup (automated)
```bash
# Runs via docker compose or host cron at 03:00 daily
docker compose -f docker-compose.yml -f docker-compose.backup.yml run --rm backup
```

Required environment variables on the backup host:
- `RESTIC_REPOSITORY` - e.g., `b2:my-bucket/bookapp` or `r2:my-bucket/bookapp`
- `RESTIC_PASSWORD` - strong passphrase (keep copy in password manager)
- `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` - S3-compatible credentials
- `POSTGRES_DSN` - PostgreSQL connection string
- `HEARTBEAT_URL` - optional Uptime Kuma push URL

### Manual Backup
```bash
docker compose -f docker-compose.yml -f docker-compose.backup.yml run --rm backup
```

### List Snapshots
```bash
restic snapshots
```

### Restore Drill (run monthly)
```bash
./scripts/restore-drill.sh
```

Expected output:
```
=== Restore drill PASSED ===
  Snapshot: abc123def456
  DB users: 42
  DB tables: 8
  Book files: 127
  Elapsed: 45 seconds
```

### Full Restore (disaster recovery)
```bash
# 1. Restore Postgres
LATEST=$(restic snapshots --latest 1 --json | jq -r '.[0].id')
restic restore "$LATEST" --target - --path bookapp.dump \
  | pg_restore -d "$DATABASE_URL" --clean --if-exists

# 2. Restore books
restic restore "$LATEST" --target /tmp/restore --path users
# Then copy /tmp/restore/users/* to SeaweedFS filer
```

### Retention Policy
Run from admin key (monthly):
```bash
restic forget --keep-daily 7 --keep-weekly 4 --keep-monthly 6 --prune
```

### Recovery Time Objective (RTO)
- Postgres restore: ~2-5 minutes (depends on DB size)
- Books restore: ~1-3 minutes (depends on file count)
- **Total RTO: ~5-10 minutes**

### Recovery Point Objective (RPO)
- **24 hours** (daily backup job)
- For lower RPO, increase backup frequency or add WAL archiving

## Deployment

### Production Deploy
Merge to `master` triggers CD workflow:
1. Build multi-arch images (amd64, arm64)
2. Push to GHCR
3. SSH deploy to VPS via `scripts/remote-deploy.sh`
4. Smoke checks against production URL

### Rollback
```bash
gh workflow run cd.yml -f deploy_mode=rollback -f rollback_tag=<image-tag>
```

### Manual Deploy
```bash
./scripts/remote-deploy.sh
```

## Monitoring

### Grafana Dashboard
- SSH tunnel: `ssh -L 3000:localhost:3000 user@host`
- URL: http://localhost:3000 (user: admin, password from secret)

### Key Metrics
| Metric | Alert Threshold |
|--------|-----------------|
| `http_requests_total{status=~"5.."}` | > 1% of total |
| `http_request_duration_seconds{p95}` | > 500ms |
| `auth_events_total{event="login_failed"}` | > 10/min |
| `upload_rejected_total` | > 5/min |

### Logs
- App logs: `docker logs bookapp-backend`
- Nginx logs: `docker logs bookapp-proxy`
- Backup logs: `/var/log/bookapp-backup.log`

## Security

### Secrets Rotation
- `JWT_SECRET`: rotate -> all users logged out
- `RESTIC_PASSWORD`: rotate -> re-encrypt repo (restic key rotation)
- Database password: rotate -> update `.env` and restart
- S3 credentials: rotate in backend, update `.env`

### Container Hardening
- Non-root user (65532:65532)
- Read-only rootfs
- Dropped capabilities
- Health checks on all services

### Network
- Nginx binds `127.0.0.1:4353` only
- Backend not exposed directly
- Metrics on `:9090` (internal only)

## Maintenance

### Database
```bash
# Vacuum analyze (monthly)
docker exec bookapp-db psql -U postgres -c "VACUUM ANALYZE;"

# Check table sizes
docker exec bookapp-db psql -U postgres -c "
  SELECT schemaname, tablename, pg_size_pretty(pg_total_relation_size(schemaname||'.'||tablename)) as size
  FROM pg_tables WHERE schemaname='public'
  ORDER BY pg_total_relation_size(schemaname||'.'||tablename) DESC;"
```

### SeaweedFS
```bash
# Cluster status
curl http://filer:9333/cluster/status

# Volume info
curl http://filer:9333/vol/list
```

### Cleanup
```bash
# Remove old Docker images
docker image prune -a --filter "until=720h"
```

## Emergency Contacts
- Primary: [Your Name] - [Contact Info]
- Backup: [Backup Person] - [Contact Info]
- VPS Provider: [Provider Support]
- S3/Backup Backend: [Provider Support]