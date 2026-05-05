// Copyright (c) 2026 Couchbase, Inc.
// Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the License at
//   http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software distributed under the
// License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
// either express or implied. See the License for the specific language governing permissions
// and limitations under the License.

// Command sgDiffer compares two clusters replicating via Inter-Sync-Gateway-Replication (ISGR)
// at the Sync Gateway document layer. Pre-SG-4.0 only — see docs/superpowers/specs/2026-05-04-sg-differ-design.md.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	xdcrBase "github.com/couchbase/goxdcr/v8/base"
	xdcrLog "github.com/couchbase/goxdcr/v8/log"
	"github.com/couchbase/goxdcr/v8/metadata"
	xdcrUtils "github.com/couchbase/goxdcr/v8/utils"
	"github.com/couchbase/xdcrDiffer/base"
	"github.com/couchbase/xdcrDiffer/dcp"
	"github.com/couchbase/xdcrDiffer/differ"
	"github.com/couchbase/xdcrDiffer/encryption"
	"github.com/couchbase/xdcrDiffer/file"
	fh "github.com/couchbase/xdcrDiffer/fileHandler"
	"github.com/couchbase/xdcrDiffer/sgdcp"
	"github.com/couchbase/xdcrDiffer/sgdiffer"
	"github.com/couchbase/xdcrDiffer/utils"
)

type sgOptions struct {
	sourceURL          string
	sourceBucket       string
	sourceUser         string
	sourcePassword     string
	sourceScope        string
	sourceCollection   string
	targetURL          string
	targetBucket       string
	targetUser         string
	targetPassword     string
	targetScope        string
	targetCollection   string
	compareAttachments bool
	numberOfWorkers    int
	numberOfBins       int
	outputDir          string
	checkpointDir      string
	timeout            int
	numberOfRetries    int
	mutationBatchSize  int
	debugMode          bool
}

var sgOpts sgOptions

func sgArgParse() {
	flag.StringVar(&sgOpts.sourceURL, "sourceURL", "", "source ns_server URL host:port")
	flag.StringVar(&sgOpts.sourceBucket, "sourceBucket", "", "source bucket")
	flag.StringVar(&sgOpts.sourceUser, "sourceUser", "", "source username")
	flag.StringVar(&sgOpts.sourcePassword, "sourcePassword", "", "source password")
	flag.StringVar(&sgOpts.sourceScope, "sourceScope", "_default", "source scope (default: _default)")
	flag.StringVar(&sgOpts.sourceCollection, "sourceCollection", "_default", "source collection (default: _default)")
	flag.StringVar(&sgOpts.targetURL, "targetURL", "", "target ns_server URL host:port")
	flag.StringVar(&sgOpts.targetBucket, "targetBucket", "", "target bucket")
	flag.StringVar(&sgOpts.targetUser, "targetUser", "", "target username")
	flag.StringVar(&sgOpts.targetPassword, "targetPassword", "", "target password")
	flag.StringVar(&sgOpts.targetScope, "targetScope", "_default", "target scope (default: _default)")
	flag.StringVar(&sgOpts.targetCollection, "targetCollection", "_default", "target collection (default: _default)")
	flag.BoolVar(&sgOpts.compareAttachments, "compareAttachments", false, "compare _sync attachment digests")
	flag.IntVar(&sgOpts.numberOfWorkers, "numberOfWorkers", 10, "number of parallel DCP/diff workers")
	flag.IntVar(&sgOpts.numberOfBins, "numberOfBins", 10, "file bins per vbucket")
	flag.StringVar(&sgOpts.outputDir, "outputDir", "outputs", "output directory")
	flag.StringVar(&sgOpts.checkpointDir, "checkpointDir", "outputs/checkpoint", "checkpoint directory")
	flag.IntVar(&sgOpts.timeout, "timeout", 60, "verify GET timeout seconds")
	flag.IntVar(&sgOpts.numberOfRetries, "numberOfRetries", 0, "verify retry count")
	flag.IntVar(&sgOpts.mutationBatchSize, "mutationDifferBatchSize", 100, "verify batch size")
	flag.BoolVar(&sgOpts.debugMode, "debugMode", false, "enable debug logging")
	flag.Parse()
}

