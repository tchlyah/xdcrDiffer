// Copyright (c) 2026 Couchbase, Inc.
// Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the License at
//   http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software distributed under the
// License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing permissions
// and limitations under the License.

// Package sgdiffer provides the SG-flavoured entry type and file differ
// adapter for sgDiffer (pre-SG-4.0).
package sgdiffer

import (
	"encoding/binary"
	"fmt"
	"strings"

	hlv "github.com/couchbase/goxdcr/v8/hlv"
	"github.com/couchbase/xdcrDiffer/differ"
	fdp "github.com/couchbase/xdcrDiffer/fileDescriptorPool"
)

// SGDiffKeyGroup is one collection's candidate diff keys as written to the diffKeys file.
type SGDiffKeyGroup struct {
	SrcColId uint32   `json:"srcColId"`
	TgtColId uint32   `json:"tgtColId"`
	Keys     []string `json:"keys"`
}

// SGDiffKeys is the on-disk diffKeys format: collectionName → key group.
// Replaces the raw differ.DiffKeysMap so output files carry human-readable names.
type SGDiffKeys map[string]SGDiffKeyGroup

// ToColIdMapping extracts the srcColId → tgtColId mapping from the key groups.
func (s SGDiffKeys) ToColIdMapping() map[uint32]uint32 {
	m := make(map[uint32]uint32, len(s))
	for _, g := range s {
		m[g.SrcColId] = g.TgtColId
	}
	return m
}

// GetTotalCount returns the total number of keys across all collections.
func (s SGDiffKeys) GetTotalCount() int {
	n := 0
	for _, g := range s {
		n += len(g.Keys)
	}
	return n
}

// SGEntry holds the minimal SG metadata needed for pre-4.0 rev comparison.
//
// Why CurrentRev is sufficient as a body fingerprint pre-4.0:
// SG rev IDs are "<generation>-<SHA1(body)>" — same content on both clusters
// produces the same rev ID deterministically. No separate body hash required.
type SGEntry struct {
	Key         string
	CurrentRev  string
	Seqno       uint64
	ColId       uint32
	Deleted     bool
	Attachments map[string]string
}

// DiffableEntry implementation
func (e *SGEntry) GetKey() string   { return e.Key }
func (e *SGEntry) GetSeqno() uint64 { return e.Seqno }
func (e *SGEntry) GetColId() uint32 { return e.ColId }
func (e *SGEntry) IsMutation() bool { return !e.Deleted }

func (e *SGEntry) Diff(other differ.DiffableEntry) (int, bool) {
	o, ok := other.(*SGEntry)
	if !ok {
		return 0, false
	}
	cmp := strings.Compare(e.Key, o.Key)
	if cmp != 0 {
		return cmp, false
	}
	if e.Deleted && o.Deleted {
		return 0, true
	}
	if e.Deleted != o.Deleted {
		return 0, false
	}
	if e.CurrentRev != o.CurrentRev {
		return 0, false
	}
	if e.Attachments != nil || o.Attachments != nil {
		return 0, AttachmentDigestsMatch(e.Attachments, o.Attachments)
	}
	return 0, true
}

// AttachmentDigestsMatch returns true iff the two name→digest maps are equal.
// Two nil maps match.
func AttachmentDigestsMatch(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// ReadSGEntry decodes one SGEntry record produced by sgdcp.SerializeSGEntry.
// The hlv.DocumentSourceId argument is ignored (kept for differ.EntryReader compatibility).
func ReadSGEntry(readOp fdp.FileOp, _ hlv.DocumentSourceId) (differ.DiffableEntry, error) {
	keyLen, err := readU16(readOp, "keyLen")
	if err != nil {
		return nil, err
	}
	key, err := readBytes(readOp, int(keyLen), "key")
	if err != nil {
		return nil, err
	}
	seqBytes, err := readBytes(readOp, 8, "seqno")
	if err != nil {
		return nil, err
	}
	colIdBytes, err := readBytes(readOp, 4, "colId")
	if err != nil {
		return nil, err
	}
	delByte, err := readBytes(readOp, 1, "deleted")
	if err != nil {
		return nil, err
	}
	revLen, err := readU16(readOp, "revLen")
	if err != nil {
		return nil, err
	}
	var revBytes []byte
	if revLen > 0 {
		revBytes, err = readBytes(readOp, int(revLen), "rev")
		if err != nil {
			return nil, err
		}
	}
	attCnt, err := readU16(readOp, "attCount")
	if err != nil {
		return nil, err
	}
	var atts map[string]string
	if attCnt > 0 {
		atts = make(map[string]string, attCnt)
		for i := uint16(0); i < attCnt; i++ {
			nLen, err := readU16(readOp, "attNameLen")
			if err != nil {
				return nil, err
			}
			n, err := readBytes(readOp, int(nLen), "attName")
			if err != nil {
				return nil, err
			}
			dLen, err := readU16(readOp, "attDigestLen")
			if err != nil {
				return nil, err
			}
			d, err := readBytes(readOp, int(dLen), "attDigest")
			if err != nil {
				return nil, err
			}
			atts[string(n)] = string(d)
		}
	}
	return &SGEntry{
		Key:         string(key),
		CurrentRev:  string(revBytes),
		Seqno:       binary.BigEndian.Uint64(seqBytes),
		ColId:       binary.BigEndian.Uint32(colIdBytes),
		Deleted:     delByte[0] != 0,
		Attachments: atts,
	}, nil
}

func readU16(readOp fdp.FileOp, label string) (uint16, error) {
	b, err := readBytes(readOp, 2, label)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b), nil
}

func readBytes(readOp fdp.FileOp, n int, label string) ([]byte, error) {
	b := make([]byte, n)
	if _, err := readOp(b); err != nil {
		return nil, fmt.Errorf("sg: read %s (%d bytes): %w", label, n, err)
	}
	return b, nil
}
