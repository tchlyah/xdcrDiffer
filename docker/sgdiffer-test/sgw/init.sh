#!/bin/bash
# SGW init: create 4 databases (_default and inventory scopes for each bucket),
# then start 2 continuous ISGR push replications.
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

db_json_default() {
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

db_json_inventory() {
  local bucket="$1"
  cat <<EOF
{
  "bucket": "${bucket}",
  "num_index_replicas": 0,
  "allow_conflicts": false,
  "enable_shared_bucket_access": true,
  "import_docs": true,
  "scopes": {
    "inventory": {
      "collections": {
        "airline":  { "sync": "${SYNC_FUNC}" },
        "airport":  { "sync": "${SYNC_FUNC}" },
        "route":    { "sync": "${SYNC_FUNC}" },
        "landmark": { "sync": "${SYNC_FUNC}" },
        "hotel":    { "sync": "${SYNC_FUNC}" }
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
  -d "$(db_json_default "travel-sample")"

echo ""
echo "=== Creating SGW database: ts-inventory -> travel-sample (inventory.*) ==="
curl_check "db-ts-inventory" \
  -X PUT "${SGW_ADMIN}/ts-inventory/" \
  -H "Content-Type: application/json" \
  -d "$(db_json_inventory "travel-sample")"

echo ""
echo "=== Creating SGW database: ts-isgr -> travel-sample-isgr (_default._default) ==="
curl_check "db-ts-isgr" \
  -X PUT "${SGW_ADMIN}/ts-isgr/" \
  -H "Content-Type: application/json" \
  -d "$(db_json_default "travel-sample-isgr")"

echo ""
echo "=== Creating SGW database: ts-isgr-inventory -> travel-sample-isgr (inventory.*) ==="
curl_check "db-ts-isgr-inventory" \
  -X PUT "${SGW_ADMIN}/ts-isgr-inventory/" \
  -H "Content-Type: application/json" \
  -d "$(db_json_inventory "travel-sample-isgr")"

echo ""
echo "=== Creating ISGR replication user on ts-isgr ==="
curl_check "isgr-user-default" \
  -X POST "${SGW_ADMIN}/ts-isgr/_user/" \
  -H "Content-Type: application/json" \
  -d '{"name":"replicator","password":"password","admin_channels":["*"]}'

echo ""
echo "=== Creating ISGR replication user on ts-isgr-inventory ==="
curl_check "isgr-user-inventory" \
  -X POST "${SGW_ADMIN}/ts-isgr-inventory/_user/" \
  -H "Content-Type: application/json" \
  -d '{"name":"replicator","password":"password","admin_channels":["*"]}'

echo ""
echo "=== Starting ISGR replication: ts -> ts-isgr (_default._default) ==="
curl_check "isgr-default" \
  -X PUT "${SGW_ADMIN}/ts/_replication/ts-to-ts-isgr" \
  -H "Content-Type: application/json" \
  -d '{
    "remote": "http://replicator:password@localhost:4984/ts-isgr",
    "direction": "push",
    "continuous": true,
    "collections_enabled": true
  }'

echo ""
echo "=== Starting ISGR replication: ts-inventory -> ts-isgr-inventory (inventory.*) ==="
curl_check "isgr-inventory" \
  -X PUT "${SGW_ADMIN}/ts-inventory/_replication/ts-inventory-to-ts-isgr-inventory" \
  -H "Content-Type: application/json" \
  -d '{
    "remote": "http://replicator:password@localhost:4984/ts-isgr-inventory",
    "direction": "push",
    "continuous": true,
    "collections_enabled": true
  }'

echo ""
echo "=== SGW init complete ==="
echo "    Replications running:"
echo "      ts -> ts-isgr (_default._default)"
echo "      ts-inventory -> ts-isgr-inventory (inventory.*)"
echo "    Wait ~60s before running sgDiffer."
