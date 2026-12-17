#!/usr/bin/env bash
# run-bench.sh - run the k6 load tests against an isolated local stack for a git ref.
#
# Usage: loadtest/run-bench.sh <label> <git-ref>
#
# Examples (the labels from plan-next.md / PLAN.md T3.1):
#   loadtest/run-bench.sh baseline ecb52d00
#   loadtest/run-bench.sh after-claims 1abeab23
#   loadtest/run-bench.sh after-logging 1fd7684f
#
# Runs only against localhost. Never targets the public site.
# Requires: docker (compose v2), k6, python3, curl, git.
# Stops any existing stack before running: the compose files pin container_name,
# so the isolated project names only isolate volumes/networks, not container names.

set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <label> <git-ref>" >&2
  exit 2
fi

LABEL="$1"
GIT_REF="$2"

case "$LABEL" in
  *[!A-Za-z0-9._-]* | "" )
    echo "label may only contain letters, digits, '.', '_' and '-'" >&2
    exit 2
    ;;
esac

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(git -C "$SCRIPT_DIR/.." rev-parse --show-toplevel)"
OUT_DIR="$REPO_ROOT/docs/benchmarks"
DATE_UTC="$(date -u +%F)"

K6_BIN="${K6_BIN:-k6}"
for cmd in docker git curl python3 "$K6_BIN"; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "missing required command: $cmd" >&2
    exit 1
  fi
done

# Fixed benchmark seed parameters (identical data on every ref).
NUM_BOOKS="${NUM_BOOKS:-10}"
BOOK_SIZE_MB="${BOOK_SIZE_MB:-1}"
TEST_EMAIL="${TEST_EMAIL:-loadtest@example.com}"
TEST_PASSWORD="${TEST_PASSWORD:-password123}"

BACKEND_PORT="${BENCH_BACKEND_PORT:-18080}"
PGUSER_BENCH="${BENCH_POSTGRES_USER:-bookapp}"
PGPASSWORD_BENCH="${BENCH_POSTGRES_PASSWORD:-bookapp}"
PGDATABASE_BENCH="${BENCH_POSTGRES_DB:-bookapp}"

# Sanitise the label for a compose project name.
LABEL_SLUG="$(printf '%s' "$LABEL" | tr '[:upper:].' '[:lower:]-')"
PROJECT="bookapp-bench-${LABEL_SLUG}-$$"

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/bookapp-bench-${LABEL_SLUG}.XXXXXX")"
WORKTREE=""
CREATED_PROXY=0
STATS_PID=""

cleanup() {
  set +e
  if [ -n "$STATS_PID" ]; then
    kill "$STATS_PID" 2>/dev/null
    wait "$STATS_PID" 2>/dev/null
  fi
  if [ -n "$WORKTREE" ] && [ -f "$WORKTREE/docker-compose.yml" ]; then
    compose down -v --remove-orphans >/dev/null 2>&1
  fi
  if [ -n "$WORKTREE" ]; then
    git -C "$REPO_ROOT" worktree remove --force "$WORKTREE" >/dev/null 2>&1
  fi
  rm -rf "$TMP_DIR"
  if [ "$CREATED_PROXY" = "1" ]; then
    docker network rm proxy >/dev/null 2>&1
  fi
}
trap cleanup EXIT

WORKTREE="$(mktemp -d "${TMPDIR:-/tmp}/bookapp-bench-src-${LABEL_SLUG}.XXXXXX")"
rmdir "$WORKTREE"
git -C "$REPO_ROOT" worktree add --detach "$WORKTREE" "$GIT_REF" >/dev/null
REF_SHA="$(git -C "$WORKTREE" rev-parse HEAD)"
REF_SUBJECT="$(git -C "$WORKTREE" log -1 --format=%s)"

# The plan's "before" refs predate 93276d11 (fix(routes): mount library and
# profile handlers under /protected). Before that fix every /api/protected/*
# request returned 404, so library.js/download.js could never reach a handler.
# Apply it as a harness-only patch on refs that lack it, and record it.
ROUTE_FIX_SHA="93276d1139681a1737401079e2e303163e6566fa"
HARNESS_PATCH=""
if git -C "$WORKTREE" merge-base --is-ancestor "$ROUTE_FIX_SHA" "$REF_SHA"; then
  echo "[$LABEL] ref already contains the /protected route fix"
else
  echo "[$LABEL] applying harness route fix ${ROUTE_FIX_SHA:0:8} (ref predates it)"
  git -C "$REPO_ROOT" diff "${ROUTE_FIX_SHA}^" "$ROUTE_FIX_SHA" -- backend/internal/handlers/router.go \
    | git -C "$WORKTREE" apply -
  HARNESS_PATCH="$ROUTE_FIX_SHA $(git -C "$REPO_ROOT" log -1 --format=%s "$ROUTE_FIX_SHA")"
