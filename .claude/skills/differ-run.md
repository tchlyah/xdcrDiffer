---
name: differ-run
description: Run xdcrDiffer with correct flags. Use when starting a diff run, choosing between YAML/CLI modes, enabling TLS, or enabling encryption-at-rest.
---

# differ-run

## Preferred entry point

Always use `runDiffer.sh`, not the binary directly. The script sets up `cbauth` env vars needed to reach metakv (replication spec, remote cluster reference, filtering rules).

## Modes

### YAML config (preferred)
```bash
./runDiffer.sh -y sampleConfig.yaml
```
Copy `sampleConfig.yaml` and fill in credentials. Never commit filled-in YAML.

### CLI flags
```bash
./runDiffer.sh \
  -u <username> \
  -p <password> \
  -h 127.0.0.1:9000 \          # ns_server address on local node
  -r <remoteClusterRefName> \   # must match name in CB UI
  -s <sourceBucket> \
  -t <targetBucket> \
  -c                            # use collections mapping
```

### With encryption-at-rest
```bash
./runDiffer.sh -x [other flags]
# Prompts twice for passphrase — never passed as flag
```

### With TLS
Requires:
1. Run on a Couchbase node in the source cluster (non-KV node is fine)
2. `-h 127.0.0.1:8091` (loopback to ns_server)
3. Remote cluster ref must have Full-Encryption configured in CB UI

Optional: add `-enforceTLS` to binary args to hard-fail if prerequisites are missing.

## Output layout

```
outputs/
  source/          # per-vbucket DCP capture files
  target/          # per-vbucket DCP capture files
  checkpoint/      # resume state (safe to delete to force full re-run)
  mutationDiff/
    mutationDiffDetails       # JSON: Mismatch / MissingFromSource / MissingFromTarget
    mutationDiffColIdMapping  # collection ID → name mapping
    mutationMigrationDetails  # migration multi-target hits (migration mode only)
    diffKeysWithError         # keys that errored during verification
```

## Phase flow

1. **DCP** — streams from both clusters, writes to `outputs/source/` and `outputs/target/`. Press Ctrl-C to skip to next phase early.
2. **Differ** — compares captured files, writes `diffKeys`
3. **verifyDiffKeys** — async GET on differing keys to eliminate in-transit false positives

## Tips

- Delete `outputs/checkpoint/` to force a full re-run from seq 0
- Recommended: compact both buckets and set metadata purge interval low before running
- Run on a non-KV node to avoid CPU impact on data service
- Encrypted output files get `.enc` suffix; use decrypt mode to read them (see `differ-debug-output` skill)