func validateRequired() error {
	missing := []string{}
	check := func(name, val string) {
		if val == "" {
			missing = append(missing, name)
		}
	}
	check("sourceURL", sgOpts.sourceURL)
	check("sourceBucket", sgOpts.sourceBucket)
	check("sourceUser", sgOpts.sourceUser)
	check("sourcePassword", sgOpts.sourcePassword)
	check("targetURL", sgOpts.targetURL)
	check("targetBucket", sgOpts.targetBucket)
	check("targetUser", sgOpts.targetUser)
	check("targetPassword", sgOpts.targetPassword)
	if len(missing) > 0 {
		return fmt.Errorf("missing required flags: %v", missing)
	}
	return nil
}

func main() {
	sgArgParse()
	if err := validateRequired(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		flag.Usage()
		os.Exit(2)
	}

	if sgOpts.debugMode {
		xdcrLog.DefaultLoggerContext.SetLogLevel(xdcrLog.LogLevelDebug)
	}
	logger := xdcrLog.NewLogger("sgDiffer", xdcrLog.DefaultLoggerContext)

	srcDir := sgOpts.outputDir + base.FileDirDelimiter + "sg-source"
	tgtDir := sgOpts.outputDir + base.FileDirDelimiter + "sg-target"
	mutationDir := sgOpts.outputDir + base.FileDirDelimiter + "sg-mutationDiff"
	fileDiffDir := sgOpts.outputDir + base.FileDirDelimiter + "sg-fileDiff"

	for _, d := range []string{srcDir, tgtDir, mutationDir, fileDiffDir, sgOpts.checkpointDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			logger.Errorf("mkdir %s: %v", d, err)
			os.Exit(1)
		}
	}

	factory := file.NewFactory(false, encryption.PBKDF2, nil)
	xUtils := xdcrUtils.NewUtilities()

	srcRef, err := metadata.NewRemoteClusterReference("", "sgSource", sgOpts.sourceURL, sgOpts.sourceUser, sgOpts.sourcePassword, "", false, "", nil, nil, nil, nil)
	if err != nil {
		logger.Errorf("source ref: %v", err)
		os.Exit(1)
	}
	tgtRef, err := metadata.NewRemoteClusterReference("", "sgTarget", sgOpts.targetURL, sgOpts.targetUser, sgOpts.targetPassword, "", false, "", nil, nil, nil, nil)
	if err != nil {
		logger.Errorf("target ref: %v", err)
		os.Exit(1)
	}

	caps := metadata.UnitTestGetCollectionsCapability()

	srcColID, err := lookupCollectionID(sgOpts.sourceURL, sgOpts.sourceBucket, sgOpts.sourceUser, sgOpts.sourcePassword, sgOpts.sourceScope, sgOpts.sourceCollection)
	if err != nil {
		logger.Errorf("source collection lookup %s.%s: %v", sgOpts.sourceScope, sgOpts.sourceCollection, err)
		os.Exit(1)
	}
	tgtColID, err := lookupCollectionID(sgOpts.targetURL, sgOpts.targetBucket, sgOpts.targetUser, sgOpts.targetPassword, sgOpts.targetScope, sgOpts.targetCollection)
	if err != nil {
		logger.Errorf("target collection lookup %s.%s: %v", sgOpts.targetScope, sgOpts.targetCollection, err)
		os.Exit(1)
	}
	logger.Infof("source collection %s.%s uid=%d, target collection %s.%s uid=%d",
		sgOpts.sourceScope, sgOpts.sourceCollection, srcColID,
		sgOpts.targetScope, sgOpts.targetCollection, tgtColID)

	srcFH := fh.NewFileHandler(srcDir, base.TraditionalNumberOfVbuckets, sgOpts.numberOfBins, base.BucketBufferCapacity, false, logger, factory)
	tgtFH := fh.NewFileHandler(tgtDir, base.TraditionalNumberOfVbuckets, sgOpts.numberOfBins, base.BucketBufferCapacity, false, logger, factory)
	srcProc := sgdcp.NewSGDcpProcessor(srcFH, logger, sgOpts.compareAttachments)
	tgtProc := sgdcp.NewSGDcpProcessor(tgtFH, logger, sgOpts.compareAttachments)

	bucketOpTimeout := time.Duration(base.BucketOpTimeout) * time.Second
	getStatsRetryInterval := time.Duration(base.GetStatsRetryInterval) * time.Second
	getStatsMaxBackoff := time.Duration(base.GetStatsMaxBackoff) * time.Second

	errChan := make(chan error, 4)
	wg := &sync.WaitGroup{}
	wg.Add(2)

	srcDriver := dcp.NewDcpDriver(logger, base.SourceClusterName, sgOpts.sourceURL, sgOpts.sourceBucket, srcRef,
		sgOpts.checkpointDir, "", "", 1, sgOpts.numberOfWorkers, sgOpts.numberOfBins, base.DcpHandlerChanSize,
		bucketOpTimeout, base.MaxNumOfGetStatsRetry, getStatsRetryInterval, getStatsMaxBackoff,
		base.CheckpointInterval, errChan, wg, true, nil, caps, []uint32{srcColID}, nil, xUtils,
		nil, 0, xdcrBase.FilterExpDelNone, nil, base.TraditionalNumberOfVbuckets, factory, srcProc)
	tgtDriver := dcp.NewDcpDriver(logger, base.TargetClusterName, sgOpts.targetURL, sgOpts.targetBucket, tgtRef,
		sgOpts.checkpointDir, "", "", 1, sgOpts.numberOfWorkers, sgOpts.numberOfBins, base.DcpHandlerChanSize,
		bucketOpTimeout, base.MaxNumOfGetStatsRetry, getStatsRetryInterval, getStatsMaxBackoff,
		base.CheckpointInterval, errChan, wg, true, nil, caps, []uint32{tgtColID}, nil, xUtils,
		nil, 0, xdcrBase.FilterExpDelNone, nil, base.TraditionalNumberOfVbuckets, factory, tgtProc)

	if err := srcDriver.Start(); err != nil {
		logger.Errorf("source dcp start: %v", err)
		os.Exit(1)
	}
	if err := tgtDriver.Start(); err != nil {
		logger.Errorf("target dcp start: %v", err)
		os.Exit(1)
	}
	wg.Wait()

	logger.Infof("sgDiffer: DCP capture complete, running file diff")
	diffKeys, err := runFileDiff(srcDir, tgtDir, factory, logger)
	if err != nil {
		logger.Errorf("file diff: %v", err)
		os.Exit(1)
	}
	logger.Infof("sgDiffer: file diff produced %d candidate keys", len(diffKeys))

	diffKeysFile := fileDiffDir + base.FileDirDelimiter + base.DiffKeysFileName + factory.GetSuffix()
	if err := writeDiffKeys(diffKeysFile, diffKeys, factory); err != nil {
		logger.Errorf("write diff keys: %v", err)
		os.Exit(1)
	}

	logger.Infof("sgDiffer: running mutation differ verify phase")
	mDiffer := sgdiffer.NewSGMutationDiffer(
		sgOpts.sourceBucket, []string{sgOpts.sourceURL}, &base.PasswordAuth{Username: sgOpts.sourceUser, Password: sgOpts.sourcePassword},
		sgOpts.targetBucket, []string{sgOpts.targetURL}, &base.PasswordAuth{Username: sgOpts.targetUser, Password: sgOpts.targetPassword},
		mutationDir, diffKeysFile, sgOpts.numberOfWorkers, sgOpts.mutationBatchSize, sgOpts.timeout, sgOpts.compareAttachments, logger, factory)
	if err := mDiffer.Run(); err != nil {
		logger.Errorf("mutation differ: %v", err)
		os.Exit(1)
	}
	logger.Infof("sgDiffer complete. Results in %v", mutationDir)
}

