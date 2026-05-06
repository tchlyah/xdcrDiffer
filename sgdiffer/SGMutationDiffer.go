// Copyright (c) 2026 Couchbase, Inc.
// Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the License at
//   http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software distributed under the
// License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing permissions
// and limitations under the License.

package sgdiffer

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/couchbase/gocbcore/v10"
	"github.com/couchbase/gocbcore/v10/memd"
	xdcrBase "github.com/couchbase/goxdcr/v8/base"
	xdcrLog "github.com/couchbase/goxdcr/v8/log"
	"github.com/couchbase/goxdcr/v8/metadata"
	"github.com/couchbase/xdcrDiffer/base"
	"github.com/couchbase/xdcrDiffer/differ"
	"github.com/couchbase/xdcrDiffer/file"
	"github.com/couchbase/xdcrDiffer/utils"
)

// SGGetResult is the per-doc verify-phase result.
type SGGetResult struct {
	Key         string            `json:"key"`
	Rev         string            `json:"rev,omitempty"`
	Attachments map[string]string `json:"attachments,omitempty"`
	Missing     bool              `json:"missing,omitempty"`
	Err         string            `json:"err,omitempty"`
}

// sgColResults holds mutation diff results for one collection.
type sgColResults struct {
	mismatch          map[string][2]*SGGetResult
	missingFromSource map[string]*SGGetResult
	missingFromTarget map[string]*SGGetResult
	keysWithError     []string
}

func newSGColResults() *sgColResults {
	return &sgColResults{
		mismatch:          make(map[string][2]*SGGetResult),
		missingFromSource: make(map[string]*SGGetResult),
		missingFromTarget: make(map[string]*SGGetResult),
	}
}

// SGMutationDiffer re-confirms each candidate diff key by issuing subdoc-GETs
// for `_sync.rev` against both clusters. Eliminates in-flight false positives.
type SGMutationDiffer struct {
	sourceBucket       string
	targetBucket       string
	sourceServers      []string
	targetServers      []string
	sourceAuth         *base.PasswordAuth
	targetAuth         *base.PasswordAuth
	mutationDifferDir  string
	diffKeysFile       string
	numberOfWorkers    int
	batchSize          int
	timeout            int
	compareAttachments bool
	logger             *xdcrLog.CommonLogger
	factory            *file.Factory

	sourceAgent *differ.GocbcoreAgent
	targetAgent *differ.GocbcoreAgent

	// set by loadDiffKeys
	colIdMapping map[uint32]uint32 // srcColId → tgtColId
	colIdNames   map[uint32]string // srcColId → collectionName

	mu            sync.Mutex
	resultsByCol  map[uint32]*sgColResults // srcColId → results
	keysWithError []string

	totalProcessed uint32
}

func NewSGMutationDiffer(
	srcBucket string, srcServers []string, srcAuth *base.PasswordAuth,
	tgtBucket string, tgtServers []string, tgtAuth *base.PasswordAuth,
	mutationDifferDir, diffKeysFile string,
	workers, batchSize, timeout int,
	compareAttachments bool,
	logger *xdcrLog.CommonLogger,
	factory *file.Factory,
) *SGMutationDiffer {
	return &SGMutationDiffer{
		sourceBucket:       srcBucket,
		targetBucket:       tgtBucket,
		sourceServers:      srcServers,
		targetServers:      tgtServers,
		sourceAuth:         srcAuth,
		targetAuth:         tgtAuth,
		mutationDifferDir:  mutationDifferDir,
		diffKeysFile:       diffKeysFile,
		numberOfWorkers:    workers,
		batchSize:          batchSize,
		timeout:            timeout,
		compareAttachments: compareAttachments,
		logger:             logger,
		factory:            factory,
		resultsByCol:       make(map[uint32]*sgColResults),
	}
}

func (d *SGMutationDiffer) Run() error {
	sgKeys, err := d.loadDiffKeys()
	if err != nil {
		return err
	}
	d.logger.Infof("sgMutationDiffer: %d candidate keys to verify", sgKeys.GetTotalCount())
	if sgKeys.GetTotalCount() == 0 {
		return d.writeOutputs()
	}

	if err := d.openAgents(); err != nil {
		return err
	}

	d.fetchAndDiff(sgKeys)
	return d.writeOutputs()
}

