# sgDiffer Design Spec

**Date:** 2026-05-04  
**Author:** Tayeb Chlyah  
**Status:** Approved for implementation  

---

## Problem

xdcrDiffer verifies data consistency between two clusters replicating via XDCR.
No equivalent tool exists for clusters replicating via Inter Sync Gateway Replication (ISGR).
This spec defines a new `sgDiffer` binary — same repo, minimal changes to existing code — that checks consistency at the Sync Gateway document layer.

---

## Scope

- **v1:** Pre-SG-4.0 only (rev ID comparison). No HLV.
- **Future:** 4.0+ HLV support via extension point defined here.
- No changes to any existing XDCR differ behaviour.

---

## Key Design Decisions

| Decision | Choice | Rationale |
|----------|--------|-----------|
| Binary | New `sgDiffer` binary, same repo | Clean separation; `main.go` untouched |
| DCP capture | Reuse existing DCP infrastructure | Only extraction logic differs |
| xattr delivery | Already enabled (`IncludeXAttrs: true` in `NewDCPFeedParams`) | No DCP config change needed |
| File differ | Shared via `DiffableEntry` interface (~15 line change) | ~85% code reuse |
| Mutation differ verify | New `SGMutationDiffer` (~200 lines) | goxdcr types too embedded in existing |
| Attachment comparison | Opt-in `--compareAttachments` flag | Zero overhead when disabled |
| Verify phase | Direct bucket GET (same as XDCR) | No SG admin credentials needed |
| Version support | pre-4.0 first; 4.0+ extension point built in | Ship working tool faster |

---

## Architecture

### Repo layout (new files only)

```
xdcrDiffer/
├── sgmain.go                        # new binary entry point
├── Makefile                         # add `build-sg` target
├── sgdcp/
│   └── SGDcpProcessor.go            # implements MutationProcessor; parses _sync xattr
├── sgdiffer/
│   ├── SGDiffer.go                  # SGEntry + readSGEntry; implements DiffableEntry
│   └── SGMutationDiffer.go          # async GET verify; ~200 lines
└── docs/superpowers/specs/
    └── 2026-05-04-sg-differ-design.md
```

### Existing files changed (minimally)

```
dcp/DcpHandler.go          # inject MutationProcessor interface (~20 lines)
differ/differ.go           # add DiffableEntry interface; FileAttributes uses it (~15 lines)
Makefile                   # add build-sg target (2 lines)
```

### Phase flow (identical structure to xdcrDiffer)

```
Phase 1 — DCP capture
  sgdcp.SGDcpProcessor streams both buckets
  _sync xattr already in mut.Value (IncludeXAttrs=true, hardcoded)
  Extracts: CurrentRev (+ Attachments map if --compareAttachments)
  Writes per-vbucket binary files → outputs/sg-source/ and outputs/sg-target/

Phase 2 — File diff
  SGDiffer reads captured files
  Compares CurrentRev strings (equal → in sync)
  Optionally compares attachment digest maps
  Outputs diff keys JSON

Phase 3 — Verify (SGMutationDiffer)
  Async bucket GET on divergent keys
  Subdoc GET fetching _sync.rev xattr from both clusters
  Re-confirms mismatch; eliminates in-transit false positives
  Writes final mutationDiffDetails JSON
```

---

## Interface Changes to Existing Code

### `dcp/DcpHandler.go` — MutationProcessor interface

```go
// MutationProcessor is the only new abstraction added to the dcp package.
// XDCR path: move existing inline extraction into XDCRProcessor.
// SG path: SGDcpProcessor (in sgdcp/) implements this.
type MutationProcessor interface {
    // ProcessMutation is called for each DCP mutation event.
    // xattrData is the raw xattr section (already extracted from mut.Value);
    // nil if mutation has no xattrs (Datatype & XattrDataType == 0).
    ProcessMutation(key []byte, seqNo uint64, xattrData []byte, body []byte,
        cas uint64, flags uint32, expiry uint32, datatype uint8, colId uint32) error

    // ProcessDeletion is called for DCP deletion and expiration events.
    ProcessDeletion(key []byte, seqNo uint64, colId uint32) error
}
```