fi

K6_VERSION="$("$K6_BIN" version 2>&1 | head -1)"
BASE="http://127.0.0.1:${BACKEND_PORT}"

# Per-worktree .env for the local benchmark stack. Never contains real secrets.
cat > "$WORKTREE/.env" <<EOF
POSTGRES_USER=${PGUSER_BENCH}
POSTGRES_PASSWORD=${PGPASSWORD_BENCH}
POSTGRES_DB=${PGDATABASE_BENCH}
JWT_SECRET=bench-test-secret-bench-test-secret-bench-test-secret
SEAWEEDFS_FILER_URL=http://seaweedfs-filer:8888
SEAWEEDFS_BASE_PATH=/bookapp
GOOGLE_CLIENT_ID=bench-dummy-client-id
GOOGLE_CLIENT_SECRET=bench-dummy-client-secret
GOOGLE_REDIRECT_URL=http://localhost:${BACKEND_PORT}/api/auth/google/callback
RESEND_API_KEY=bench-dummy-resend-key
RESEND_EMAIL=loadtest@example.com
COOKIE_SECURE=false
MAX_UPLOAD_MB=100
USER_QUOTA_MB=1024
USER_MAX_FILES=200
EOF
chmod 600 "$WORKTREE/.env"

# Development-only override: expose the backend directly so nginx rate limits
# do not distort throughput, and give every container a project-scoped name so
# two refs' stacks never collide on the checked-in fixed container_name values.
OVERRIDE="$TMP_DIR/bench-override.yml"
cat > "$OVERRIDE" <<EOF
services:
  nginx:
    container_name: ${PROJECT}-nginx
  frontend:
    container_name: ${PROJECT}-frontend
  backend:
    container_name: ${PROJECT}-backend
    ports:
      - "127.0.0.1:${BACKEND_PORT}:8080"
  db:
    container_name: ${PROJECT}-db
  seaweedfs-master:
    container_name: ${PROJECT}-seaweedfs-master
  seaweedfs-volume:
    container_name: ${PROJECT}-seaweedfs-volume
  seaweedfs-filer:
    container_name: ${PROJECT}-seaweedfs-filer
  db-backup:
    container_name: ${PROJECT}-db-backup
EOF

compose() {
  docker compose -p "$PROJECT" \
    --env-file "$WORKTREE/.env" \
    -f "$WORKTREE/docker-compose.yml" \
    -f "$OVERRIDE" \
    "$@"
}

psql_query() {
  compose exec -T db psql -U "$PGUSER_BENCH" -d "$PGDATABASE_BENCH" -tAc "$1"
}

if ! docker network inspect proxy >/dev/null 2>&1; then
  docker network create proxy >/dev/null
  CREATED_PROXY=1
fi

echo "[$LABEL] ref $GIT_REF ($REF_SHA): $REF_SUBJECT"
echo "[$LABEL] project $PROJECT, target $BASE"

echo "[$LABEL] building images..."
compose build

echo "[$LABEL] starting stack..."
compose up -d --no-build

ready=0
for _ in $(seq 1 120); do
  if curl -fsS --max-time 2 "$BASE/api/healthz" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 1
done
if [ "$ready" != "1" ]; then
  echo "[$LABEL] backend did not become healthy at $BASE/api/healthz" >&2
  compose logs --tail=60 backend >&2 || true
  exit 1
fi
# Give SeaweedFS filer a moment to accept the first storage request.
sleep 2

# Seed helper: read the verification code from the DB after register/request.
cat > "$TMP_DIR/get-code.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
exec docker compose -p "$BENCH_PROJECT" \
  --env-file "$BENCH_ENV_FILE" \
  -f "$BENCH_WORKTREE/docker-compose.yml" \
  -f "$BENCH_OVERRIDE" \
  exec -T db psql -U "$BENCH_PGUSER" -d "$BENCH_PGDB" -tAc \
  "SELECT code FROM email_verifications WHERE email = '$BENCH_EMAIL'"
EOF
chmod +x "$TMP_DIR/get-code.sh"

COOKIE_JAR="$TMP_DIR/cookies.txt"
export BENCH_PROJECT="$PROJECT"
export BENCH_ENV_FILE="$WORKTREE/.env"
export BENCH_WORKTREE="$WORKTREE"
export BENCH_OVERRIDE="$OVERRIDE"
export BENCH_PGUSER="$PGUSER_BENCH"
export BENCH_PGDB="$PGDATABASE_BENCH"
export BENCH_EMAIL="$TEST_EMAIL"