func (d *SGMutationDiffer) loadDiffKeys() (SGDiffKeys, error) {
	f, err := d.factory.OpenFile(d.diffKeysFile, os.O_RDONLY, 0, file.ReadMode)
	if err != nil {
		return nil, err
	}
	data, err := f.ReadAll()
	f.Close()
	if err != nil {
		return nil, err
	}
	var sgKeys SGDiffKeys
	if err := json.Unmarshal(data, &sgKeys); err != nil {
		return nil, err
	}
	// Reconstruct colIdMapping and colIdNames from the file.
	d.colIdMapping = make(map[uint32]uint32, len(sgKeys))
	d.colIdNames = make(map[uint32]string, len(sgKeys))
	for name, g := range sgKeys {
		d.colIdMapping[g.SrcColId] = g.TgtColId
		d.colIdNames[g.SrcColId] = name
	}
	return sgKeys, nil
}

func (d *SGMutationDiffer) openAgents() error {
	srcRef, err := metadata.NewRemoteClusterReference("", "sgSource",
		first(d.sourceServers), d.sourceAuth.Username, d.sourceAuth.Password,
		"", false, "", nil, nil, nil, nil)
	if err != nil {
		return fmt.Errorf("source ref: %w", err)
	}
	tgtRef, err := metadata.NewRemoteClusterReference("", "sgTarget",
		first(d.targetServers), d.targetAuth.Username, d.targetAuth.Password,
		"", false, "", nil, nil, nil, nil)
	if err != nil {
		return fmt.Errorf("target ref: %w", err)
	}

	caps := metadata.UnitTestGetCollectionsCapability()
	d.sourceAgent, err = differ.NewGocbcoreAgent("sgDiffer_src",
		[]string{couchbaseConn(first(d.sourceServers))}, d.sourceBucket,
		d.sourceAuth, d.batchSize, caps, srcRef)
	if err != nil {
		return fmt.Errorf("source agent: %w", err)
	}
	d.targetAgent, err = differ.NewGocbcoreAgent("sgDiffer_tgt",
		[]string{couchbaseConn(first(d.targetServers))}, d.targetBucket,
		d.targetAuth, d.batchSize, caps, tgtRef)
	return err
}

func couchbaseConn(server string) string {
	if strings.HasPrefix(server, base.CouchbasePrefix) || strings.HasPrefix(server, base.CouchbaseSecurePrefix) {
		return server
	}
	// gocbcore couchbase:// scheme does not accept an explicit port — strip it.
	host := server
	if h, _, err := net.SplitHostPort(server); err == nil {
		host = h
	}
	return base.CouchbasePrefix + host
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func (d *SGMutationDiffer) fetchAndDiff(sgKeys SGDiffKeys) {
	wg := &sync.WaitGroup{}
	for _, g := range sgKeys {
		srcColId, tgtColId := g.SrcColId, g.TgtColId
		loadDistribution := utils.BalanceLoad(d.numberOfWorkers, len(g.Keys))
		for i := 0; i < d.numberOfWorkers; i++ {
			lo, hi := loadDistribution[i][0], loadDistribution[i][1]
			if lo == hi {
				continue
			}
			wg.Add(1)
			go func(slice []string, src, tgt uint32) {
				defer wg.Done()
				for j := 0; j < len(slice); j += d.batchSize {
					end := j + d.batchSize
					if end > len(slice) {
						end = len(slice)
					}
					d.processBatch(slice[j:end], src, tgt)
					atomic.AddUint32(&d.totalProcessed, uint32(end-j))
				}
			}(g.Keys[lo:hi], srcColId, tgtColId)
		}
	}
	wg.Wait()
}

func (d *SGMutationDiffer) processBatch(keys []string, srcColId, tgtColId uint32) {
	var wg sync.WaitGroup
	srcResults := make(map[string]*SGGetResult, len(keys))
	tgtResults := make(map[string]*SGGetResult, len(keys))
	mu := sync.Mutex{}

	store := func(m map[string]*SGGetResult, r *SGGetResult) {
		mu.Lock()
		m[r.Key] = r
		mu.Unlock()
	}

	fetch := func(key string, agent *differ.GocbcoreAgent, colId uint32, resultStore map[string]*SGGetResult) {
		ops := []gocbcore.SubDocOp{
			{Op: memd.SubDocOpType(memd.CmdSubDocGet), Flags: memd.SubdocFlag(xdcrBase.SUBDOC_FLAG_XATTR), Path: "_sync.rev"},
		}
		if d.compareAttachments {
			ops = append(ops, gocbcore.SubDocOp{Op: memd.SubDocOpType(memd.CmdSubDocGet), Flags: memd.SubdocFlag(xdcrBase.SUBDOC_FLAG_XATTR), Path: "_sync.attachments"})
		}
		_, err := agent.RawAgent().LookupIn(gocbcore.LookupInOptions{
			Key:          []byte(key),
			Flags:        memd.SubdocDocFlagAccessDeleted,
			Ops:          ops,
			CollectionID: colId,
		}, func(res *gocbcore.LookupInResult, opErr error) {
			defer wg.Done()
			r := &SGGetResult{Key: key}
			if opErr != nil {
				if isKeyNotFoundError(opErr) {
					r.Missing = true
				} else {
					r.Err = opErr.Error()
				}
				store(resultStore, r)
				return
			}
			if len(res.Ops) > 0 && res.Ops[0].Err == nil {
				var rev string
				if jerr := json.Unmarshal(res.Ops[0].Value, &rev); jerr == nil {
					r.Rev = rev
				}
			}
			if d.compareAttachments && len(res.Ops) > 1 && res.Ops[1].Err == nil {
				var atts map[string]struct {
					Digest string `json:"digest"`
				}
				if jerr := json.Unmarshal(res.Ops[1].Value, &atts); jerr == nil && len(atts) > 0 {
					r.Attachments = make(map[string]string, len(atts))
					for n, a := range atts {
						r.Attachments[n] = a.Digest
					}
				}
			}
			store(resultStore, r)
		})
		if err != nil {
			// Submit failed synchronously — callback will not fire.
			wg.Done()
			r := &SGGetResult{Key: key, Err: err.Error()}
			store(resultStore, r)
		}
	}

	for _, k := range keys {
		wg.Add(2)
		go fetch(k, d.sourceAgent, srcColId, srcResults)
		go fetch(k, d.targetAgent, tgtColId, tgtResults)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Duration(d.timeout) * time.Second):
		d.logger.Warnf("sgMutationDiffer: batch timeout after %ds", d.timeout)
	}

	d.mergeBatch(keys, srcColId, srcResults, tgtResults)
}

