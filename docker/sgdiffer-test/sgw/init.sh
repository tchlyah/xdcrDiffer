#!/bin/bash
# SGW init: create ts and ts-isgr databases (_default scope only),
# then start continuous ISGR push replication ts -> ts-isgr.
set -euo pipefail

SGW_ADMIN="http://sync-gateway:4985"
SYNC_FUNC='function(doc,oldDoc,meta){channel(\"all\");}'

curl_check() {
  local desc="$1"; shift
  local status
  status=$(curl -s -o /tmp/sgw_out.txt -w "%{http_code}" "$@")
  echo "  [${desc}] HTTP ${status}"
  cat /tmp/sgw_out.txt; echo
  case "$status" in
    200|201|409) return 0 ;;
    *) echo "FAIL: ${desc} returned HTTP ${status}"; return 1 ;;
  esac
}

db_json() {
  local bucket="$1"
  cat <<EOF
{
  "bucket": "${bucket}",
  "num_index_replicas": 0,
  "allow_conflicts": false,
  "enable_shared_bucket_access": true,
  "import_docs": true,
  "scopes": {
    "_default": {
      "collections": {
        "_default": { "sync": "${SYNC_FUNC}" }
      }
    }
  }
}
EOF
}

echo "=== Waiting for Sync Gateway admin API ==="
until curl -sf "${SGW_ADMIN}/" > /dev/null 2>&1; do
  echo "  not ready, retrying in 3s..."
  sleep 3
done
echo "Sync Gateway ready."

echo ""
echo "=== Creating SGW database: ts -> travel-sample (_default._default) ==="
curl_check "db-ts" \
  -X PUT "${SGW_ADMIN}/ts/" \
  -H "Content-Type: application/json" \
  -d "$(db_json "travel-sample")"

echo ""
echo "=== Creating SGW database: ts-isgr -> travel-sample-isgr (_default._default) ==="
curl_check "db-ts-isgr" \
  -X PUT "${SGW_ADMIN}/ts-isgr/" \
  -H "Content-Type: application/json" \
  -d "$(db_json "travel-sample-isgr")"

echo ""
echo "=== Creating ISGR replication user on ts-isgr ==="
curl_check "isgr-user" \
  -X POST "${SGW_ADMIN}/ts-isgr/_user/" \
  -H "Content-Type: application/json" \
  -d '{"name":"replicator","password":"password","admin_channels":["*"]}'

echo ""
echo "=== Starting ISGR replication: ts -> ts-isgr ==="
curl_check "isgr-replication" \
  -X PUT "${SGW_ADMIN}/ts/_replication/ts-to-ts-isgr" \
  -H "Content-Type: application/json" \
  -d '{
    "remote": "http://replicator:password@localhost:4984/ts-isgr",
    "direction": "push",
    "continuous": true,
    "collections_enabled": true
  }'

echo ""
echo "=== SGW init complete. ISGR running: ts -> ts-isgr (_default._default) ==="
echo "    Wait ~60s for ISGR to replicate travel-sample docs before running sgDiffer."
