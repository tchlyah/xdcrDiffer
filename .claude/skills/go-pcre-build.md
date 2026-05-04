---
name: go-pcre-build
description: Build xdcrDiffer with the pcre tag (Enterprise Edition). Use when building EE binaries locally, debugging pcre-related filter failures, or setting up a dev machine for EE work.
---

# go-pcre-build

## CE vs EE distinction

| Edition | Build tag | PCRE library | Filter engine |
|---------|-----------|--------------|---------------|
| CE | *(none)* | Not needed | No pcre regex filtering |
| EE | `pcre` | Required (libpcre) | `github.com/glenn-brown/golang-pkg-pcre` via CGO |

The CMake build system sets the `pcre` tag automatically when `BUILD_ENTERPRISE=ON`. For local builds, set it manually.

## Step 1: Install PCRE library (macOS)

```bash
brew install pcre
```

Verify:
```bash
pcre-config --version   # should print 8.x
pcre-config --cflags    # prints include path, e.g. -I/opt/homebrew/include
pcre-config --libs      # prints lib path, e.g. -L/opt/homebrew/lib -lpcre
```

Linux (Ubuntu/Debian):
```bash
sudo apt-get install libpcre3-dev
```

## Step 2: Build with pcre tag

```bash
CGO_CFLAGS=$(pcre-config --cflags) \
CGO_LDFLAGS=$(pcre-config --libs) \
go build -tags pcre -o xdcrDiffer -v
```

On Apple Silicon, include path is typically `/opt/homebrew/include`; on Intel Mac, `/usr/local/include`.

## Step 3: Verify EE binary

```bash
./xdcrDiffer -h 2>&1 | grep -i pcre   # or check log output during run for "pcre" mentions
```

Or confirm the binary links against libpcre:
```bash
otool -L ./xdcrDiffer | grep pcre   # macOS
ldd ./xdcrDiffer | grep pcre        # Linux
```

## CMake integration (Couchbase build system)

The CMake build passes `PCRE_INCLUDE_DIR` and `PCRE_LIBRARY_DIR` from the repo build manifest. These map to `CGO_INCLUDE_DIRS` and `CGO_LIBRARY_DIRS` in `CMakeLists.txt`. Do not modify these CMake variables — they are set by the parent build system.

## Common errors

| Error | Cause | Fix |
|-------|-------|-----|
| `fatal error: pcre.h: No such file or directory` | PCRE headers missing | Install `pcre` via brew or apt |
| `ld: library not found for -lpcre` | PCRE lib not on `CGO_LDFLAGS` path | Add `pcre-config --libs` to `CGO_LDFLAGS` |
| Binary built without pcre filtering active | Forgot `-tags pcre` | Rebuild with tag |

## Running tests with pcre tag

```bash
CGO_CFLAGS=$(pcre-config --cflags) \
CGO_LDFLAGS=$(pcre-config --libs) \
go test -tags pcre ./...
```
