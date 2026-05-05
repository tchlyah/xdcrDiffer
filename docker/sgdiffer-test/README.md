# SGDiffer Test Environment

Docker Compose setup for testing `sgDiffer` with Sync Gateway ISGR.

## What it provisions

| Component | Detail |
|---|---|
| Couchbase Server | `server-sandbox:7.6.10` — `Administrator` / `password` — admin `:8091` |
| `travel-sample` | Pre-loaded (~32k docs across `_default._default` + `inventory.*`) |
| `travel-sample-isgr` | Created by init — mirrors `inventory` scope/collections |
| Sync Gateway | `3.3.4-enterprise` — admin `:4985`, public `:4984` |
| SGW DB `ts` | Connects to `travel-sample`, maps `_default` + `inventory` |
| SGW DB `ts-isgr` | Connects to `travel-sample-isgr`, same schema |
| ISGR | Continuous push replication `ts` → `ts-isgr` |

## Prerequisites

- Docker + Docker Compose v2
- `sgDiffer` binary built: `go build -o sgDiffer ./cmd/sgDiffer` (from repo root)

## Start

```sh
docker compose -f docker/sgdiffer-test/docker-compose.yml up -d
```

Watch init progress:

```sh
docker compose -f docker/sgdiffer-test/docker-compose.yml logs -f cb-init sgw-init
```

Both init containers must exit successfully before running sgDiffer.

## Run sgDiffer

Wait ~60s after `sgw-init` finishes for ISGR to replicate documents, then:

```sh
./sgdiff-bin \
  -sourceURL localhost:8091 \
  -sourceBucket travel-sample \
  -sourceUser Administrator \
  -sourcePassword password \
  -sourceScope _default \
  -sourceCollection _default \
  -targetURL localhost:8091 \
  -targetBucket travel-sample-isgr \
  -targetUser Administrator \
  -targetPassword password \
  -targetScope _default \
  -targetCollection _default
```

`-sourceScope`/`-sourceCollection` and `-targetScope`/`-targetCollection` default to `_default`/`_default` and can be omitted. They are required for buckets (like `travel-sample`) that have named collections — without them, the DCP stream covers all seqnos across all collections and the source phase stalls on high-seqno vbuckets.

Results are written to `outputs/sg-mutationDiff/`.

## Verify ISGR replication status

```sh
curl -s http://localhost:4985/ts/_replicationStatus/ts-to-ts-isgr | python3 -m json.tool
```

## Stop

```sh
docker compose -f docker/sgdiffer-test/docker-compose.yml down
```
