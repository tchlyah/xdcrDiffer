#!/bin/bash
# CB init: create travel-sample-isgr bucket + inventory scope/collections,
# sync_gateway RBAC user, and set alternate address so DCP works from the host.
set -euo pipefail

CB_URL="http://couchbase:8091"
CB_USER="Administrator"
CB_PASS="password"
BUCKET="travel-sample-isgr"
SGW_USER="sync_gateway"
SGW_PASS="password"

curl_check() {
  local desc="$1"; shift
  local expected="$1"; shift
  local status
  status=$(curl -s -o /tmp/cb_out.txt -w "%{http_code}" "$@")
  echo "  [${desc}] HTTP ${status}"
  cat /tmp/cb_out.txt; echo
  case "$status" in
    $expected|409|200|201|202) return 0 ;;
    *) echo "FAIL: ${desc} returned HTTP ${status}"; return 1 ;;
  esac
}

echo "=== Waiting for Couchbase REST API ==="
until curl -sf -u "${CB_USER}:${CB_PASS}" "${CB_URL}/pools/default" > /dev/null 2>&1; do
  echo "  not ready, retrying in 3s..."
  sleep 3
done
echo "Couchbase ready."

echo ""
echo "=== Setting alternate address (127.0.0.1) for host DCP access ==="
curl_check "alternate-addr" "200" \
  -u "${CB_USER}:${CB_PASS}" \
  -X PUT "${CB_URL}/node/controller/setupAlternateAddresses/external" \
  -d "hostname=127.0.0.1" \
  -d "kv=11210" \
  -d "kvSSL=11207" \
  -d "mgmt=8091" \
  -d "mgmtSSL=18091" \
  -d "capi=8092" \
  -d "capiSSL=18092"

echo ""
echo "=== Creating bucket: ${BUCKET} ==="
if curl -sf -u "${CB_USER}:${CB_PASS}" "${CB_URL}/pools/default/buckets/${BUCKET}" > /dev/null 2>&1; then
  echo "  bucket ${BUCKET} already exists, skipping"
else
  curl_check "bucket-create" "202" \
    -u "${CB_USER}:${CB_PASS}" \
    -X POST "${CB_URL}/pools/default/buckets" \
    -d "name=${BUCKET}&bucketType=couchbase&ramQuotaMB=200&replicaNumber=0&flushEnabled=1&durabilityMinLevel=none"

  echo "Waiting for bucket to be ready..."
  sleep 8
  until curl -sf -u "${CB_USER}:${CB_PASS}" \
      "${CB_URL}/pools/default/buckets/${BUCKET}" > /dev/null 2>&1; do
    echo "  bucket not ready yet..."
    sleep 3
  done
  echo "Bucket ready."
fi

echo ""
echo "=== Creating inventory scope in ${BUCKET} ==="
SCOPES_URL="${CB_URL}/pools/default/buckets/${BUCKET}/scopes"
if curl -sf -u "${CB_USER}:${CB_PASS}" "${SCOPES_URL}" \
    | grep -q '"inventory"' 2>/dev/null; then
  echo "  inventory scope already exists, skipping"
else
  curl_check "inventory-scope" "200" \
    -u "${CB_USER}:${CB_PASS}" \
    -X POST "${SCOPES_URL}" \
    -d "name=inventory"
fi

echo ""
echo "=== Creating inventory collections in ${BUCKET} ==="
COLS_URL="${SCOPES_URL}/inventory/collections"
for col in airline airport route landmark hotel; do
  if curl -sf -u "${CB_USER}:${CB_PASS}" "${SCOPES_URL}" \
      | grep -q "\"${col}\"" 2>/dev/null; then
    echo "  collection inventory.${col} already exists, skipping"
  else
    curl_check "col-${col}" "200" \
      -u "${CB_USER}:${CB_PASS}" \
      -X POST "${COLS_URL}" \
      -d "name=${col}"
  fi
done

echo ""
echo "=== Creating sync_gateway RBAC user ==="
curl_check "rbac-user" "200" \
  -u "${CB_USER}:${CB_PASS}" \
  -X PUT "${CB_URL}/settings/rbac/users/local/${SGW_USER}" \
  --data-urlencode "password=${SGW_PASS}" \
  --data-urlencode "roles=mobile_sync_gateway[*]"

echo ""
echo "=== CB init complete ==="