`DcpHandler` gains one field: `processor MutationProcessor`, set at construction.
`DcpClient`/`DcpDriver` pass the processor through from the top-level binary.

`XDCRProcessor` is a new struct (same file or `dcp/XDCRProcessor.go`) that contains the existing inline extraction logic verbatim. Behaviour is identical; it is a pure refactor.

### `differ/differ.go` — DiffableEntry interface

```go
// DiffableEntry is implemented by both oneEntry (XDCR) and SGEntry (SG).
type DiffableEntry interface {
    GetKey() string
    GetSeqno() uint64                      // used for dedup during load
    Diff(other DiffableEntry) (int, bool)  // keyCompare (-1/0/1), match
    IsMutation() bool
}
```

`FileAttributes.entries` changes from `map[uint32]map[string]*oneEntry` to `map[uint32]map[string]DiffableEntry`.
`FileAttributes` gains one field: `readEntry func(fdp.FileOp) (DiffableEntry, error)`.
`fillAndDedupEntries` calls `attr.readEntry(attr.readOp)` instead of `getOneEntry(attr.readOp, attr.actorId)`.
`diffSorted` uses `DiffableEntry` throughout.

`oneEntry` implements `DiffableEntry` — no logic changes to existing methods.

---

## New Code: sgdcp/SGDcpProcessor.go

`SGDcpProcessor` writes the per-doc binary format directly (no struct dependency on `sgdiffer/`), matching the existing pattern where `dcp/DcpHandler.go` writes binary records that `differ/differ.go` reads back via `oneEntry`.

### SGEntry (defined in sgdiffer/SGDiffer.go, read side)

```go
// Pre-4.0 metadata extracted from _sync xattr.
// Kept minimal: 1B doc scale — every byte matters.
type SGEntry struct {
    Key         string
    CurrentRev  string            // "3-abc..." — equality implies body equality (content-addressed)
    Seqno       uint64            // for dedup only; not compared across clusters
    Deleted     bool              // from DCP deletion event
    Attachments map[string]string // name→sha1-digest; nil unless --compareAttachments
}
```

**Why `CurrentRev` is sufficient for body comparison (pre-4.0):**
SG rev IDs have the form `<generation>-<SHA1(body)>`. Same content on both clusters → same rev ID deterministically. No separate body hash needed.

**Per-doc footprint:**
- Without attachments: key (variable) + rev (~45 bytes, e.g. `"3-a1b2c3..."`) + seqno (8) + deleted (1) ≈ ~65–100 bytes
- XDCR equivalent: ~150 bytes (seqno + revId + cas + flags + expiry + opcode + datatype + sha512)

### _sync xattr parsing (pre-4.0)

```go
// Minimal JSON subset of the _sync xattr needed for comparison.
// Only unmarshal what we need — avoids heap allocations for unused fields.
type syncXattrMinimal struct {
    Rev         string                       `json:"rev"`
    Attachments map[string]attachmentDigest  `json:"attachments,omitempty"`
}

type attachmentDigest struct {
    Digest string `json:"digest"`
}
```

Parsing flow in `ProcessMutation`:
1. Check `datatype & XattrDataType`. If no xattrs, `CurrentRev` = "" (will show as mismatch if target has a rev).
2. Use `xdcrBase.XattrIterator` (already in repo) to find the `_sync` key in the xattr section.
3. `json.Unmarshal` the value into `syncXattrMinimal`.
4. Extract `Rev` → `SGEntry.CurrentRev`.
5. If `--compareAttachments`: extract digest map from `Attachments`.

### SGEntry file format (binary, per vbucket)

