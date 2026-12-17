#!/usr/bin/env bash
# seed.sh - Create a test user and upload N generated EPUBs through the API.
# Credentials come from environment variables (never committed).

set -euo pipefail

# Required env vars:
#   TEST_EMAIL       - email for test user
#   TEST_PASSWORD    - password for test user (min 8 chars, max 72)
#   API_BASE         - base URL for API (e.g., http://localhost:4353/api)
#   NUM_BOOKS        - number of EPUBs to upload (default: 10)
#   BOOK_SIZE_MB     - size of each EPUB in MB (default: 1)
# Optional env vars:
#   VERIFICATION_CODE      - use this code directly (default)
#   VERIFICATION_CODE_CMD  - command run after /register/request to obtain the
#                            code from the database (dev/testing)
#   COOKIE_JAR_OUT         - keep the logged-in cookie jar at this path

: "${TEST_EMAIL:?set TEST_EMAIL}"
: "${TEST_PASSWORD:?set TEST_PASSWORD}"
: "${API_BASE:?set API_BASE (e.g. http://localhost:4353/api)}"
NUM_BOOKS="${NUM_BOOKS:-10}"
BOOK_SIZE_MB="${BOOK_SIZE_MB:-1}"

if [ -n "${COOKIE_JAR_OUT:-}" ]; then
  COOKIE_JAR="$COOKIE_JAR_OUT"
  mkdir -p "$(dirname "$COOKIE_JAR")"
  : > "$COOKIE_JAR"
else
  COOKIE_JAR=$(mktemp)
  trap 'rm -f "$COOKIE_JAR"' EXIT
fi

echo "=== Seeding test user: $TEST_EMAIL ==="

# 1. Request verification code
echo "Requesting verification code..."
request_status=$(curl -s -c "$COOKIE_JAR" -X POST "$API_BASE/register/request" \
  -d "mail=$TEST_EMAIL" \
  -d "password=$TEST_PASSWORD" \
  -o /dev/null -w "%{http_code}")
echo "register/request HTTP $request_status"
# In dev the mail sender is often a dummy key: the code row is stored but the
# request still returns 400, so a non-2xx here is not necessarily fatal.

# 2. Obtain the verification code from the environment, or by running a helper
#    command (e.g. a psql query against the dev database) after the request.
if [ -z "${VERIFICATION_CODE:-}" ] && [ -n "${VERIFICATION_CODE_CMD:-}" ]; then
  VERIFICATION_CODE="$("${SHELL:-/bin/bash}" -c "$VERIFICATION_CODE_CMD" | tr -d '[:space:]')"
  if [ -z "$VERIFICATION_CODE" ]; then
    echo "VERIFICATION_CODE_CMD returned no code" >&2
    exit 1
  fi
fi
if [ -z "${VERIFICATION_CODE:-}" ]; then
  cat >&2 <<EOF
register/request returned HTTP $request_status and no verification code was
provided. Check the email, then submit the code manually with:
  curl -b "$COOKIE_JAR" -X POST "$API_BASE/register/verify" -d "mail=$TEST_EMAIL" -d "code=XXXXX"
Or set VERIFICATION_CODE, or VERIFICATION_CODE_CMD to read it from the database.
EOF
  exit 1
fi

verify_status=$(curl -s -b "$COOKIE_JAR" -X POST "$API_BASE/register/verify" \
  -d "mail=$TEST_EMAIL" -d "code=$VERIFICATION_CODE" \
  -o /dev/null -w "%{http_code}")
echo "Verify HTTP $verify_status"
if [ "$verify_status" != "200" ]; then
  echo "verification failed (HTTP $verify_status)" >&2
  exit 1
fi

# 3. Login to get cookies
echo "Logging in..."
login_status=$(curl -s -c "$COOKIE_JAR" -X POST "$API_BASE/login" \
  -d "mail=$TEST_EMAIL" -d "password=$TEST_PASSWORD" \
  -o /dev/null -w "%{http_code}")
echo "Login HTTP $login_status"
if [ "$login_status" != "204" ]; then
  echo "login failed (HTTP $login_status)" >&2
  exit 1
fi

# 4. Generate and upload EPUBs
BOOK_SIZE=$((BOOK_SIZE_MB * 1024 * 1024))
for i in $(seq 1 "$NUM_BOOKS"); do
  EPUB_FILE="/tmp/test-book-$i.epub"
  echo "Generating $EPUB_FILE (${BOOK_SIZE_MB}MB)..."
  python3 "$(dirname "$0")/make_epub.py" "$EPUB_FILE" "$BOOK_SIZE"

  echo "Uploading book $i/$NUM_BOOKS..."
  upload_status=$(curl -s -b "$COOKIE_JAR" -X POST "$API_BASE/protected/upload" \
    -F "file=@$EPUB_FILE" \
    -o /dev/null -w "%{http_code}")
  echo "Upload HTTP $upload_status"
  if [ "$upload_status" != "200" ]; then
    rm -f "$EPUB_FILE"
    echo "upload failed (HTTP $upload_status)" >&2
    exit 1
  fi

  rm -f "$EPUB_FILE"
done

echo "=== Seeding complete: $NUM_BOOKS books uploaded ==="