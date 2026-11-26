package storage

import (
	"bytes"
	"path"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/objectstorage"
)

// legacyIndexDB is a wrapper around indexDB that provides reference counting
type legacyIndexDB struct {
	// The number of references to legacyIndexDB struct.
	refCount atomic.Int32

	// if the mustDrop is set to true, then the legacyIndexDB must be dropped after refCount reaches zero.
	mustDrop atomic.Bool

	idb *indexDB
}

func (db *legacyIndexDB) incRef() {
	db.refCount.Add(1)
}

func (db *legacyIndexDB) decRef() {
	n := db.refCount.Add(-1)
	if n < 0 {
		logger.Panicf("BUG: %q negative refCount: %d", db.idb.name, n)
	}
	if n > 0 {
		return
	}

	tbPath := db.idb.tb.Path()
	objFS := db.idb.s.objFS
	offloaded := db.idb.offloaded
	db.idb.MustClose()

	if !db.mustDrop.Load() {
		return
	}

	if offloaded {
		logger.Infof("dropping indexDB %q from object storage", tbPath)
		mustDropRemoteLegacyIndexDB(objFS, tbPath)
		logger.Infof("indexDB %q has been dropped from object storage", tbPath)
		return
	}

	logger.Infof("dropping indexDB %q", tbPath)
	fs.MustRemoveDir(tbPath)
	logger.Infof("indexDB %q has been dropped", tbPath)
}

// mustDropRemoteLegacyIndexDB removes the legacy indexDB at remotePath from objFS.
func mustDropRemoteLegacyIndexDB(objFS objectstorage.FS, remotePath string) {
	// Remove parts.json at first, so the indexDB isn't opened from object storage
	// if the process is stopped in the middle of the removal.
	partsFileRemote := path.Join(remotePath, partsFilename)
	if err := objFS.DeleteFiles([]string{partsFileRemote}); err != nil {
		logger.Panicf("FATAL: cannot remove %q: %s", objFS.GetPath(partsFileRemote), err)
	}
	if err := objFS.DeletePrefix(remotePath); err != nil {
		logger.Panicf("FATAL: cannot remove indexDB from %q: %s", objFS.GetPath(remotePath), err)
	}
}

func (db *legacyIndexDB) scheduleToDrop() {
	db.mustDrop.Store(true)
}

func (db *legacyIndexDB) MustClose() {
	rc := db.refCount.Load()
	if rc != 1 {
		logger.Fatalf("BUG: %q unexpected legacy indexDB refCount: %d", db.idb.name, rc)
	}
	db.decRef()
}

func (db *legacyIndexDB) UpdateMetrics(m *IndexDBMetrics) {
	db.idb.UpdateMetrics(m)
	m.IndexDBRefCount += uint64(db.refCount.Load())
}

// mustOpenLegacyIndexDB opens legacy index db from the given path.
//
// The last segment of the path should contain unique hex value which
// will be then used as indexDB.generation
func mustOpenLegacyIndexDB(path string, s *Storage, offloaded bool) *legacyIndexDB {
	name := filepath.Base(path)
	id, err := strconv.ParseUint(name, 16, 64)
	if err != nil {
		logger.Panicf("FATAL: cannot parse indexdb path %q: %s", path, err)
	}

	tr := TimeRange{
		MinTimestamp: 0,
		// Legacy indexDBs can store entries up to now+2d at most, since
		// pre-v1.133.0 versions accepted timestamps up to 2d in the future
		// (timezone shifts) while -futureRetention is not supported by them.
		MaxTimestamp: time.Now().Add(2 * 24 * time.Hour).UnixMilli(),
	}
	var idb *indexDB
	if offloaded {
		idbPathRemote := mustGetRelPath(s.path, path)
		idb = mustOpenRemoteIndexDB(id, tr, name, idbPathRemote, s)
	} else {
		idb = mustOpenIndexDB(id, tr, name, path, s, &s.isReadOnly, true)
	}
	legacyIDB := &legacyIndexDB{idb: idb}
	legacyIDB.incRef()
	return legacyIDB
}