```
[2 bytes] key length (uint16 big-endian)
[N bytes] key
[8 bytes] seqno (uint64 big-endian)
[1 byte]  deleted flag (0x00 or 0x01)
[2 bytes] rev length (uint16 big-endian)
[M bytes] rev string
[2 bytes] attachment count (uint16 big-endian)
  per attachment:
    [2 bytes] name length
    [N bytes] name
    [2 bytes] digest length
    [N bytes] digest
```

No padding, no fixed-size fields for variable data. Compact for 1B docs.

### SGEntry.Diff

```go
func (e *SGEntry) Diff(other DiffableEntry) (int, bool) {
    o := other.(*SGEntry)
    cmp := strings.Compare(e.Key, o.Key)
    if cmp != 0 {
        return cmp, false
    }
    // Both deleted → in sync
    if e.Deleted && o.Deleted {
        return 0, true
    }
    // One deleted, one not → mismatch (tombstone drift)
    if e.Deleted != o.Deleted {
        return 0, false
    }
    // Both live: compare rev (content-addressed in pre-4.0)
    if e.CurrentRev != o.CurrentRev {
        return 0, false
    }
    // Optionally compare attachments
    if e.Attachments != nil || o.Attachments != nil {
        return 0, attachmentDigestsMatch(e.Attachments, o.Attachments)
    }
    return 0, true
}
```

### 4.0+ extension point

```go
// Version-aware entry factory — injected at binary startup.
// Pre-4.0: returns *SGEntry using CurrentRev.
// 4.0+: returns *SGEntryV4 using HLV dominance logic (future).
type SGEntryReader func(fdp.FileOp) (DiffableEntry, error)
```

`SGDcpProcessor` gains a version field detected at startup from the bucket's cluster compatibility version. The `SGEntryReader` factory is swapped based on detected version. No other code changes needed to add 4.0+ support.

---

## New Code: sgdiffer/SGMutationDiffer.go

Much simpler than `MutationDiffer` — no goxdcr types, no collection mapping, no HLV, no multiple compare modes.

```go
type SGMutationDiffer struct {
    sourceBucketName string
    targetBucketName string
    sourceConnStr    string
    targetConnStr    string
    sourceAuth       base.PasswordAuth
    targetAuth       base.PasswordAuth
    // ... standard differ fields (workers, timeout, batchSize, file dirs)
    sourceAgent      *differ.GocbcoreAgent   // reuse existing agent
    targetAgent      *differ.GocbcoreAgent
    compareAttachments bool
}
```

**`openBucket()`:** Direct `NewGocbcoreAgent` with username/password. No SSL port map bootstrapping, no VB map topology resolution, no `RemoteClusterReference`.

**`batch.get()`:** Subdoc GET targeting `_sync.rev` xattr path. If `--compareAttachments`, also fetch `_sync.attachments`. Single compare mode only.

**`DifferWorker.diff()`:** Simple string equality on `CurrentRev`. If both deleted → in sync. Tombstone on one side only → mismatch.

**Reuses from existing code (no changes):**
- `GocbcoreAgent` from `differ/GocbcoreAgent.go`
- `DiffKeysMap`, `MutationDiffFetchList`, `dedupFetchLists()` from `differ/differDriver.go`
- `file.Factory`, `fdp.FileDescriptorPool`
- `utils.BalanceLoad`, `utils.ExponentialBackoffExecutor`

---

## CLI: sgmain.go

### Flags (subset of xdcrDiffer — only what SG needs)

