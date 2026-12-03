#!/usr/bin/env bash
# NOTE: endpoints may be stale (missing /api prefix)
set -euo pipefail

API="http://localhost:8080"
EMAIL="${TEST_EMAIL:?set TEST_EMAIL in your environment}"
PASSWORD="${TEST_PASSWORD:?set TEST_PASSWORD in your environment}"

echo "1) Register"
curl -s -X POST \
  -d "mail=$EMAIL&password=$PASSWORD" \
  "$API/register" && echo -e "\n"

echo "2) Login"
TOKEN=$(curl -s -X POST \
  -d "mail=$EMAIL&password=$PASSWORD" \
  "$API/login" | jq -r .token)
echo "  → token: $TOKEN"

echo "3) Protected (valid token)"
curl -s -H "Authorization: Bearer $TOKEN" \
  "$API/protected" && echo -e "\n"

echo "4) Protected (invalid token)"
curl -s -H "Authorization: Bearer WRONG" \
  "$API/protected" && echo -e "\n"

echo "5) Logout (no-op, but should return 204)"
curl -i -X POST \
  -H "Authorization: Bearer $TOKEN" \
  "$API/logout" && echo -e "\n"