// mergeBatch classifies each key based on its source and target results.
// srcColId is stored so results are grouped by collection in the output.
func (d *SGMutationDiffer) mergeBatch(keys []string, srcColId uint32, src, tgt map[string]*SGGetResult) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cr := d.resultsByCol[srcColId]
	if cr == nil {
		cr = newSGColResults()
		d.resultsByCol[srcColId] = cr
	}
	for _, k := range keys {
		s := src[k]
		t := tgt[k]
		if s == nil || t == nil {
			d.keysWithError = append(d.keysWithError, k)
			continue
		}
		if s.Err != "" || t.Err != "" {
			d.keysWithError = append(d.keysWithError, k)
			continue
		}
		if s.Missing && t.Missing {
			continue
		}
		if s.Missing && !t.Missing {
			cr.missingFromSource[k] = t
			continue
		}
		if !s.Missing && t.Missing {
			cr.missingFromTarget[k] = s
			continue
		}
		if s.Rev != t.Rev {
			cr.mismatch[k] = [2]*SGGetResult{s, t}
			continue
		}
		if d.compareAttachments && !AttachmentDigestsMatch(s.Attachments, t.Attachments) {
			cr.mismatch[k] = [2]*SGGetResult{s, t}
		}
	}
}

type collectionDiff struct {
	Mismatch          map[string][2]*SGGetResult `json:"Mismatch"`
	MissingFromSource map[string]*SGGetResult    `json:"MissingFromSource"`
	MissingFromTarget map[string]*SGGetResult    `json:"MissingFromTarget"`
}

func (d *SGMutationDiffer) writeOutputs() error {
	// Structure output by collection name for human readability.
	out := make(map[string]*collectionDiff, len(d.resultsByCol))
	for srcColId, cr := range d.resultsByCol {
		name := d.colIdNames[srcColId]
		if name == "" {
			name = fmt.Sprintf("colId_%d", srcColId)
		}
		out[name] = &collectionDiff{
			Mismatch:          cr.mismatch,
			MissingFromSource: cr.missingFromSource,
			MissingFromTarget: cr.missingFromTarget,
		}
	}
	bytes, err := json.Marshal(out)
	if err != nil {
		return err
	}
	mainFile := d.mutationDifferDir + base.FileDirDelimiter + base.MutationDiffFileName + d.factory.GetSuffix()
	if err := writeAll(d.factory, mainFile, bytes); err != nil {
		return err
	}
	if len(d.keysWithError) > 0 {
		errBytes, _ := json.Marshal(d.keysWithError)
		errFile := d.mutationDifferDir + base.FileDirDelimiter + base.DiffErrorKeysFileName + d.factory.GetSuffix()
		if err := writeAll(d.factory, errFile, errBytes); err != nil {
			return err
		}
	}
	return nil
}

func writeAll(factory *file.Factory, path string, data []byte) error {
	f, err := factory.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, base.FileModeReadWrite, file.WriteMode)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func isKeyNotFoundError(err error) bool {
	return err != nil && strings.Contains(err.Error(), gocbcore.ErrDocumentNotFound.Error())
}
