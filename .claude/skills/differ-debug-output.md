---
name: differ-debug-output
description: Interpret xdcrDiffer output files and decrypt encrypted files. Use when analyzing differ results, understanding collection ID mappings, or decrypting .enc output.
---

# differ-debug-output

## Output files location

All under `outputs/mutationDiff/` after a completed run.

## File: `mutationDiffDetails`

JSON with three top-level keys. Collection IDs are integers.

```json
{
  "Mismatch": {
    "<srcCollectionId>": { "<docKey>": { "Value": "<base64 body sha512>", "Flags": 0, "Datatype": 1, "Cas": ... } }
  },
  "MissingFromSource": {
    "<srcCollectionId>": { "<docKey>": { ... } }
  },
  "MissingFromTarget": {
    "<tgtCollectionId>": { "<docKey>": { ... } }
  }
}
```

**Collection ID semantics:**
- `Mismatch` key → source collection ID
- `MissingFromTarget` key → target collection ID where doc *should* be
- `MissingFromSource` key → source collection ID

Pretty-print: `cat outputs/mutationDiff/mutationDiffDetails | python3 -m json.tool | head -60`

## File: `mutationDiffColIdMapping`

Maps integer collection IDs to human-readable scope/collection names. Cross-reference with `mutationDiffDetails` keys.

## File: `mutationMigrationDetails` (migration mode only)

Maps doc key → list of migration filter indexes that matched.

```json
{ "docKey": [0, 1], "otherDocKey": [0, 2] }
```

Read the filter index order from `xdcrDiffer.log`:
```
INFO GOXDCR.xdcrDiffTool: 0 : type="brewery" -> S3.col3
INFO GOXDCR.xdcrDiffTool: 1 : country == "Canada" AND type="brewery" -> S3.col1
```
A doc in index [0,1] replicated to both `S3.col3` and `S3.col1`.

## File: `diffKeysWithError`

Keys where async GET verification failed. Common causes: network timeout, auth error, key genuinely missing. Not the same as confirmed missing.

## Manifests

```bash
cat outputs/source/diffTool_manifest | python3 -m json.tool
cat outputs/target/diffTool_manifest | python3 -m json.tool
```

## Decrypt encrypted output files

Encrypted files have `.enc` suffix. Decrypt to stdout:

```bash
./xdcrDiffer -encryptionPassphrase -decrypt outputs/mutationDiff/mutationDiffDetails.enc
# Prompts for passphrase, writes decrypted content to stdout
# Pipe to file or json.tool as needed
```

## Common false positive patterns

- Doc appears in `MissingFromTarget` but XDCR replication is ongoing → run verifyDiffKeys phase or wait and re-run
- Large `MissingFromSource` count → tombstones not purged; run compaction first
- `Mismatch` with same key on both sides → CAS or flags differ; likely in-flight mutation during DCP capture
