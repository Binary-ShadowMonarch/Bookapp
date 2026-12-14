# Load Testing with k6

This directory contains k6 scripts and tooling for load testing the Bookapp backend.

## Prerequisites

- [k6](https://k6.io/docs/getting-started/installation/) installed
- Local dev stack running (`docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d`)
- Python 3 for `make_epub.py`

## Quick Start

```bash
# 1. Generate a test EPUB (2 MB)
python3 make_epub.py /tmp/test.epub 2097152

# 2. Seed a test user and upload books (requires Resend/SeaweedFS/Google)
export TEST_EMAIL="loadtest@example.com"
export TEST_PASSWORD="password123"
export API_BASE="http://localhost:4353/api"
export VERIFICATION_CODE="123456"  # from email
./seed.sh

# 3. Run k6 tests (uses cookies from seed.sh)
export COOKIE_JAR=/tmp/cookiejar.txt  # output from seed.sh
k6 run login.js -e BASE=http://localhost:4353 -e EMAIL="$TEST_EMAIL" -e PASSWORD="$TEST_PASSWORD"
k6 run library.js -e BASE=http://localhost:4353 -e COOKIE_JAR="$COOKIE_JAR"
k6 run download.js -e BASE=http://localhost:4353 -e COOKIE_JAR="$COOKIE_JAR"
k6 run ratelimit.js -e BASE=http://localhost:4353
```

## Scripts

| Script | Purpose | Key Metrics |
|--------|---------|-------------|
| `login.js` | Login throughput (bcrypt-bound) | RPS, p95 latency, failure rate |
| `library.js` | Protected library listing | RPS, p95 latency |
| `download.js` | File downloads (large files) | RPS, p95 latency, headers |
| `ratelimit.js` | Nginx rate limit verification | 429 count, behavior |

## Recording Metrics

### Docker Stats
```bash
# In another terminal during test:
docker stats --no-stream --format "table {{.Name}}\t{{.CPUPerc}}\t{{.MemUsage}}" > docker-stats.txt
```

### Postgres Transactions per Request
```bash
# Before test:
psql $DATABASE_URL -c "SELECT xact_commit FROM pg_stat_database WHERE datname = current_database();"

# After test (note delta):
psql $DATABASE_URL -c "SELECT xact_commit FROM pg_stat_database WHERE datname = current_database();"

# Transactions per request = delta / total_requests_from_k6
```

## Output Format

Each k6 run with `--summary-export=summary.json` produces:
- `http_req_duration`: p50, p95, p99
- `http_req_failed`: error rate
- `iterations`: total requests
- `vus`: virtual users

Save results to `docs/benchmarks/<date>-<scenario>.json` and summary to `docs/benchmarks/<date>-<scenario>.md`.

## Baseline Measurement

Run all scripts three times at the current commit, keep the median run, and write:
```
docs/benchmarks/YYYY-MM-DD-baseline.md
```

Tag the commit: `git tag bench-baseline`

## Notes

- **Login is bcrypt-bound** (cost 12 after T1.5) — expect ~50-100 RPS max per CPU core
- **Protected endpoints** should scale much higher once identity is in JWT (T3.2)
- **Rate limit test** hits nginx (port 4353), not backend directly
- **Never run against production** (`books.saurabp.com.np`) — local dev stack only