```
Required:
  -sourceURL         string   Source cluster ns_server URL (e.g. 127.0.0.1:8091)
  -sourceBucket      string   Source bucket name
  -sourceUser        string   Source cluster username
  -sourcePassword    string   Source cluster password
  -targetURL         string   Target cluster ns_server URL
  -targetBucket      string   Target bucket name
  -targetUser        string   Target cluster username
  -targetPassword    string   Target cluster password

Optional:
  -compareAttachments bool    Compare _sync attachment digests (default: false)
  -numberOfWorkers    int     Parallel DCP workers (default: 10)
  -numberOfBins       int     File bins per vbucket (default: 10)
  -outputDir          string  Output directory (default: outputs)
  -checkpointDir      string  Checkpoint directory (default: outputs/checkpoint)
  -timeout            int     Mutation differ GET timeout seconds (default: 60)
  -numberOfRetries    int     Mutation differ retry count (default: 0)
```

**Not present (XDCR-only):** replication spec name, metakv, remote cluster reference, cbauth env, filter strings, collection mapping, compareType, enforceTLS.

### No runDiffer.sh dependency

`sgDiffer` takes direct credentials. No `cbauth` setup required. Can run on any host with network access to both clusters' KV ports.

---

## Output

Same directory structure and JSON format as xdcrDiffer:

```
outputs/
  sg-source/          # per-vbucket SGEntry capture files
  sg-target/          # per-vbucket SGEntry capture files
  checkpoint/         # resume state (delete to force full re-run)
  mutationDiff/
    mutationDiffDetails       # JSON: Mismatch / MissingFromSource / MissingFromTarget
    diffKeysWithError         # keys that errored during verify GET
```

`mutationDiffDetails` keys are doc IDs; values contain `CurrentRev` from both sides for mismatches.
No `mutationDiffColIdMapping` or `mutationMigrationDetails` (SG v1 has no collection mapping).

---

## Tests

Pattern: mirrors `differ/differ_test.go` — write synthetic binary data, read back, assert correctness. No live cluster required.

### sgdiffer/sg_differ_test.go

| Test | What it verifies |
|------|-----------------|
| `TestSGLoader` | Write N SGEntry records to tmpfile; read back via `readSGEntry`; assert Key, CurrentRev, Deleted match |
| `TestSGLoadSameFile` | Same doc written twice with different seqno; assert dedup keeps higher seqno |
| `TestSGEntry_Diff_Match` | Same Key + same CurrentRev → match=true, keyCompare=0 |
| `TestSGEntry_Diff_RevMismatch` | Same Key + different CurrentRev → match=false |
| `TestSGEntry_Diff_TombstoneBothSides` | Both Deleted=true → match=true |
| `TestSGEntry_Diff_TombstoneDrift` | One Deleted=true, one false → match=false |
| `TestSGEntry_Diff_KeyOrder` | Key "a" vs "b" → keyCompare=-1 |
| `TestSGEntry_Diff_Attachments` | Same digests → match; differing digest → mismatch; nil vs non-nil → mismatch |
| `TestSGMutationDifferWorkerMissingKeysLogic` | Mock GET results: missing from source, missing from target, rev mismatch — assert correct bucket assignment |

---

## What Is NOT In Scope (v1)

- SG 4.0+ HLV comparison (extension point defined, not implemented)
- Channel assignment comparison (cluster-local, not a replication correctness check)
- Collection mapping / ISGR channel filters (no way to know filter config without metakv)
- TLS / encrypted traffic (no `runDiffer.sh` integration for v1)
- Encryption at rest for output files (can use same `file.Factory` plumbing in v2)
- Migration mode
- Docker build target for sgDiffer

---

## Risk & Mitigations

| Risk | Mitigation |
|------|-----------|
| `DiffableEntry` interface change breaks existing XDCR differ tests | Run `go test ./differ/...` before and after interface introduction; `oneEntry` methods unchanged |
| `_sync` xattr absent (pre-4.0 import mutation, or non-SG doc in bucket) | `CurrentRev=""` treated as mismatch — documented behaviour, user controls bucket selection |
| Large attachment maps at 1B docs with `--compareAttachments` | Flag is off by default; documented memory implications in `--help` |
| Tombstone purge race during DCP capture | Same risk as xdcrDiffer; mitigated by running compaction before differ (documented in README) |
