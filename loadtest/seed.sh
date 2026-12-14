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

: "${TEST_EMAIL:?set TEST_EMAIL}"
: "${TEST_PASSWORD:?set TEST_PASSWORD}"
: "${API_BASE:?set API_BASE (e.g. http://localhost:4353/api)}"
NUM_BOOKS="${NUM_BOOKS:-10}"
BOOK_SIZE_MB="${BOOK_SIZE_MB:-1}"

COOKIE_JAR=$(mktemp)
trap 'rm -f "$COOKIE_JAR"' EXIT

echo "=== Seeding test user: $TEST_EMAIL ==="

# 1. Request verification code
echo "Requesting verification code..."
curl -s -c "$COOKIE_JAR" -X POST "$API_BASE/register/request" \
  -d "mail=$TEST_EMAIL" \
  -d "password=$TEST_PASSWORD" \
  -o /dev/null -w "HTTP %{http_code}\n"

# 2. Wait for email (in dev, we can't easily get the code; manual step needed)
echo "IMPORTANT: Check email for verification code, then run:"
echo "  curl -b $COOKIE_JAR -X POST \"$API_BASE/register/verify\" -d \"mail=$TEST_EMAIL\" -d \"code=XXXXX\""
echo "Or set VERIFICATION_CODE env var to automate:"
if [ -n "${VERIFICATION_CODE:-}" ]; then
  curl -s -b "$COOKIE_JAR" -X POST "$API_BASE/register/verify" \
    -d "mail=$TEST_EMAIL" -d "code=$VERIFICATION_CODE" \
    -o /dev/null -w "Verify HTTP %{http_code}\n"
else
  echo "Skipping verification (no VERIFICATION_CODE provided)."
  exit 1
fi

# 3. Login to get cookies
echo "Logging in..."
curl -s -c "$COOKIE_JAR" -X POST "$API_BASE/login" \
  -d "mail=$TEST_EMAIL" -d "password=$TEST_PASSWORD" \
  -o /dev/null -w "Login HTTP %{http_code}\n"

# 4. Generate and upload EPUBs
BOOK_SIZE=$((BOOK_SIZE_MB * 1024 * 1024))
for i in $(seq 1 "$NUM_BOOKS"); do
  EPUB_FILE="/tmp/test-book-$i.epub"
  echo "Generating $EPUB_FILE (${BOOK_SIZE_MB}MB)..."
  python3 "$(dirname "$0")/make_epub.py" "$EPUB_FILE" "$BOOK_SIZE"

  echo "Uploading book $i/$NUM_BOOKS..."
  curl -s -b "$COOKIE_JAR" -X POST "$API_BASE/protected/upload" \
    -F "file=@$EPUB_FILE" \
    -o /dev/null -w "Upload HTTP %{http_code}\n"

  rm -f "$EPUB_FILE"
done

echo "=== Seeding complete: $NUM_BOOKS books uploaded ==="