// offload uploads db to object storage and returns db opened from object storage.
func (db *legacyIndexDB) offload(stopCh <-chan struct{}) (*legacyIndexDB, error) {
	if db.idb.offloaded {
		logger.Panicf("BUG: legacy indexDB %q is already offloaded", db.idb.name)
	}
	start := time.Now()

	s := db.idb.s
	objFS := s.objFS
	idbPath := db.idb.tb.Path()
	partPaths := db.idb.tb.PrepareForOffload()

	idbPathRemote := mustGetRelPath(s.path, idbPath)
	partsFile := filepath.Join(idbPath, partsFilename)
	partsFileRemote := path.Join(idbPathRemote, partsFilename)

	// parts.json marks the offloaded indexDB as complete, so it must be uploaded last.
	if err := uploadParts(stopCh, objFS, s.offloadRateLimiter, idbPathRemote, partPaths); err != nil {
		return nil, err
	}
	if err := uploadFile(stopCh, objFS, s.offloadRateLimiter, partsFile, partsFileRemote); err != nil {
		return nil, err
	}

	dbRemote := mustOpenLegacyIndexDB(idbPath, s, true)

	took := time.Since(start)
	logger.Infof("legacy indexDB %q was offloaded to object storage in %.3f seconds", db.idb.name, took.Seconds())
	return dbRemote, nil
}

func (db *indexDB) legacyContainsTimeRange(accountID, projectID uint32, tr TimeRange) bool {
	if !db.noRegisterNewSeries.Load() {
		// indexDB could register new time series - it is not safe to cache minMissingTimestamp
		//
		// In practice, db.noRegisterNewSeries is always true for legacy
		// indexDBs and always false for partition indexDBs.
		return true
	}

	// At this point, we know it is a legacy indexDB.

	// vmsingle does not have tenants and therefore has just one key.
	// While vmstorage can potentially have many tenants and the actual
	// accountID and projectID will be set from the request.
	key := TenantToken{
		AccountID: accountID,
		ProjectID: projectID,
	}
	db.legacyMinMissingTimestampByKeyLock.Lock()
	minMissingTimestamp, ok := db.legacyMinMissingTimestampByKey[key]
	db.legacyMinMissingTimestampByKeyLock.Unlock()

	if ok && tr.MinTimestamp >= minMissingTimestamp {
		// Fast path.
		return false
	}

	// Slow path.
	is := db.getIndexSearch(accountID, projectID)
	defer db.putIndexSearch(is)
	if is.legacyContainsTimeRange(tr) {
		return true
	}

	db.legacyMinMissingTimestampByKeyLock.Lock()
	minMissingTimestamp, ok = db.legacyMinMissingTimestampByKey[key]
	if !ok || tr.MinTimestamp < minMissingTimestamp {
		db.legacyMinMissingTimestampByKey[key] = tr.MinTimestamp
	}
	db.legacyMinMissingTimestampByKeyLock.Unlock()

	return false
}

func (is *indexSearch) legacyContainsTimeRange(tr TimeRange) bool {
	// Verify whether the tr.MinTimestamp is included into `ts` or is smaller than the minimum date stored in `ts`.
	// Do not check whether tr.MaxTimestamp is included into `ts` or is bigger than the max date stored in `ts` for performance reasons.
	// This means that this func can return true if `tr` is located below the min date stored in `ts`.
	// This is OK, since this case isn't encountered too much in practice.
	// The main practical case allows skipping searching in prev indexdb (`ts`) when `tr`
	// is located above the max date stored there.
	minDate := uint64(tr.MinTimestamp) / msecPerDay

	kb := &is.kb
	kb.B = is.marshalCommonPrefix(kb.B[:0], nsPrefixDateToMetricID)
	prefix := kb.B
	kb.B = encoding.MarshalUint64(kb.B, minDate)

	ts := &is.ts
	ts.Seek(kb.B)
	if !ts.NextItem() {
		if err := ts.Error(); err != nil {
			logger.Panicf("FATAL: error when searching for minDate=%d, prefix %q: %s", minDate, kb.B, err)
		}
		return false
	}
	if !bytes.HasPrefix(ts.Item, prefix) {
		// minDate exceeds max date from ts.
		return false
	}
	return true
}
