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

The `runSGDiffer.sh` wrapper script at the repo root handles flag wiring, output directory setup, and logging.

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

Use `runSGDiffer.sh` from the repo root (handles binary lookup, output dirs, logging):

**Diff `_default._default` scope:**
```sh
./runSGDiffer.sh \
  -S localhost:8091 -s travel-sample      -U Administrator -P password \
  -T localhost:8091 -t travel-sample-isgr -V Administrator -Q password \
  --sourceScope _default --sourceCollection _default \
  --targetScope _default --targetCollection _default \
  -o outputs -c -w 10 -b 10 --timeout 60 --batchSize 100
```

**Diff entire `inventory` scope (all 5 collections):**
```sh
./runSGDiffer.sh \
  -S localhost:8091 -s travel-sample      -U Administrator -P password \
  -T localhost:8091 -t travel-sample-isgr -V Administrator -Q password \
  --sourceScope inventory --targetScope inventory \
  -o outputs -c -w 10 -b 10 --timeout 60 --batchSize 100
```

**Diff a single collection:**
```sh
./runSGDiffer.sh \
  -S localhost:8091 -s travel-sample      -U Administrator -P password \
  -T localhost:8091 -t travel-sample-isgr -V Administrator -Q password \
  --sourceScope inventory --sourceCollection airline \
  --targetScope inventory --targetCollection airline \
  -o outputs -c -w 10 -b 10 --timeout 60 --batchSize 100
```

Flag reference:

| Flag | Description |
|---|---|
| `-S` | Source ns_server `host:port` |
| `-s` | Source bucket |
| `-U` / `-P` | Source username / password |
| `-T` | Target ns_server `host:port` |
| `-t` | Target bucket |
| `-V` / `-Q` | Target username / password |
| `--sourceScope` / `--targetScope` | Scope to diff (default: `_default`) |
| `--sourceCollection` / `--targetCollection` | Single collection filter (omit for all in scope) |
| `-o` | Output directory (default: `outputs`) |
| `-c` | Clear output directory before run |
| `-d` | Enable debug logging |
| `-a` | Compare attachment digests |
| `-w` | Number of workers (default: 10) |
| `-b` | Number of file bins (default: 10) |
| `--timeout` | Verify GET timeout in seconds (default: 60) |
| `--batchSize` | Mutation verify batch size (default: 100) |

A scope filter is required — without it, the DCP stream covers all seqnos across all collections and the source phase stalls on high-seqno vbuckets.

Results are written to `<outputDir>/sg-mutationDiff/` and `<outputDir>/sg-fileDiff/`.
Log is written to `<outputDir>/sgDiffer.log`.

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
4. Run sgDiffer (`-c` clears old outputs automatically):
   ```sh
   ./runSGDiffer.sh \
     -S localhost:8091 -s travel-sample      -U Administrator -P password \
     -T localhost:8091 -t travel-sample-isgr -V Administrator -Q password \
     --sourceScope _default --sourceCollection _default \
     --targetScope _default --targetCollection _default \
     -o outputs -c
   ```
5. Results in `outputs/sg-mutationDiff/` — `airline_10` should appear as a mismatch.
6. Start ISGR again when done.

## Stop

```sh
docker compose -f docker/sgdiffer-test/docker-compose.yml down
```
