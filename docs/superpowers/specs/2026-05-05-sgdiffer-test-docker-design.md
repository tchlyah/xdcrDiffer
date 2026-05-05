# SGDiffer Test Docker Compose — Design

**Date:** 2026-05-05
**Status:** Approved

## Goal

Provide a ready-to-use `docker compose up` environment in `docker/sgdiffer-test/` that:
- Runs a Couchbase Server with `travel-sample` (pre-loaded) and `travel-sample-isgr` (mirrored structure)
- Runs a single Sync Gateway 3.3.x instance with two databases connected to those buckets
- Configures a continuous ISGR push replication from `ts` → `ts-isgr`
- Exposes CB ports so `sgDiffer` can be invoked directly from the host against both buckets

## Service Topology

Four services in a linear dependency chain:

```
couchbase ──healthy──► cb-init ──completed──► sync-gateway ──healthy──► sgw-init
```

| Service | Image | Role | Host Ports |
|---|---|---|---|
| `couchbase` | `couchbase/server-sandbox:7.6.10` | CB cluster with travel-sample pre-loaded | 8091-8096, 11210 |
| `cb-init` | `dwdraju/alpine-curl-jq` | One-shot init: bucket + scope/collections + RBAC user | — |
| `sync-gateway` | `couchbase/sync-gateway:3.3.4-enterprise` | Single SGW with two databases | 4984-4986 |
| `sgw-init` | `dwdraju/alpine-curl-jq` | One-shot init: create SGW databases + ISGR replication | — |

Single bridge network `sgdiffer-net`; all containers address each other by service name.

## Couchbase Init (`cb-init`)

Script: `cb-init/init.sh`

1. Poll until CB Admin API responds (`:8091/pools`)
2. Create `travel-sample-isgr` bucket via REST — `couchbase` type, 1024 MB RAM, 0 replicas, flush enabled
3. Create `inventory` scope on `travel-sample-isgr`
4. Create 5 collections under `inventory`: `airline`, `airport`, `hotel`, `landmark`, `route`
5. Create `sync_gateway` RBAC user with role `mobile_sync_gateway[*]` covering both buckets

All steps are idempotent (HTTP 200/409 both treated as success).

Credentials used: `Administrator` / `password` (sandbox defaults).

## Sync Gateway Config

Bootstrap config at `sgw/config.json`:

```json
{
  "bootstrap": {
    "server": "couchbase://couchbase",
    "username": "sync_gateway",
    "password": "password",
    "server_tls_skip_verify": true,
    "use_tls_server": false
  },
  "api": {
    "admin_interface": ":4985",
    "public_interface": ":4984",
    "metrics_interface": ":4986",
    "admin_interface_authentication": false
  },
  "logging": {
    "console": { "log_level": "info", "log_keys": ["HTTP", "CRUD", "Replicate"] }
  }
}
```

Mounted into SGW container at `/etc/sync_gateway/config.json`.

## SGW Databases & ISGR (`sgw-init`)

Script: `sgw/init.sh` (mounted into the `sgw-init` container)

### Database `ts` → `travel-sample`

```json
{
  "bucket": "travel-sample",
  "num_index_replicas": 0,
  "allow_conflicts": false,
  "enable_shared_bucket_access": true,
  "scopes": {
    "_default": {
      "collections": {
        "_default": { "sync": "function(doc,oldDoc,meta){channel('all');}" }
      }
    },
    "inventory": {
      "collections": {
        "airline":  { "sync": "function(doc,oldDoc,meta){channel('all');}" },
        "airport":  { "sync": "function(doc,oldDoc,meta){channel('all');}" },
        "hotel":    { "sync": "function(doc,oldDoc,meta){channel('all');}" },
        "landmark": { "sync": "function(doc,oldDoc,meta){channel('all');}" },
        "route":    { "sync": "function(doc,oldDoc,meta){channel('all');}" }
      }
    }
  }
}
```

### Database `ts-isgr` → `travel-sample-isgr`

Identical scope/collection structure, bucket set to `travel-sample-isgr`.

### ISGR Replication

Created via `PUT :4985/ts/_replication/ts-to-ts-isgr`:

```json
{
  "remote": "http://localhost:4984/ts-isgr",
  "direction": "push",
  "continuous": true,
  "collections_enabled": true
}
```

`collections_enabled: true` auto-maps same-named collections — no manual per-collection mapping needed.

Script is idempotent (409 on existing database or replication treated as success).

## Directory Layout

```
docker/
└── sgdiffer-test/
    ├── docker-compose.yml
    ├── cb-init/
    │   └── init.sh
    ├── sgw/
    │   ├── config.json
    │   └── init.sh
    └── README.md
```

No custom Dockerfiles. Init scripts mount as volumes into `dwdraju/alpine-curl-jq`. SGW config mounts into the official SGW image.

## Collections Coverage

| Scope | Collection | In `travel-sample` | In `travel-sample-isgr` | SGW mapped |
|---|---|---|---|---|
| `_default` | `_default` | ✓ (pre-loaded docs) | ✓ (created by CB) | ✓ |
| `inventory` | `airline` | ✓ | ✓ | ✓ |
| `inventory` | `airport` | ✓ | ✓ | ✓ |
| `inventory` | `hotel` | ✓ | ✓ | ✓ |
| `inventory` | `landmark` | ✓ | ✓ | ✓ |
| `inventory` | `route` | ✓ | ✓ | ✓ |
| `tenant_agent_*` | various | ✓ | — | — (out of scope) |

Covers both test scenarios: default collection and named collections.

## sgDiffer Invocation

After `docker compose up` completes (all `sgw-init` logs show success), wait ~30s for ISGR to replicate, then:

```sh
cd /path/to/xdcrDiffer

./sgDiffer \
  -sourceURL localhost:8091 \
  -sourceBucket travel-sample \
  -sourceUser Administrator \
  -sourcePassword password \
  -targetURL localhost:8091 \
  -targetBucket travel-sample-isgr \
  -targetUser Administrator \
  -targetPassword password
```

## Constraints

- SGW version: 3.3.4-enterprise (latest 3.3.x). Do not upgrade to SG 4.x.
- CB version: server-sandbox 7.6.10 — cluster already initialized, `cb-init` must NOT call `cluster-init`.
- RBAC user `sync_gateway` must have `mobile_sync_gateway[*]` on both buckets before SGW starts.
- Named scopes/collections on `travel-sample-isgr` must exist before SGW database creation (SGW does not auto-create named scopes).
