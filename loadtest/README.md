# Load Testing with k6

This directory contains k6 scripts and tooling for load testing the Bookapp backend.

## Prerequisites

- [k6](https://k6.io/docs/getting-started/installation/) installed
- Local dev stack running (`docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d`)
- Python 3 for `make_epub.py`

## Quick Start

```bash
# 1. Seed a test user and upload books through the API.
#    (seed.sh generates the EPUBs itself; provide a verification code.)
export TEST_EMAIL="loadtest@example.com"
export TEST_PASSWORD="password123"
export API_BASE="http://localhost:4353/api"
export VERIFICATION_CODE="123456"           # or VERIFICATION_CODE_CMD to read it
export COOKIE_JAR_OUT="/tmp/cookiejar.txt"  # keep cookies for the k6 scripts
./seed.sh

# 2. Run k6 tests (library/download load the cookie jar via cookies.js)
k6 run login.js     -e BASE=http://localhost:4353 -e EMAIL="$TEST_EMAIL" -e PASSWORD="$TEST_PASSWORD"
k6 run library.js   -e BASE=http://localhost:4353 -e COOKIE_JAR="$COOKIE_JAR_OUT"
k6 run download.js  -e BASE=http://localhost:4353 -e COOKIE_JAR="$COOKIE_JAR_OUT"
k6 run ratelimit.js -e BASE=http://localhost:4353
```

Or run the whole benchmark against an isolated per-ref stack with
`loadtest/run-bench.sh` (see Baseline Measurement below).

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

Run all scripts three times at the current commit, keep the median-RPS run, and write
`docs/benchmarks/YYYY-MM-DD-<label>.md` plus the raw k6 summary JSON for each run.

`loadtest/run-bench.sh <label> <git-ref>` automates the whole sequence:

1. creates a detached `git worktree` for the ref;
2. applies the harness route fix if needed (see below) and builds the ref's own images;
3. starts that worktree's compose stack under a unique project name with per-run
   container names and a dev-only override that exposes the backend on
   `http://127.0.0.1:18080` (nginx rate limits distort or fail k6, so k6 talks to the
   backend directly);
4. waits for `/api/healthz`, seeds identical data, then runs `library.js`,
   `download.js` and `login.js` three times each, sampling `docker stats` and the
   Postgres `xact_commit` delta during every run;
5. writes the markdown report and raw JSON to `docs/benchmarks/`, then tears down the
   stack, volumes and worktree.

```bash
# The labels from plan-next.md N9 / PLAN.md T3.1:
loadtest/run-bench.sh baseline ecb52d00
loadtest/run-bench.sh after-claims 1abeab23
loadtest/run-bench.sh after-logging 1fd7684f
```

Requires `docker` (compose v2), `k6`, `python3`, `curl` and `git`. If a `proxy` Docker
network does not exist the script creates it and removes it again afterwards.

### Harness route fix

`baseline` (`ecb52d00`) and `after-claims` (`1abeab23`) predate `93276d11`
(*fix(routes): mount library and profile handlers under /protected*). Before that fix
every `/api/protected/*` request returned 404, so `library.js`/`download.js` could never
reach a handler. For refs that lack it, the harness applies that one-commit route fix on
top and records it under **Harness patch** in the report. `after-logging` (`1fd7684f`)
already contains it and is left untouched.

### k6 scripts

`library.js` and `download.js` read the login cookies from the curl jar via
`cookies.js` (k6's `CookieJar` has no file loader). Pass the jar produced by `seed.sh`'s
`COOKIE_JAR_OUT` as `-e COOKIE_JAR=...`.

To check the scripts quickly without a full benchmark run:

```bash
k6 run --iterations 5 -e BASE=http://127.0.0.1:18080 -e COOKIE_JAR=... loadtest/library.js
```

`seed.sh` can also be run standalone. Set `VERIFICATION_CODE` (or
`VERIFICATION_CODE_CMD` to fetch it from `email_verifications` in a dev database) and
`COOKIE_JAR_OUT` to keep the cookie jar for the k6 scripts.

## Notes

- **Login is bcrypt-bound** (cost 12 after T1.5) — expect ~50-100 RPS max per CPU core
- **Protected endpoints** should scale much higher once identity is in JWT (T3.2)
- **Rate limit test** hits nginx (port 4353), not backend directly
- **Never run against production** (`books.saurabp.com.np`) — local dev stack only