package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fasttime"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/querytracer"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/timeutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/uint64set"
)

type legacyIndexDBs struct {
	idbPrev *legacyIndexDB
	idbCurr *legacyIndexDB
}

func (dbs *legacyIndexDBs) incRef() {
	if dbs == nil {
		// No legacy indexDBs, nothing to increment reference count.
		return
	}

	if dbs.idbPrev != nil {
		dbs.idbPrev.incRef()
	}
	if dbs.idbCurr != nil {
		dbs.idbCurr.incRef()
	}
}

func (dbs *legacyIndexDBs) decRef() {
	if dbs == nil {
		// No legacy indexDBs, nothing to decrement reference count.
		return
	}

	if dbs.idbPrev != nil {
		dbs.idbPrev.decRef()
	}
	if dbs.idbCurr != nil {
		dbs.idbCurr.decRef()
	}
}

func (dbs *legacyIndexDBs) appendTo(dst []indexDBWithType) []indexDBWithType {
	if dbs == nil {
		// No legacy indexDBs, nothing to append.
		return dst
	}

	if dbs.idbPrev != nil {
		idbt := indexDBWithType{
			idb: dbs.idbPrev.idb,
			t:   indexDBTypeLegacyPrev,
		}
		dst = append(dst, idbt)
	}
	if dbs.idbCurr != nil {
		idbt := indexDBWithType{
			idb: dbs.idbCurr.idb,
			t:   indexDBTypeLegacyCurr,
		}
		dst = append(dst, idbt)
	}
	return dst
}

func (dbs *legacyIndexDBs) getIDBPrev() *indexDB {
	if dbs == nil || dbs.idbPrev == nil {
		return nil
	}
	return dbs.idbPrev.idb
}

func (dbs *legacyIndexDBs) getIDBCurr() *indexDB {
	if dbs == nil || dbs.idbCurr == nil {
		return nil
	}
	return dbs.idbCurr.idb
}

func (s *Storage) mustOpenLegacyIndexDBTables(path string) *legacyIndexDBs {
	offloadedNames := s.mustListOffloadedLegacyIndexDBs(path)

	// Search for the two most recent tables: prev and curr.

	// Placing the regexp inside the func in order to keep legacy code close to
	// each other and because this function is called only once on startup.
	indexDBTableNameRegexp := regexp.MustCompile("^[0-9A-F]{16}$")
	var des []os.DirEntry
	if fs.IsPathExist(path) {
		des = fs.MustReadDir(path)
	}
	var tableNames []string
	for _, de := range des {
		if !fs.IsDirOrSymlink(de) {
			// Skip non-directories.
			continue
		}
		tableName := de.Name()
		if !indexDBTableNameRegexp.MatchString(tableName) {
			// Skip invalid directories.
			continue
		}
		tableDirPath := filepath.Join(path, tableName)
		if fs.IsPartiallyRemovedDir(tableDirPath) {
			// Finish the removal of partially deleted directory, which can occur
			// when the directory was removed during unclean shutdown.
			fs.MustRemoveDir(tableDirPath)
			continue
		}
		tableNames = append(tableNames, tableName)
	}
	for tableName := range offloadedNames {
		tableNames = append(tableNames, tableName)
	}
	slices.Sort(tableNames)

	if len(tableNames) > 3 {
		// Remove all the tables except the last three tables.
		for _, tn := range tableNames[:len(tableNames)-3] {
			pathToRemove := filepath.Join(path, tn)
			logger.Infof("removing obsolete indexdb dir %q...", pathToRemove)
			fs.MustRemoveDir(pathToRemove)
			logger.Infof("removed obsolete indexdb dir %q", pathToRemove)
		}
		fs.MustSyncPath(path)
		tableNames = tableNames[len(tableNames)-3:]
	}
	if len(tableNames) == 3 {
		// Also remove next idb.
		pathToRemove := filepath.Join(path, tableNames[2])
		logger.Infof("removing next indexdb dir %q...", pathToRemove)
		fs.MustRemoveDir(pathToRemove)
		logger.Infof("removed next indexdb dir %q", pathToRemove)
		fs.MustSyncPath(path)
		tableNames = tableNames[:2]
	}

	numIDBs := len(tableNames)
	legacyIDBs := &legacyIndexDBs{}

	if numIDBs == 0 {
		return nil
	}

	if numIDBs > 1 {
		tableName := tableNames[1]
		currPath := filepath.Join(path, tableName)
		offloaded := offloadedNames[tableName]
		legacyIDBs.idbCurr = mustOpenLegacyIndexDB(currPath, s, offloaded)
	}

	if numIDBs > 0 {
		tableName := tableNames[0]
		prevPath := filepath.Join(path, tableName)
		offloaded := offloadedNames[tableName]
		legacyIDBs.idbPrev = mustOpenLegacyIndexDB(prevPath, s, offloaded)
	}

	return legacyIDBs
}

