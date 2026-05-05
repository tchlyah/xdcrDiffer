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
	"bytes"
	"sync"
	"testing"

	hlv "github.com/couchbase/goxdcr/v8/hlv"
	xdcrLog "github.com/couchbase/goxdcr/v8/log"
	"github.com/couchbase/xdcrDiffer/sgdcp"
	"github.com/stretchr/testify/assert"
)

var testLogger = xdcrLog.NewLogger("sgdiffer_test", xdcrLog.DefaultLoggerContext)

func makeReadOp(buf *bytes.Reader) func(p []byte) (int, error) {
	return func(p []byte) (int, error) {
		return buf.Read(p)
	}
}

func TestSGSerializeRoundTrip(t *testing.T) {
	a := assert.New(t)

	atts := map[string]string{
		"thumb.png":  "sha1-abc",
		"avatar.jpg": "sha1-def",
	}
	rec := sgdcp.SerializeSGEntry([]byte("doc-1"), 42, false, "3-rev-abc", atts)

	r := bytes.NewReader(rec)
	entry, err := ReadSGEntry(makeReadOp(r), hlv.DocumentSourceId(""))
	a.Nil(err)
	sg := entry.(*SGEntry)
	a.Equal("doc-1", sg.Key)
	a.Equal(uint64(42), sg.Seqno)
	a.Equal("3-rev-abc", sg.CurrentRev)
	a.False(sg.Deleted)
	a.Equal(2, len(sg.Attachments))
	a.Equal("sha1-abc", sg.Attachments["thumb.png"])
	a.Equal("sha1-def", sg.Attachments["avatar.jpg"])
}

func TestSGSerializeRoundTrip_Deleted_NoRev(t *testing.T) {
	a := assert.New(t)
	rec := sgdcp.SerializeSGEntry([]byte("k"), 7, true, "", nil)

	r := bytes.NewReader(rec)
	entry, err := ReadSGEntry(makeReadOp(r), hlv.DocumentSourceId(""))
	a.Nil(err)
	sg := entry.(*SGEntry)
	a.Equal("k", sg.Key)
	a.True(sg.Deleted)
	a.Equal("", sg.CurrentRev)
	a.Nil(sg.Attachments)
}

func TestSGEntry_Diff_Match(t *testing.T) {
	a := assert.New(t)
	e1 := &SGEntry{Key: "k", CurrentRev: "1-abc"}
	e2 := &SGEntry{Key: "k", CurrentRev: "1-abc"}
	keyCmp, match := e1.Diff(e2)
	a.Equal(0, keyCmp)
	a.True(match)
}

func TestSGEntry_Diff_RevMismatch(t *testing.T) {
	a := assert.New(t)
	e1 := &SGEntry{Key: "k", CurrentRev: "1-abc"}
	e2 := &SGEntry{Key: "k", CurrentRev: "2-def"}
	keyCmp, match := e1.Diff(e2)
	a.Equal(0, keyCmp)
	a.False(match)
}

func TestSGEntry_Diff_TombstoneBothSides(t *testing.T) {
	a := assert.New(t)
	e1 := &SGEntry{Key: "k", Deleted: true}
	e2 := &SGEntry{Key: "k", Deleted: true}
	_, match := e1.Diff(e2)
	a.True(match)
}

func TestSGEntry_Diff_TombstoneDrift(t *testing.T) {
	a := assert.New(t)
	e1 := &SGEntry{Key: "k", Deleted: true}
	e2 := &SGEntry{Key: "k", CurrentRev: "1-abc"}
	_, match := e1.Diff(e2)
	a.False(match)
}

func TestSGEntry_Diff_KeyOrder(t *testing.T) {
	a := assert.New(t)
	a_ := &SGEntry{Key: "a"}
	b_ := &SGEntry{Key: "b"}
	cmp, match := a_.Diff(b_)
	a.Equal(-1, cmp)
	a.False(match)
	cmp2, match2 := b_.Diff(a_)
	a.Equal(1, cmp2)
	a.False(match2)
}

func TestSGEntry_Diff_Attachments(t *testing.T) {
	a := assert.New(t)
	e1 := &SGEntry{Key: "k", CurrentRev: "1-x", Attachments: map[string]string{"a": "h1"}}
	e2 := &SGEntry{Key: "k", CurrentRev: "1-x", Attachments: map[string]string{"a": "h1"}}
	_, match := e1.Diff(e2)
	a.True(match)

	e2.Attachments["a"] = "h2"
	_, match = e1.Diff(e2)
	a.False(match)

	// nil vs non-nil → mismatch
	e3 := &SGEntry{Key: "k", CurrentRev: "1-x"}
	e4 := &SGEntry{Key: "k", CurrentRev: "1-x", Attachments: map[string]string{"a": "h1"}}
	_, match = e3.Diff(e4)
	a.False(match)
}

