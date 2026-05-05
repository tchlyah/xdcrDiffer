// Copyright (c) 2026 Couchbase, Inc.
// Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the License at
//   http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software distributed under the
// License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing permissions
// and limitations under the License.

package dcp

import (
	xdcrLog "github.com/couchbase/goxdcr/v8/log"
	fh "github.com/couchbase/xdcrDiffer/fileHandler"
)

// XDCRProcessor implements MutationProcessor for the XDCR differ binary format.
// It owns the FileHandler so DcpDriver only has to talk to MutationProcessor.
type XDCRProcessor struct {
	fileHandler *fh.FileHandler
	logger      *xdcrLog.CommonLogger
}

func NewXDCRProcessor(fileHandler *fh.FileHandler, logger *xdcrLog.CommonLogger) *XDCRProcessor {
	return &XDCRProcessor{fileHandler: fileHandler, logger: logger}
}

func (p *XDCRProcessor) Initialize() error { return p.fileHandler.Initialize() }
func (p *XDCRProcessor) Close()            { p.fileHandler.Close() }

func (p *XDCRProcessor) ProcessMutation(mut *Mutation) error {
	bucket, err := p.fileHandler.GetBucket(mut.Key, mut.Vbno)
	if err != nil {
		p.logger.Errorf("failed to write mutation for document %s with cas %v revID %v. err=%v", mut.Key, mut.Cas, mut.RevId, err)
		return err
	}
	ret, err := mut.Serialize()
	if err != nil {
		p.logger.Errorf("error in Serializing the mutation pertaining to the document with the key:%v ,err:%v\n", mut.Key, err)
		return err
	}
	return bucket.Write(ret)
}