// mustListOffloadedLegacyIndexDBs returns names of legacy indexDBs at legacyIDBPath, which are offloaded to object storage.
//
// It removes local copies of the offloaded indexDBs and the remains of interrupted offloads from object storage.
func (s *Storage) mustListOffloadedLegacyIndexDBs(legacyIDBPath string) map[string]bool {
	offloaded := make(map[string]bool)
	if s.objFS == nil {
		return offloaded
	}

	objFS := s.objFS
	legacyIDBPathRemote := mustGetRelPath(s.path, legacyIDBPath)
	tableNames, err := objFS.ListDirs(legacyIDBPathRemote)
	if err != nil {
		logger.Panicf("FATAL: cannot list legacy indexDBs at %q: %s", objFS.GetPath(legacyIDBPathRemote), err)
	}
	for _, tableName := range tableNames {
		tablePath := filepath.Join(legacyIDBPath, tableName)
		tablePathRemote := path.Join(legacyIDBPathRemote, tableName)
		partsFileRemote := path.Join(tablePathRemote, partsFilename)

		isOffloaded, err := objFS.IsFileExist(partsFileRemote)
		if err != nil {
			logger.Panicf("FATAL: cannot check whether legacy indexDB %q is offloaded: %s", tableName, err)
		}
		isLocal := fs.IsPathExist(tablePath)

		switch {
		case isOffloaded:
			if isLocal {
				// Local data may remain if the process was stopped before removing it after the offload.
				logger.Warnf("removing local data at %q, since the indexDB %q is already offloaded to object storage", tablePath, tableName)
				fs.MustRemoveDir(tablePath)
			}
			offloaded[tableName] = true
		case !isLocal:
			// The remains of the interrupted offload or drop.
			logger.Infof("removing incomplete indexDB %q from object storage", tableName)
			mustDropRemoteLegacyIndexDB(objFS, tablePathRemote)
		}
	}
	return offloaded
}

func (s *Storage) hasLegacyIndexDBs() bool {
	return s.legacyIndexDBs.Load() != nil
}

func (s *Storage) getLegacyIndexDBs() *legacyIndexDBs {
	legacyIDBs := s.legacyIndexDBs.Load()
	legacyIDBs.incRef()
	return legacyIDBs
}

func (s *Storage) putLegacyIndexDBs(legacyIDBs *legacyIndexDBs) {
	legacyIDBs.decRef()
}

func (s *Storage) legacyNextRetentionSeconds() int64 {
	return s.legacyNextRotationTimestamp.Load() - int64(fasttime.UnixTimestamp())
}

func (s *Storage) startLegacyRetentionWatcher() {
	if !s.hasLegacyIndexDBs() {
		return
	}
	s.legacyRetentionWatcherWG.Go(s.legacyRetentionWatcher)
}

func (s *Storage) legacyRetentionWatcher() {
	for {
		d := s.legacyNextRetentionSeconds()
		select {
		case <-s.stopCh:
			return
		case currentTime := <-time.After(time.Second * time.Duration(d)):
			s.legacyMustRotateIndexDB(currentTime)
			if !s.hasLegacyIndexDBs() {
				return
			}
		}
	}
}

func (s *Storage) startLegacyOffloadWatcher() {
	if s.offloadMsecs <= 0 || !s.hasLegacyIndexDBs() {
		return
	}
	s.legacyOffloadWatcherWG.Go(s.legacyOffloadWatcher)
}

// legacyOffloadWatcher offloads legacy indexDBs to object storage.
//
// It runs separately from offloadWatcher, since legacy indexDBs may be big and their offload may take a lot of time.
func (s *Storage) legacyOffloadWatcher() {
	const d = time.Minute
	ticker := time.NewTicker(timeutil.AddJitterToDuration(d))
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
		}
		if err := s.legacyOffloadIndexDBs(); err != nil {
			if errors.Is(err, errForciblyStopped) {
				return
			}
			logger.Errorf("cannot offload legacy indexDBs to object storage; retrying in %s: %s", d, err)
		}
	}
}