func TestSGLoader_RoundTripMultiple(t *testing.T) {
	a := assert.New(t)

	rec1 := sgdcp.SerializeSGEntry([]byte("alpha"), 1, false, "1-aaa", nil)
	rec2 := sgdcp.SerializeSGEntry([]byte("bravo"), 2, true, "", nil)
	rec3 := sgdcp.SerializeSGEntry([]byte("charlie"), 3, false, "5-ccc", map[string]string{"x": "h"})

	combined := append(append(rec1, rec2...), rec3...)
	r := bytes.NewReader(combined)
	op := makeReadOp(r)

	e1, err := ReadSGEntry(op, "")
	a.Nil(err)
	a.Equal("alpha", e1.GetKey())

	e2, err := ReadSGEntry(op, "")
	a.Nil(err)
	a.Equal("bravo", e2.GetKey())
	a.True(e2.(*SGEntry).Deleted)

	e3, err := ReadSGEntry(op, "")
	a.Nil(err)
	a.Equal("charlie", e3.GetKey())
	a.Equal("h", e3.(*SGEntry).Attachments["x"])
}

func TestSGMutationDiffer_MergeBatch(t *testing.T) {
	a := assert.New(t)

	d := &SGMutationDiffer{
		mismatch:           make(map[string][2]*SGGetResult),
		missingFromSource:  make(map[string]*SGGetResult),
		missingFromTarget:  make(map[string]*SGGetResult),
		mu:                 sync.Mutex{},
		compareAttachments: false,
		logger:             testLogger,
	}

	keys := []string{"k_match", "k_missing_src", "k_missing_tgt", "k_rev_diff", "k_both_missing", "k_err", "k_no_result"}

	src := map[string]*SGGetResult{
		"k_match":        {Key: "k_match", Rev: "1-x"},
		"k_missing_src":  {Key: "k_missing_src", Missing: true},
		"k_missing_tgt":  {Key: "k_missing_tgt", Rev: "1-x"},
		"k_rev_diff":     {Key: "k_rev_diff", Rev: "1-aaa"},
		"k_both_missing": {Key: "k_both_missing", Missing: true},
		"k_err":          {Key: "k_err", Err: "boom"},
		// k_no_result intentionally omitted
	}
	tgt := map[string]*SGGetResult{
		"k_match":        {Key: "k_match", Rev: "1-x"},
		"k_missing_src":  {Key: "k_missing_src", Rev: "1-x"},
		"k_missing_tgt":  {Key: "k_missing_tgt", Missing: true},
		"k_rev_diff":     {Key: "k_rev_diff", Rev: "2-bbb"},
		"k_both_missing": {Key: "k_both_missing", Missing: true},
		"k_err":          {Key: "k_err", Rev: "1-x"},
		"k_no_result":    {Key: "k_no_result", Rev: "1-x"},
	}

	d.mergeBatch(keys, src, tgt)

	a.Contains(d.missingFromSource, "k_missing_src")
	a.Contains(d.missingFromTarget, "k_missing_tgt")
	a.Contains(d.mismatch, "k_rev_diff")
	a.NotContains(d.mismatch, "k_match")
	a.NotContains(d.mismatch, "k_both_missing")
	a.Contains(d.keysWithError, "k_err")
	a.Contains(d.keysWithError, "k_no_result")
}

func TestAttachmentDigestsMatch(t *testing.T) {
	a := assert.New(t)
	a.True(AttachmentDigestsMatch(nil, nil))
	a.True(AttachmentDigestsMatch(map[string]string{}, nil))
	a.True(AttachmentDigestsMatch(map[string]string{"a": "1"}, map[string]string{"a": "1"}))
	a.False(AttachmentDigestsMatch(map[string]string{"a": "1"}, map[string]string{"a": "2"}))
	a.False(AttachmentDigestsMatch(map[string]string{"a": "1"}, map[string]string{"b": "1"}))
	a.False(AttachmentDigestsMatch(map[string]string{"a": "1"}, map[string]string{"a": "1", "b": "2"}))
}