// lookupCollectionID queries the CB REST API to resolve a scope.collection name pair
// to the uint32 collection UID used by the DCP filter.
func lookupCollectionID(nsServerURL, bucket, user, password, scopeName, collectionName string) (uint32, error) {
	url := fmt.Sprintf("http://%s/pools/default/buckets/%s/scopes", nsServerURL, bucket)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	req.SetBasicAuth(user, password)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("GET %s returned %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	var manifest struct {
		Scopes []struct {
			Name        string `json:"name"`
			Collections []struct {
				Name string `json:"name"`
				UID  string `json:"uid"`
			} `json:"collections"`
		} `json:"scopes"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return 0, err
	}
	for _, s := range manifest.Scopes {
		if s.Name != scopeName {
			continue
		}
		for _, c := range s.Collections {
			if c.Name != collectionName {
				continue
			}
			uid, err := strconv.ParseUint(c.UID, 16, 32)
			if err != nil {
				return 0, fmt.Errorf("parse uid %q: %w", c.UID, err)
			}
			return uint32(uid), nil
		}
	}
	return 0, fmt.Errorf("collection %s.%s not found in bucket %s", scopeName, collectionName, bucket)
}

// runFileDiff iterates per-vb / per-bin SGEntry files, calls FilesDiffer with
// the SG entry reader, and returns the union of diff keys.
func runFileDiff(srcDir, tgtDir string, factory *file.Factory, logger *xdcrLog.CommonLogger) ([]string, error) {
	allKeys := map[string]struct{}{}
	var vbno uint16
	for vbno = 0; vbno < base.TraditionalNumberOfVbuckets; vbno++ {
		for bin := 0; bin < sgOpts.numberOfBins; bin++ {
			srcFile := utils.GetFileName(srcDir, vbno, bin, factory.GetSuffix())
			tgtFile := utils.GetFileName(tgtDir, vbno, bin, factory.GetSuffix())
			if !pairExists(srcFile, tgtFile) {
				continue
			}
			fd, err := differ.NewFilesDifferWithReader(srcFile, tgtFile, nil, nil, nil, logger, factory, sgdiffer.ReadSGEntry)
			if err != nil {
				logger.Warnf("vb %v bin %v: open differ failed: %v", vbno, bin, err)
				continue
			}
			srcDiff, tgtDiff, _, _, err := fd.Diff()
			if err != nil {
				logger.Warnf("vb %v bin %v: diff failed: %v", vbno, bin, err)
				continue
			}
			for _, keys := range srcDiff {
				for _, k := range keys {
					allKeys[k] = struct{}{}
				}
			}
			for _, keys := range tgtDiff {
				for _, k := range keys {
					allKeys[k] = struct{}{}
				}
			}
		}
	}
	out := make([]string, 0, len(allKeys))
	for k := range allKeys {
		out = append(out, k)
	}
	return out, nil
}

func pairExists(a, b string) bool {
	if _, err := os.Stat(a); err != nil {
		return false
	}
	if _, err := os.Stat(b); err != nil {
		return false
	}
	return true
}

// writeDiffKeys writes a {0: [keys...]} map to disk so SGMutationDiffer can read it
// using the existing differ.DiffKeysMap unmarshal path.
func writeDiffKeys(path string, keys []string, factory *file.Factory) error {
	dk := differ.DiffKeysMap{0: keys}
	bytes, err := json.Marshal(dk)
	if err != nil {
		return err
	}
	f, err := factory.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC, base.FileModeReadWrite, file.WriteMode)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(bytes)
	return err
}
