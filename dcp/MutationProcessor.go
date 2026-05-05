// Copyright (c) 2026 Couchbase, Inc.
// Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the License at
//   http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software distributed under the
// License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing permissions
// and limitations under the License.

package dcp

// MutationProcessor receives each surviving DCP event after replication-filter
// and collection-migration-filter checks. Implementations decide how to encode
// and persist each mutation/deletion.
//
//   - XDCR path: XDCRProcessor (existing serialize+bucket-write logic).
//   - SG   path: sgdcp.SGDcpProcessor.
type MutationProcessor interface {
	// Initialize is invoked once before any ProcessMutation call.
	Initialize() error
	// Close releases per-processor resources (e.g., file handles).
	Close()
	// ProcessMutation handles a single DCP event. The event opcode (mutation/deletion/expiration)
	// is on mut.OpCode; processors decide how to record each kind.
	ProcessMutation(mut *Mutation) error
}
