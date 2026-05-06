// Copyright (c) 2026 Couchbase, Inc.
// Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the License at
//   http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software distributed under the
// License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing permissions
// and limitations under the License.

// Package sgdcp implements the DCP-side processor for sgDiffer (pre-SG-4.0).
// It parses the _sync xattr from each incoming mutation and writes a compact
// per-vbucket binary record consumed by sgdiffer.
package sgdcp

import (
	"bytes"
	"encoding/binary"
	"encoding/json"

	"github.com/couchbase/gomemcached"
	xdcrBase "github.com/couchbase/goxdcr/v8/base"
	xdcrLog "github.com/couchbase/goxdcr/v8/log"
	"github.com/couchbase/xdcrDiffer/dcp"
	fh "github.com/couchbase/xdcrDiffer/fileHandler"
)

// SyncXattrKey is the xattr key written by Sync Gateway for document metadata.
const SyncXattrKey = "_sync"

// syncXattrMinimal is the minimal subset of the SG _sync xattr used by sgDiffer v1.
// We deliberately ignore unrelated fields to avoid heap allocations at 1B-doc scale.
type syncXattrMinimal struct {
	Rev         string                      `json:"rev"`
	Attachments map[string]attachmentDigest `json:"attachments,omitempty"`
}

type attachmentDigest struct {
	Digest string `json:"digest"`
}

// SGDcpProcessor implements dcp.MutationProcessor for the SG document layer.
type SGDcpProcessor struct {
	fileHandler        *fh.FileHandler
	logger             *xdcrLog.CommonLogger
	compareAttachments bool
}

func NewSGDcpProcessor(fileHandler *fh.FileHandler, logger *xdcrLog.CommonLogger, compareAttachments bool) *SGDcpProcessor {
	return &SGDcpProcessor{
		fileHandler:        fileHandler,
		logger:             logger,
		compareAttachments: compareAttachments,
	}
}

func (p *SGDcpProcessor) Initialize() error { return p.fileHandler.Initialize() }
func (p *SGDcpProcessor) Close()            { p.fileHandler.Close() }

// sgSystemDocPrefix is the key prefix for SG-internal system documents
// (_sync:seq, _sync:local:*, _sync:checkpoint:*, etc.). These are not user
// documents and their content differs between source and target by design in
// ISGR — they must be excluded from the diff.
var sgSystemDocPrefix = []byte("_sync:")

func (p *SGDcpProcessor) ProcessMutation(mut *dcp.Mutation) error {
	if bytes.HasPrefix(mut.Key, sgSystemDocPrefix) {
		return nil
	}

	bucket, err := p.fileHandler.GetBucket(mut.Key, mut.Vbno)
	if err != nil {
		p.logger.Errorf("sg: bucket lookup failed key=%s vb=%v err=%v", mut.Key, mut.Vbno, err)
		return err
	}

	deleted := mut.OpCode == gomemcached.UPR_DELETION || mut.OpCode == gomemcached.UPR_EXPIRATION

	var rev string
	var attachments map[string]string

	if !deleted && mut.Datatype&xdcrBase.XattrDataType > 0 && len(mut.Value) >= 4 {
		rev, attachments = p.parseSyncXattr(mut.Value)
	}

	rec := SerializeSGEntry(mut.Key, mut.Seqno, mut.ColId, deleted, rev, attachments)
	return bucket.Write(rec)
}

// parseSyncXattr returns the rev and (optionally) attachment digests from the _sync xattr.
// On any error, returns empty rev / nil attachments — downstream Diff treats empty rev as a mismatch.
func (p *SGDcpProcessor) parseSyncXattr(body []byte) (string, map[string]string) {
	iter, err := xdcrBase.NewXattrIterator(body)
	if err != nil {
		p.logger.Debugf("sg: xattr iterator init failed: %v", err)
		return "", nil
	}
	for iter.HasNext() {
		k, v, err := iter.Next()
		if err != nil {
			return "", nil
		}
		if string(k) != SyncXattrKey {
			continue
		}
		var sx syncXattrMinimal
		if err := json.Unmarshal(v, &sx); err != nil {
			p.logger.Debugf("sg: _sync unmarshal failed: %v", err)
			return "", nil
		}
		if !p.compareAttachments || len(sx.Attachments) == 0 {
			return sx.Rev, nil
		}
		atts := make(map[string]string, len(sx.Attachments))
		for name, d := range sx.Attachments {
			atts[name] = d.Digest
		}
		return sx.Rev, atts
	}
	return "", nil
}

// SerializeSGEntry encodes one SGEntry record.
//
// Binary format (big-endian):
//
//	[2]  keyLen
//	[N]  key
//	[8]  seqno
//	[4]  colId
//	[1]  deleted (0|1)
//	[2]  revLen
//	[M]  rev
//	[2]  attachment count
//	per attachment:
//	  [2] nameLen
//	  [N] name
//	  [2] digestLen
//	  [N] digest
func SerializeSGEntry(key []byte, seqno uint64, colId uint32, deleted bool, rev string, attachments map[string]string) []byte {
	keyLen := len(key)
	revLen := len(rev)
	size := 2 + keyLen + 8 + 4 + 1 + 2 + revLen + 2
	for name, dig := range attachments {
		size += 2 + len(name) + 2 + len(dig)
	}
	buf := make([]byte, size)
	pos := 0
	binary.BigEndian.PutUint16(buf[pos:], uint16(keyLen))
	pos += 2
	copy(buf[pos:], key)
	pos += keyLen
	binary.BigEndian.PutUint64(buf[pos:], seqno)
	pos += 8
	binary.BigEndian.PutUint32(buf[pos:], colId)
	pos += 4
	if deleted {
		buf[pos] = 1
	}
	pos++
	binary.BigEndian.PutUint16(buf[pos:], uint16(revLen))
	pos += 2
	copy(buf[pos:], rev)
	pos += revLen
	binary.BigEndian.PutUint16(buf[pos:], uint16(len(attachments)))
	pos += 2
	for name, dig := range attachments {
		binary.BigEndian.PutUint16(buf[pos:], uint16(len(name)))
		pos += 2
		copy(buf[pos:], name)
		pos += len(name)
		binary.BigEndian.PutUint16(buf[pos:], uint16(len(dig)))
		pos += 2
		copy(buf[pos:], dig)
		pos += len(dig)
	}
	return buf
}