echo "[$LABEL] seeding $NUM_BOOKS books (${BOOK_SIZE_MB} MB each)..."
TEST_EMAIL="$TEST_EMAIL" \
TEST_PASSWORD="$TEST_PASSWORD" \
API_BASE="$BASE/api" \
NUM_BOOKS="$NUM_BOOKS" \
BOOK_SIZE_MB="$BOOK_SIZE_MB" \
COOKIE_JAR_OUT="$COOKIE_JAR" \
VERIFICATION_CODE_CMD="$TMP_DIR/get-code.sh" \
  "$SCRIPT_DIR/seed.sh"

sample_stats() {
  local out="$1"
  while true; do
    local ids
    ids="$(docker ps -q --filter "label=com.docker.compose.project=$PROJECT" 2>/dev/null || true)"
    if [ -n "$ids" ]; then
      # shellcheck disable=SC2086
      docker stats --no-stream --format '{{.Name}}|{{.CPUPerc}}|{{.MemUsage}}' $ids >>"$out" 2>/dev/null || true
      echo "--" >>"$out"
    fi
    sleep 2
  done
}

mkdir -p "$OUT_DIR"
RUNS_TSV="$TMP_DIR/runs.tsv"
: > "$RUNS_TSV"

for scenario in library download login; do
  for run in 1 2 3; do
    summary_json="$OUT_DIR/${DATE_UTC}-${LABEL}-${scenario}-run${run}.json"
    stats_log="$TMP_DIR/stats-${scenario}-${run}.log"
    : > "$stats_log"
    rm -f "$summary_json"

    tx_before="$(psql_query 'SELECT xact_commit FROM pg_stat_database WHERE datname = current_database();' | tr -d '[:space:]')"
    sample_stats "$stats_log" &
    STATS_PID=$!

    echo "[$LABEL] k6 $scenario.js run $run/3..."
    set +e
    case "$scenario" in
      library)
        "$K6_BIN" run --summary-export="$summary_json" \
          -e BASE="$BASE" -e COOKIE_JAR="$COOKIE_JAR" \
          "$SCRIPT_DIR/library.js"
        k6_status=$?
        ;;
      download)
        "$K6_BIN" run --summary-export="$summary_json" \
          -e BASE="$BASE" -e COOKIE_JAR="$COOKIE_JAR" \
          "$SCRIPT_DIR/download.js"
        k6_status=$?
        ;;
      login)
        "$K6_BIN" run --summary-export="$summary_json" \
          -e BASE="$BASE" -e EMAIL="$TEST_EMAIL" -e PASSWORD="$TEST_PASSWORD" \
          "$SCRIPT_DIR/login.js"
        k6_status=$?
        ;;
    esac
    set -e

    kill "$STATS_PID" 2>/dev/null || true
    wait "$STATS_PID" 2>/dev/null || true
    STATS_PID=""

    tx_after="$(psql_query 'SELECT xact_commit FROM pg_stat_database WHERE datname = current_database();' | tr -d '[:space:]')"

    if [ ! -s "$summary_json" ]; then
      echo "[$LABEL] k6 did not write $summary_json (exit $k6_status)" >&2
      exit 1
    fi
    if [ "$k6_status" -ne 0 ]; then
      echo "[$LABEL] warning: k6 $scenario run $run exited $k6_status (threshold failure recorded)" >&2
    fi

    printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
      "$scenario" "$run" "$summary_json" "$stats_log" "$tx_before" "$tx_after" "$k6_status" >> "$RUNS_TSV"
  done
done

OUT_MD="$OUT_DIR/${DATE_UTC}-${LABEL}.md"
REPORT_ARGS=(
  --label "$LABEL"
  --ref "$GIT_REF"
  --sha "$REF_SHA"
  --subject "$REF_SUBJECT"
  --date "$DATE_UTC"
  --runs-tsv "$RUNS_TSV"
  --out-md "$OUT_MD"
  --k6-version "$K6_VERSION"
  --base "$BASE"
  --num-books "$NUM_BOOKS"
  --book-size-mb "$BOOK_SIZE_MB"
  --email "$TEST_EMAIL"
)
if [ -n "$HARNESS_PATCH" ]; then
  REPORT_ARGS+=(--harness-patch "$HARNESS_PATCH")
fi
python3 "$SCRIPT_DIR/bench_report.py" "${REPORT_ARGS[@]}"

echo "[$LABEL] done: $OUT_MD"