// legacyOffloadIndexDBs offloads legacy indexDBs to object storage.
//
// Legacy indexDBs are read-only, so they are offloaded without waiting for -offload.period.
func (s *Storage) legacyOffloadIndexDBs() error {
	// Hold the lock during the whole offload, so the rotation cannot drop indexDBs concurrently.
	s.legacyIndexDBsLock.Lock()
	defer s.legacyIndexDBsLock.Unlock()

	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs == nil {
		return nil
	}

	if db := legacyIDBs.idbPrev; db != nil && !db.idb.offloaded {
		dbRemote, err := db.offload(s.stopCh)
		if err != nil {
			return fmt.Errorf("cannot offload legacy indexDB %q: %w", db.idb.name, err)
		}
		legacyIDBs = &legacyIndexDBs{
			idbPrev: dbRemote,
			idbCurr: legacyIDBs.idbCurr,
		}
		s.legacyIndexDBs.Store(legacyIDBs)
		db.scheduleToDrop()
		db.decRef()
	}

	if db := legacyIDBs.idbCurr; db != nil && !db.idb.offloaded {
		dbRemote, err := db.offload(s.stopCh)
		if err != nil {
			return fmt.Errorf("cannot offload legacy indexDB %q: %w", db.idb.name, err)
		}
		legacyIDBs = &legacyIndexDBs{
			idbPrev: legacyIDBs.idbPrev,
			idbCurr: dbRemote,
		}
		s.legacyIndexDBs.Store(legacyIDBs)
		db.scheduleToDrop()
		db.decRef()
	}
	return nil
}

// LegacySetRetentionTimezoneOffset sets the offset, which is used for
// calculating the time for legacy indexdb rotation.
//
// See https://github.com/VictoriaMetrics/VictoriaMetrics/pull/2574
func LegacySetRetentionTimezoneOffset(offset time.Duration) {
	legacyRetentionTimezoneOffsetSecs = int64(offset.Seconds())
}

var legacyRetentionTimezoneOffsetSecs int64

func legacyNextRetentionDeadlineSeconds(atSecs, retentionSecs, offsetSecs int64) int64 {
	// Round retentionSecs to days. This guarantees that per-day inverted index works as expected
	const secsPerDay = 24 * 3600
	retentionSecs = ((retentionSecs + secsPerDay - 1) / secsPerDay) * secsPerDay

	// Schedule the deadline to +4 hours from the next retention period start
	// because of historical reasons - see https://github.com/VictoriaMetrics/VictoriaMetrics/issues/248
	offsetSecs -= 4 * 3600

	// Make sure that offsetSecs doesn't exceed retentionSecs
	offsetSecs %= retentionSecs

	// align the retention deadline to multiples of retentionSecs
	// This makes the deadline independent of atSecs.
	deadline := ((atSecs + offsetSecs + retentionSecs - 1) / retentionSecs) * retentionSecs

	// Apply the provided offsetSecs
	deadline -= offsetSecs

	return deadline
}

func (s *Storage) legacyCreateSnapshot(ctx context.Context, snapshotName, srcDir, dstDir string) error {
	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs == nil {
		return nil
	}

	idbSnapshot := filepath.Join(srcDir, indexdbDirname, snapshotsDirname, snapshotName)
	if idbPrev := legacyIDBs.getIDBPrev(); idbPrev != nil {
		if idbPrev.offloaded {
			logger.Warnf("skipping legacy indexDB %q offloaded to object storage during snapshot creation", idbPrev.name)
		} else {
			prevSnapshot := filepath.Join(idbSnapshot, idbPrev.name)
			if err := idbPrev.tb.LegacyCreateSnapshotAt(ctx, prevSnapshot); err != nil {
				return err
			}
		}
	}
	if idbCurr := legacyIDBs.getIDBCurr(); idbCurr != nil {
		if idbCurr.offloaded {
			logger.Warnf("skipping legacy indexDB %q offloaded to object storage during snapshot creation", idbCurr.name)
		} else {
			currSnapshot := filepath.Join(idbSnapshot, idbCurr.name)
			if err := idbCurr.tb.LegacyCreateSnapshotAt(ctx, currSnapshot); err != nil {
				return err
			}
		}
	}
	// idbSnapshot is missing if all the legacy indexDBs are offloaded.
	fs.MustMkdirIfNotExist(idbSnapshot)
	dstIdbDir := filepath.Join(dstDir, indexdbDirname)
	fs.MustSymlinkRelative(idbSnapshot, dstIdbDir)
	return nil
}

func (s *Storage) legacyMustRotateIndexDB(currentTime time.Time) {
	s.legacyIndexDBsLock.Lock()
	defer s.legacyIndexDBsLock.Unlock()

	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs == nil {
		// No legacy indexDBs, nothing to rotate.
		return
	}

	legacyIDBs.idbPrev.scheduleToDrop()
	legacyIDBs.idbPrev.decRef()

	var rotatedLegacyIDBs *legacyIndexDBs

	if legacyIDBs.idbCurr != nil {
		rotatedLegacyIDBs = &legacyIndexDBs{
			idbPrev: legacyIDBs.idbCurr,
		}
	}
	s.legacyIndexDBs.Store(rotatedLegacyIDBs)

	// Update nextRotationTimestamp
	nextRotationTimestamp := currentTime.Unix() + s.retentionMsecs/1000
	s.legacyNextRotationTimestamp.Store(nextRotationTimestamp)
}

