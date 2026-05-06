# SGDiffer Test Environment

Docker Compose setup for testing `sgDiffer` with Sync Gateway ISGR.

## What it provisions

| Component | Detail |
|---|---|
| Couchbase Server | `server-sandbox:7.6.10` — `Administrator` / `password` — admin `:8091` |
| `travel-sample` | Pre-loaded (~32k docs in `_default._default` + `inventory.*`) |
| `travel-sample-isgr` | Created by init — `_default._default` + `inventory.*` scope/collections |
| Sync Gateway | `3.3.4-enterprise` — admin `:4985`, public `:4984` |
| SGW DB `ts` | Connects to `travel-sample`, maps `_default._default` |
| SGW DB `ts-inventory` | Connects to `travel-sample`, maps `inventory.*` |
| SGW DB `ts-isgr` | Connects to `travel-sample-isgr`, maps `_default._default` |
| SGW DB `ts-isgr-inventory` | Connects to `travel-sample-isgr`, maps `inventory.*` |
| ISGR (default) | Continuous push `ts` → `ts-isgr` (`_default._default`) |
| ISGR (inventory) | Continuous push `ts-inventory` → `ts-isgr-inventory` (`inventory.*`) |

SG 3.3.x supports one named scope per database — hence the two-database-pair design.

## Prerequisites

- Docker + Docker Compose v2
- `sgDiffer` binary built (from repo root):
  ```sh
  go build -o sgdiff-bin ./cmd/sgDiffer
  ```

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

Wait ~60s after `sgw-init` finishes for ISGR to replicate documents.

**Diff `_default._default` scope:**
```sh
./sgdiff-bin \
  -sourceURL localhost:8091 -sourceBucket travel-sample \
  -sourceUser Administrator -sourcePassword password \
  -sourceScope _default -sourceCollection _default \
  -targetURL localhost:8091 -targetBucket travel-sample-isgr \
  -targetUser Administrator -targetPassword password \
  -targetScope _default -targetCollection _default
```

**Diff entire `inventory` scope (all 5 collections):**
```sh
./sgdiff-bin \
  -sourceURL localhost:8091 -sourceBucket travel-sample \
  -sourceUser Administrator -sourcePassword password \
  -sourceScope inventory \
  -targetURL localhost:8091 -targetBucket travel-sample-isgr \
  -targetUser Administrator -targetPassword password \
  -targetScope inventory
```

Omitting `-sourceCollection`/`-targetCollection` streams all collections in the specified scope. To target a single collection, add `-sourceCollection airline` (for example).

A scope filter is required — without it, the DCP stream covers all seqnos across all collections and the source phase stalls on high-seqno vbuckets.

Results are written to `outputs/sg-mutationDiff/`.

## ISGR control

**_default scope replication:**
```sh
# status
curl -s http://localhost:4985/ts/_replicationStatus/ts-to-ts-isgr
# stop
curl -s -X PUT "http://localhost:4985/ts/_replicationStatus/ts-to-ts-isgr?action=stop"
# start
curl -s -X PUT "http://localhost:4985/ts/_replicationStatus/ts-to-ts-isgr?action=start"
```

**inventory scope replication:**
```sh
# status
curl -s http://localhost:4985/ts-inventory/_replicationStatus/ts-inventory-to-ts-isgr-inventory
# stop
curl -s -X PUT "http://localhost:4985/ts-inventory/_replicationStatus/ts-inventory-to-ts-isgr-inventory?action=stop"
# start
curl -s -X PUT "http://localhost:4985/ts-inventory/_replicationStatus/ts-inventory-to-ts-isgr-inventory?action=start"
```

## Testing diverged state

To test that sgDiffer catches a real mismatch:

1. Stop ISGR (see above)
2. Mutate a document on the source via SGW so SG imports a new rev:
   ```sh
   # GET the current doc (to obtain the SG rev for the PUT)
   curl -s http://localhost:4984/ts/airline_10

   # PUT an updated body (replace <rev> with the rev returned above)
   curl -s -X PUT http://localhost:4984/ts/airline_10 \
     -H "Content-Type: application/json" \
     -d '{"rev":"<rev>","type":"airline","name":"Test Airline (modified)"}'
   ```
3. Verify `_sync.rev` differs between source and target:
   ```sh
   # Source rev (field: _sync.rev in the xattr, exposed by SGW as "rev")
   curl -s "http://localhost:4985/ts/airline_10" | grep '"rev"'

   # Target rev
   curl -s "http://localhost:4985/ts-isgr/airline_10" | grep '"rev"'
   ```
4. Clean old outputs and run sgDiffer:
   ```sh
   rm -rf outputs/
   ./sgdiff-bin \
     -sourceURL localhost:8091 -sourceBucket travel-sample \
     -sourceUser Administrator -sourcePassword password \
     -targetURL localhost:8091 -targetBucket travel-sample-isgr \
     -targetUser Administrator -targetPassword password
   ```
5. Results in `outputs/sg-mutationDiff/` — `airline_10` should appear as a mismatch.
6. Start ISGR again when done.

## Stop

```sh
docker compose -f docker/sgdiffer-test/docker-compose.yml down
```
