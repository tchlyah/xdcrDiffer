# CLAUDE.md

## Project Rules
- Go module: `github.com/couchbase/xdcrDiffer`, Go 1.24+
- Three stub replacements in `go.mod` (`eventing-ee`, `query`, `regulator`) — do not remove or change `replace` directives
- Enterprise builds require `pcre` build tag; CE builds do not — CMake sets this via `BUILD_ENTERPRISE`
- No CI config in this repo; validate locally before committing
- Apache 2.0 license header required on all new Go files

## Commands
- **Build (default/CE):** `make` or `go build -o xdcrDiffer -v`
- **Build (EE with pcre):** `go build -tags pcre -o xdcrDiffer -v`
- **Test:** `go test ./...`
- **Clean:** `make clean`
- **Run:** `./runDiffer.sh -y sampleConfig.yaml` (preferred entry point)

## Workflow
- Explore before touching `dcp/`, `differ/`, or `base/` — package boundaries are meaningful
- `base/constants.go` is the single source of truth for file paths, dir names, and tunable defaults
- After changes, run `go test ./...` and verify `go build` succeeds (both with and without `pcre` tag if touching filter logic)
- Encryption changes: test `encryption/` and `file/` packages together — `encryptedFile_test.go` covers integration between them

## Code Style
- Package names match directory names (lowercase, no underscores)
- Tests use `testify/assert`; no mocking frameworks — tests operate on real structs
- Error strings follow goxdcr conventions (prefixed with component name where applicable)

## Architecture Notes
- DCP phase writes per-vbucket files to `outputs/source/` and `outputs/target/`; differ phase reads those files — these are separate, sequential phases
- Checkpointing lives in `outputs/checkpoint/` — resumable if interrupted mid-DCP
- Encryption at rest: files get `.enc` suffix; `file.Factory` decides plain vs encrypted based on passphrase presence
- `stubs/` contains stub packages for Couchbase internal dependencies not available publicly — do not modify
- `runDiffer.sh` sets up `cbauth` environment vars needed for metakv access; binary alone cannot reach metakv

## Safety / Stop Conditions
- Ask before changing `go.mod` `replace` directives — stubs are load-bearing for external build system
- Ask before modifying `CMakeLists.txt` — used by Couchbase's internal build pipeline
- Do not add new top-level output directories without updating `base/constants.go`
- Encryption passphrase handling: never log, store, or transmit passphrases — always use `golang.org/x/term` for interactive input
- Ask before changing the on-disk file format for DCP output files or checkpoint files — format changes break resume across versions

## Context Management
- Keep context lean — `base/constants.go` and the relevant package under change are usually sufficient
- Use skills for occasional workflows (Docker build, TLS setup, encryption-at-rest debugging)
- When compacting: preserve modified files, `go.mod` state, test results, and any config flags used