func (s *Storage) legacyDeleteSeries(ctx context.Context, qt *querytracer.Tracer, tfss []*TagFilters, maxMetrics int) (*uint64set.Set, error) {
	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs == nil {
		// No legacy indexDBs, nothing to delete.
		return nil, nil
	}

	all := &uint64set.Set{}

	if idbPrev := legacyIDBs.getIDBPrev(); idbPrev != nil {
		qt.Printf("start deleting from previous legacy indexDB")
		dmis, err := idbPrev.DeleteSeries(ctx, qt, tfss, maxMetrics)
		if err != nil {
			return nil, err
		}
		qt.Printf("deleted %d metricIDs from previous legacy indexDB", dmis.Len())
		all.Union(dmis)
	}

	if idbCurr := legacyIDBs.getIDBCurr(); idbCurr != nil {
		qt.Printf("start deleting from current legacy indexDB")
		dmis, err := idbCurr.DeleteSeries(ctx, qt, tfss, maxMetrics)
		if err != nil {
			return nil, err
		}
		qt.Printf("deleted %d metricIDs from current legacy indexDB", dmis.Len())
		all.Union(dmis)
	}

	return all, nil
}

func (s *Storage) legacyDebugFlush() {
	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs == nil {
		return
	}

	if idbPrev := legacyIDBs.getIDBPrev(); idbPrev != nil {
		idbPrev.tb.DebugFlush()
	}
	if idbCurr := legacyIDBs.getIDBCurr(); idbCurr != nil {
		idbCurr.tb.DebugFlush()
	}
}

func (s *Storage) legacyNotifyReadWriteMode() {
	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs == nil {
		return
	}

	if idbPrev := legacyIDBs.getIDBPrev(); idbPrev != nil {
		idbPrev.tb.NotifyReadWriteMode()
	}
	if idbCurr := legacyIDBs.getIDBCurr(); idbCurr != nil {
		idbCurr.tb.NotifyReadWriteMode()
	}
}

func (s *Storage) legacyUpdateMetrics(m *Metrics) {
	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs == nil {
		return
	}

	if legacyIDBs.idbPrev != nil {
		legacyIDBs.idbPrev.UpdateMetrics(&m.TableMetrics.IndexDBMetrics)
	}
	if legacyIDBs.idbCurr != nil {
		legacyIDBs.idbCurr.UpdateMetrics(&m.TableMetrics.IndexDBMetrics)
	}
}

func (s *Storage) legacyMustCloseIndexDBs() {
	legacyIDBs := s.legacyIndexDBs.Load()
	if legacyIDBs == nil {
		return
	}

	if legacyIDBs.idbPrev != nil {
		legacyIDBs.idbPrev.MustClose()
	}
	if legacyIDBs.idbCurr != nil {
		legacyIDBs.idbCurr.MustClose()
	}
}

func (s *Storage) legacyGetTSDBStatus(ctx context.Context, qt *querytracer.Tracer, accountID, projectID uint32, tfss []*TagFilters, date uint64, focusLabel string, topN, maxMetrics int) (*TSDBStatus, error) {
	legacyIDBs := s.getLegacyIndexDBs()
	defer s.putLegacyIndexDBs(legacyIDBs)

	if legacyIDBs.getIDBCurr() != nil {
		idbName := legacyIDBs.getIDBCurr().name
		qt.Printf("collect TSDB status in current legacy indexDB %s", idbName)
		res, err := legacyIDBs.getIDBCurr().GetTSDBStatus(ctx, qt, accountID, projectID, tfss, date, focusLabel, topN, maxMetrics)
		if err != nil {
			return nil, err
		}
		if res.hasEntries() {
			qt.Printf("collected TSDB status in current legacy indexDB %s", idbName)
			return res, nil
		} else {
			qt.Printf("TSDB status was not found in current legacy indexDB %s", idbName)
		}
	}

	if legacyIDBs.getIDBPrev() != nil {
		idbName := legacyIDBs.getIDBPrev().name
		qt.Printf("collect TSDB status in previous legacy indexDB %s", idbName)
		res, err := legacyIDBs.getIDBPrev().GetTSDBStatus(ctx, qt, accountID, projectID, tfss, date, focusLabel, topN, maxMetrics)
		if err != nil {
			return nil, err
		}
		if res.hasEntries() {
			qt.Printf("collected TSDB status in previous legacy indexDB %s", idbName)
			return res, nil
		} else {
			qt.Printf("TSDB status was not found in previous legacy indexDB %s", idbName)
		}
	}

	return &TSDBStatus{}, nil
}
