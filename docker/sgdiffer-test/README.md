# SGDiffer Test Environment

Docker Compose setup for testing `sgDiffer` with Sync Gateway ISGR.

## What it provisions

| Component | Detail |
|---|---|
| Couchbase Server | `server-sandbox:7.6.10` — `Administrator` / `password` — admin `:8091` |
| `travel-sample` | Pre-loaded (~32k docs in `_default._default`) |
| `travel-sample-isgr` | Created by init — receives ISGR-replicated docs |
| Sync Gateway | `3.3.4-enterprise` — admin `:4985`, public `:4984` |
| SGW DB `ts` | Connects to `travel-sample`, maps `_default._default` |
| SGW DB `ts-isgr` | Connects to `travel-sample-isgr`, maps `_default._default` |
| ISGR | Continuous push replication `ts` → `ts-isgr` |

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

## ISGR control

Check status:
```sh
curl -s http://localhost:4985/ts/_replicationStatus/ts-to-ts-isgr
```

Stop replication (to create a diverged state for testing):
```sh
curl -s -X PUT "http://localhost:4985/ts/_replicationStatus/ts-to-ts-isgr?action=stop"
```

Start replication again:
```sh
curl -s -X PUT "http://localhost:4985/ts/_replicationStatus/ts-to-ts-isgr?action=start"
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
