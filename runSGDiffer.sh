#!/bin/bash
# Copyright (c) 2026 Couchbase, Inc.
# Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
# except in compliance with the License. You may obtain a copy of the License at
#   http://www.apache.org/licenses/LICENSE-2.0
# Unless required by applicable law or agreed to in writing, software distributed under the
# License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
# either express or implied. See the License for the specific language governing permissions
# and limitations under the License.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
EXEC="${SCRIPT_DIR}/sgdiff-bin"

function findExec() {
	if [[ ! -f "$EXEC" ]]; then
		echo "sgdiff-bin not found. Build it first:"
		echo "  go build -o sgdiff-bin ./cmd/sgDiffer"
		exit 1
	fi
}

function printHelp() {
	cat <<EOF
runSGDiffer.sh — wrapper for sgDiffer (pre-SG-4.0 ISGR diff tool)

Usage:
  ${BASH_SOURCE[0]} -S <host:port> -s <bucket> -U <user> -P <pass> \\
                    -T <host:port> -t <bucket> -V <user> -Q <pass> \\
                    [options]

Required flags:
  -S <host:port>   source ns_server URL
  -s <bucket>      source bucket
  -U <user>        source username
  -P <pass>        source password
  -T <host:port>   target ns_server URL
  -t <bucket>      target bucket
  -V <user>        target username
  -Q <pass>        target password

Optional flags:
  --sourceScope <scope>           source scope (default: _default)
  --sourceCollection <col>        source collection (default: all in scope)
  --targetScope <scope>           target scope (default: _default)
  --targetCollection <col>        target collection (default: all in scope)
  -o <dir>                        output directory (default: outputs)
  -c                              clear output directory before run
  -d                              enable debug logging
  -a                              compare attachment digests
  -w <n>                          number of workers (default: 10)
  -b <n>                          number of bins (default: 10)
  --timeout <s>                   verify GET timeout seconds (default: 60)
  --batchSize <n>                 mutation verify batch size (default: 100)
  --networkType <t>               gocbcore network: auto|default|external (default: auto).
                                  Use 'external' for Couchbase under Docker Desktop on macOS.
  --help                          show this help

Examples:
  # Diff _default._default scope
  ${BASH_SOURCE[0]} \\
    -S localhost:8091 -s travel-sample     -U Administrator -P password \\
    -T localhost:8091 -t travel-sample-isgr -V Administrator -Q password

  # Diff entire inventory scope (all collections)
  ${BASH_SOURCE[0]} \\
    -S localhost:8091 -s travel-sample     -U Administrator -P password \\
    -T localhost:8091 -t travel-sample-isgr -V Administrator -Q password \\
    --sourceScope inventory --targetScope inventory

  # Diff a single collection
  ${BASH_SOURCE[0]} \\
    -S localhost:8091 -s travel-sample     -U Administrator -P password \\
    -T localhost:8091 -t travel-sample-isgr -V Administrator -Q password \\
    --sourceScope inventory --sourceCollection airline \\
    --targetScope inventory --targetCollection airline
EOF
}

# Defaults
outputDir="outputs"
sourceScope="_default"
sourceCollection=""
targetScope="_default"
targetCollection=""
cleanBeforeRun=""
debugMode=""
compareAttachments=""
numberOfWorkers=10
numberOfBins=10
timeout=60
batchSize=100
networkType=auto

# Long-option passthrough state
while [[ $# -gt 0 ]]; do
	case "$1" in
	-S) sourceURL="$2";    shift 2 ;;
	-s) sourceBucket="$2"; shift 2 ;;
	-U) sourceUser="$2";   shift 2 ;;
	-P) sourcePassword="$2"; shift 2 ;;
	-T) targetURL="$2";    shift 2 ;;
	-t) targetBucket="$2"; shift 2 ;;
	-V) targetUser="$2";   shift 2 ;;
	-Q) targetPassword="$2"; shift 2 ;;
	--sourceScope)      sourceScope="$2";      shift 2 ;;
	--sourceCollection) sourceCollection="$2"; shift 2 ;;
	--targetScope)      targetScope="$2";      shift 2 ;;
	--targetCollection) targetCollection="$2"; shift 2 ;;
	-o) outputDir="$2"; shift 2 ;;
	-c) cleanBeforeRun=1; shift ;;
	-d) debugMode=1; shift ;;
	-a) compareAttachments=1; shift ;;
	-w) numberOfWorkers="$2"; shift 2 ;;
	-b) numberOfBins="$2"; shift 2 ;;
	--timeout)   timeout="$2";   shift 2 ;;
	--batchSize) batchSize="$2"; shift 2 ;;
	--networkType) networkType="$2"; shift 2 ;;
	--help|-h) printHelp; exit 0 ;;
	*) echo "Unknown option: $1" >&2; printHelp; exit 1 ;;
	esac
done

# Validate required
missing=()
[[ -z "${sourceURL:-}"       ]] && missing+=("-S sourceURL")
[[ -z "${sourceBucket:-}"    ]] && missing+=("-s sourceBucket")
[[ -z "${sourceUser:-}"      ]] && missing+=("-U sourceUser")
[[ -z "${sourcePassword:-}"  ]] && missing+=("-P sourcePassword")
[[ -z "${targetURL:-}"       ]] && missing+=("-T targetURL")
[[ -z "${targetBucket:-}"    ]] && missing+=("-t targetBucket")
[[ -z "${targetUser:-}"      ]] && missing+=("-V targetUser")
[[ -z "${targetPassword:-}"  ]] && missing+=("-Q targetPassword")
if [[ ${#missing[@]} -gt 0 ]]; then
	echo "Missing required flags: ${missing[*]}" >&2
	printHelp
	exit 1
fi

findExec

if [[ -n "$cleanBeforeRun" ]]; then
	echo "Cleaning $outputDir..."
	rm -rf "$outputDir"
fi

mkdir -p "$outputDir"
logFile="$outputDir/sgDiffer.log"

args=(
	-sourceURL        "$sourceURL"
	-sourceBucket     "$sourceBucket"
	-sourceUser       "$sourceUser"
	-sourcePassword   "$sourcePassword"
	-sourceScope      "$sourceScope"
	-targetURL        "$targetURL"
	-targetBucket     "$targetBucket"
	-targetUser       "$targetUser"
	-targetPassword   "$targetPassword"
	-targetScope      "$targetScope"
	-outputDir        "$outputDir"
	-numberOfWorkers  "$numberOfWorkers"
	-numberOfBins     "$numberOfBins"
	-timeout          "$timeout"
	-mutationDifferBatchSize "$batchSize"
	-networkType      "$networkType"
)
[[ -n "$sourceCollection" ]] && args+=(-sourceCollection "$sourceCollection")
[[ -n "$targetCollection" ]] && args+=(-targetCollection "$targetCollection")
[[ -n "$debugMode"            ]] && args+=(-debugMode)
[[ -n "$compareAttachments"   ]] && args+=(-compareAttachments)

echo "Starting sgDiffer..."
echo "  source: $sourceURL / $sourceBucket / scope=$sourceScope${sourceCollection:+ col=$sourceCollection}"
echo "  target: $targetURL / $targetBucket / scope=$targetScope${targetCollection:+ col=$targetCollection}"
echo "  output: $outputDir"
echo ""

"$EXEC" "${args[@]}" 2>&1 | tee "$logFile"

echo ""
echo "Log: $logFile"
echo "Results: $outputDir/sg-mutationDiff/"
