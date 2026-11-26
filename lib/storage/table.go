package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/valyala/fastrand"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/cgroup"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fasttime"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/objectstorage"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/timeutil"
)

var finalDedupScheduleInterval = time.Hour

// SetFinalDedupScheduleInterval configures the interval for checking when the final deduplication process should start.
func SetFinalDedupScheduleInterval(d time.Duration) {
	finalDedupScheduleInterval = d
}

// table represents a single table with time series data.
type table struct {
	path                string
	smallPartitionsPath string
	bigPartitionsPath   string
	indexDBPath         string

	// TODO(@rtm0): Do not depend on Storage.
	s *Storage

	ptws     []*partitionWrapper
	ptwsLock sync.Mutex
	// offloadedMaxTimestamp is the maximum timestamp of partitions offloaded before the table was opened.
	offloadedMaxTimestamp int64

	stopCh chan struct{}

	retentionWatcherWG sync.WaitGroup
	offloadWatcherWG   sync.WaitGroup
	forceMergeWG       sync.WaitGroup

	historicalMergeWatcherWG sync.WaitGroup
}

// partitionWrapper provides refcounting mechanism for the partition.
type partitionWrapper struct {
	// refCount is the number of open references to partitionWrapper.
	refCount atomic.Int32

	// if mustDrop is true, then the partition must be dropped after refCount reaches zero.
	mustDrop atomic.Bool

	pt *partition
}

func (ptw *partitionWrapper) incRef() {
	ptw.refCount.Add(1)
}

func (ptw *partitionWrapper) decRef() {
	n := ptw.refCount.Add(-1)
	if n < 0 {
		logger.Panicf("BUG: pts.refCount must be positive; got %d", n)
	}
	if n > 0 {
		return
	}

	// refCount is zero. Close the partition.
	ptw.pt.MustClose()

	if !ptw.mustDrop.Load() {
		ptw.pt = nil
		return
	}

	// Drop the partition.
	ptw.pt.Drop()
	ptw.pt = nil
}

func (ptw *partitionWrapper) scheduleToDrop() {
	ptw.mustDrop.Store(true)
}

// mustOpenTable opens a table on the given path.
//
// The table is created if it doesn't exist.
func mustOpenTable(path string, s *Storage) *table {
	path = filepath.Clean(path)

	// Create a directory for the table if it doesn't exist yet.
	fs.MustMkdirIfNotExist(path)

	// Create directories for small and big partitions if they don't exist yet.
	smallPartitionsPath := filepath.Join(path, smallDirname)
	fs.MustMkdirIfNotExist(smallPartitionsPath)

	smallSnapshotsPath := filepath.Join(smallPartitionsPath, snapshotsDirname)
	fs.MustMkdirIfNotExist(smallSnapshotsPath)

	bigPartitionsPath := filepath.Join(path, bigDirname)
	fs.MustMkdirIfNotExist(bigPartitionsPath)

	bigSnapshotsPath := filepath.Join(bigPartitionsPath, snapshotsDirname)
	fs.MustMkdirIfNotExist(bigSnapshotsPath)

	indexDBPath := filepath.Join(path, indexdbDirname)
	fs.MustMkdirIfNotExist(indexDBPath)

	// Open partitions.
	pts := mustOpenPartitions(smallPartitionsPath, bigPartitionsPath, indexDBPath, s)

	// Make sure all the directories inside the path are properly synced.
	fs.MustSyncPathAndParentDir(path)

	tb := &table{
		path:                path,
		smallPartitionsPath: smallPartitionsPath,
		bigPartitionsPath:   bigPartitionsPath,
		indexDBPath:         indexDBPath,
		s:                   s,

		stopCh: make(chan struct{}),
	}
	for _, pt := range pts {
		if pt.offloaded {
			tb.offloadedMaxTimestamp = max(tb.offloadedMaxTimestamp, pt.tr.MaxTimestamp)
		}
		tb.addPartitionLocked(pt)
	}
	tb.startRetentionWatcher()
	tb.startOffloadWatcher()
	tb.startHistoricalMergeWatcher()
	return tb
}

// CreateSnapshot creates a table snapshot and returns the paths to the small parts, big parts, and indexDB.
// On cancellation, it returns empty paths and the context error.
func (tb *table) CreateSnapshot(ctx context.Context, snapshotName string) (_, _, _ string, err error) {
	startTime := time.Now()
	logger.Infof("creating table snapshot of %q...", tb.path)

	ptws := tb.GetAllPartitions(nil)
	defer tb.PutPartitions(ptws)

	dstSmallDir := filepath.Join(tb.path, smallDirname, snapshotsDirname, snapshotName)
	fs.MustMkdirFailIfExist(dstSmallDir)

	dstBigDir := filepath.Join(tb.path, bigDirname, snapshotsDirname, snapshotName)
	fs.MustMkdirFailIfExist(dstBigDir)

	dstIndexDBDir := filepath.Join(tb.path, indexdbDirname, snapshotsDirname, snapshotName)
	fs.MustMkdirFailIfExist(dstIndexDBDir)

	defer func() {
		if err != nil {
			logger.Errorf("creating table snapshot for %q at (%q, %q, %q) failed after %.3f seconds: %s",
				tb.path, dstSmallDir, dstBigDir, dstIndexDBDir, time.Since(startTime).Seconds(), err)
		}
	}()

	for _, ptw := range ptws {
		if err := ctx.Err(); err != nil {
			return "", "", "", err
		}
		if ptw.pt.offloaded {
			logger.Warnf("skipping partition %q offloaded to object storage during snapshot creation", ptw.pt.name)
			continue
		}
		smallPath := filepath.Join(dstSmallDir, ptw.pt.name)
		bigPath := filepath.Join(dstBigDir, ptw.pt.name)
		indexDBPath := filepath.Join(dstIndexDBDir, ptw.pt.name)
		if err := ptw.pt.CreateSnapshotAt(ctx, smallPath, bigPath, indexDBPath); err != nil {
			return "", "", "", err
		}
	}

	fs.MustSyncPathAndParentDir(dstSmallDir)
	fs.MustSyncPathAndParentDir(dstBigDir)
	fs.MustSyncPathAndParentDir(dstIndexDBDir)

	logger.Infof("created table snapshot for %q at (%q, %q, %q) in %.3f seconds", tb.path, dstSmallDir, dstBigDir, dstIndexDBDir, time.Since(startTime).Seconds())
	return dstSmallDir, dstBigDir, dstIndexDBDir, nil
}

// MustDeleteSnapshot deletes snapshot with the given snapshotName.
func (tb *table) MustDeleteSnapshot(snapshotName string) {
	smallDir := filepath.Join(tb.path, smallDirname, snapshotsDirname, snapshotName)
	fs.MustRemoveDir(smallDir)
	bigDir := filepath.Join(tb.path, bigDirname, snapshotsDirname, snapshotName)
	fs.MustRemoveDir(bigDir)
	indexDBDir := filepath.Join(tb.path, indexdbDirname, snapshotsDirname, snapshotName)
	fs.MustRemoveDir(indexDBDir)
}

func (tb *table) addPartitionLocked(pt *partition) {
	_ = tb.addPartitionWrapperLocked(pt)
	// It is expected that the caller of this method will eventually decrement
	// the pt refCount.
}

func (tb *table) addPartitionWrapperLocked(pt *partition) *partitionWrapper {
	ptw := &partitionWrapper{
		pt: pt,
	}
	ptw.incRef()

	tb.ptws = append(tb.ptws, ptw)
	return ptw
}

// MustClose closes the table.
//
// This func must be called only when there are no goroutines using the
// table, such as ones that ingest or retrieve time series samples or index
// data.
func (tb *table) MustClose() {
	close(tb.stopCh)
	tb.retentionWatcherWG.Wait()
	tb.historicalMergeWatcherWG.Wait()
	tb.forceMergeWG.Wait()
	tb.offloadWatcherWG.Wait()

	tb.ptwsLock.Lock()
	ptws := tb.ptws
	tb.ptws = nil
	tb.ptwsLock.Unlock()

	for _, ptw := range ptws {
		if n := ptw.refCount.Load(); n != 1 {
			logger.Panicf("BUG: unexpected refCount=%d when closing the partition; probably there are pending searches", n)
		}
		ptw.decRef()
	}
}

// DebugFlush flushes all pending raw index and data rows, so they become
// visible to search.
//
// This function is for debug purposes only.
func (tb *table) DebugFlush() {
	ptws := tb.GetAllPartitions(nil)
	defer tb.PutPartitions(ptws)

	for _, ptw := range ptws {
		ptw.pt.DebugFlush()
	}
}

func (tb *table) NotifyReadWriteMode() {
	tb.ptwsLock.Lock()
	for _, ptw := range tb.ptws {
		ptw.pt.NotifyReadWriteMode()
	}
	tb.ptwsLock.Unlock()
}

// TableMetrics contains essential metrics for the table.
type TableMetrics struct {
	partitionMetrics

	// LastPartition contains metrics for the last partition.
	// These metrics are important, since the majority of data ingestion
	// and querying goes to the last partition.
	LastPartition partitionMetrics

	PartitionsRefCount uint64
}

// UpdateMetrics updates m with metrics from tb.
func (tb *table) UpdateMetrics(m *TableMetrics) {
	ptws := tb.GetAllPartitions(nil)
	defer tb.PutPartitions(ptws)

	for _, ptw := range ptws {
		ptw.pt.UpdateMetrics(&m.partitionMetrics)
		m.PartitionsRefCount += uint64(ptw.refCount.Load())
	}

	// Collect separate metrics for the last partition.
	// select current month partition as last partition
	// because partition with biggest minTimestamp could be empty at the last day of current month
	// when a partition for the next month is created at updateNextDayMetricIDs
	currentMonthTimestamp := time.Now().UnixMilli()
	for _, ptw := range ptws {
		if ptw.pt.tr.contains(currentMonthTimestamp) {
			ptw.pt.UpdateMetrics(&m.LastPartition)
			break
		}
	}
}

// ForceMergePartitions force-merges partitions in tb with names starting from the given partitionNamePrefix.
//
// Partitions are merged sequentially in order to reduce load on the system.
func (tb *table) ForceMergePartitions(partitionNamePrefix string) error {
	ptws := tb.GetAllPartitions(nil)
	defer tb.PutPartitions(ptws)

	tb.forceMergeWG.Add(1)
	defer tb.forceMergeWG.Done()

	offloaded := 0
	for _, ptw := range ptws {
		if !strings.HasPrefix(ptw.pt.name, partitionNamePrefix) {
			continue
		}
		if ptw.pt.offloaded {
			offloaded++
			continue
		}
		logger.Infof("starting forced merge for partition %q", ptw.pt.name)
		startTime := time.Now()
		if err := ptw.pt.ForceMergeAllParts(tb.stopCh); err != nil {
			return fmt.Errorf("cannot complete forced merge for partition %q: %w", ptw.pt.name, err)
		}
		logger.Infof("forced merge for partition %q has been finished in %.3f seconds", ptw.pt.name, time.Since(startTime).Seconds())
	}
	if offloaded > 0 {
		logger.Warnf("cannot force merge %d partitions because they are offloaded to object storage", offloaded)
	}
	return nil
}

// MustAddRows adds the given rows to the table tb.
func (tb *table) MustAddRows(rows []rawRow) {
	if len(rows) == 0 {
		return
	}

	// Verify whether all the rows may be added to a single partition.
	ptwsX := getPartitionWrappers()
	defer putPartitionWrappers(ptwsX)

	ptwsX.a = tb.GetAllPartitions(ptwsX.a[:0])
	ptws := ptwsX.a
	for i, ptw := range ptws {
		singlePt := true
		for j := range rows {
			if !ptw.pt.HasTimestamp(rows[j].Timestamp) {
				singlePt = false
				break
			}
		}
		if !singlePt {
			continue
		}

		if i != 0 {
			// Move the partition with the matching rows to the front of tb.ptws,
			// so it will be detected faster next time.
			tb.ptwsLock.Lock()
			for j := range tb.ptws {
				if ptw == tb.ptws[j] {
					tb.ptws[0], tb.ptws[j] = tb.ptws[j], tb.ptws[0]
					break
				}
			}
			tb.ptwsLock.Unlock()
		}

		// Fast path - add all the rows into the ptw.
		ptw.pt.AddRows(rows)
		tb.PutPartitions(ptws)
		return
	}

	// Slower path - split rows into per-partition buckets.
	ptBuckets := make(map[*partitionWrapper][]rawRow)
	var missingRows []rawRow
	for i := range rows {
		r := &rows[i]
		ptFound := false
		for _, ptw := range ptws {
			if ptw.pt.HasTimestamp(r.Timestamp) {
				ptBuckets[ptw] = append(ptBuckets[ptw], *r)
				ptFound = true
				break
			}
		}
		if !ptFound {
			missingRows = append(missingRows, *r)
		}
	}

	for ptw, ptRows := range ptBuckets {
		ptw.pt.AddRows(ptRows)
	}
	tb.PutPartitions(ptws)
	if len(missingRows) == 0 {
		return
	}

	// The slowest path - there are rows that don't fit any existing partition.
	// Create new partitions for these rows.
	// Do this under tb.ptwsLock.
	minTimestamp, maxTimestamp := tb.getMinMaxIngestionTimestamps()
	tb.ptwsLock.Lock()
	for i := range missingRows {
		r := &missingRows[i]

		if r.Timestamp < minTimestamp || r.Timestamp > maxTimestamp {
			// Silently skip row outside retention, since it should be deleted anyway.
			continue
		}

		// Make sure the partition for the r hasn't been added by another goroutines.
		ptFound := false
		for _, ptw := range tb.ptws {
			if ptw.pt.HasTimestamp(r.Timestamp) {
				ptFound = true
				ptw.pt.AddRows(missingRows[i : i+1])
				break
			}
		}
		if ptFound {
			continue
		}

		pt := mustCreatePartition(r.Timestamp, tb.smallPartitionsPath, tb.bigPartitionsPath, tb.indexDBPath, tb.s)
		pt.AddRows(missingRows[i : i+1])
		tb.addPartitionLocked(pt)
	}
	tb.ptwsLock.Unlock()
}

// MustGetIndexDBIDByHour returns the id of the indexDB which contains the
// provided hour. If the indexDB does not exist it will be created.
func (tb *table) MustGetIndexDBIDByHour(hour uint64) uint64 {
	ts := int64(hour * msecPerHour)
	ptw := tb.MustGetPartition(ts)
	defer tb.PutPartition(ptw)
	return ptw.pt.idb.id
}

// getMinMaxRetentionTimestamps returns the minimum and maximum timestamps
// allowed by the configured -retentionPeriod and -futureRetention.
//
// It is used for checking whether the given time range is fully covered
// by the retention, e.g. for -denyQueriesOutsideRetention.
func (tb *table) getMinMaxRetentionTimestamps() (int64, int64) {
	return tb.getMinMaxTimestampsForAge(tb.s.retentionMsecs)
}

// getMinMaxIngestionTimestamps returns the minimum and maximum timestamps
// allowed for newly ingested rows.
//
// The minimum timestamp is bound by -maxBackfillAge instead of -retentionPeriod,
// since -maxBackfillAge can be configured to reject backfilled rows with historical
// timestamps stricter than the full -retentionPeriod window.
//
// The minimum timestamp is also bound by -offload.period if offloading is enabled,
// since offloaded partitions are read-only.
func (tb *table) getMinMaxIngestionTimestamps() (int64, int64) {
	minAgeMsecs := tb.s.maxBackfillAgeMsecs
	if tb.s.offloadMsecs > 0 {
		// Partitions older than -offload.period are read-only, since they are offloaded to object storage.
		minAgeMsecs = min(minAgeMsecs, tb.s.offloadMsecs)
	}
	minTimestamp, maxTimestamp := tb.getMinMaxTimestampsForAge(minAgeMsecs)
	// Partitions offloaded before the start may be newer than now-offload.period if -offload.period was increased or unset.
	minTimestamp = max(minTimestamp, tb.offloadedMaxTimestamp+1)
	return minTimestamp, maxTimestamp
}

func (tb *table) getMinMaxTimestampsForAge(minAgeMsecs int64) (int64, int64) {
	now := int64(fasttime.UnixTimestamp() * 1000)
	minTimestamp := now - minAgeMsecs
	if minTimestamp < minUnixMilli {
		minTimestamp = minUnixMilli
	}
	maxTimestamp := int64(maxUnixMilli)
	if maxUnixMilli-now > tb.s.futureRetentionMsecs {
		maxTimestamp = now + tb.s.futureRetentionMsecs
	}
	return minTimestamp, maxTimestamp
}

func (tb *table) startRetentionWatcher() {
	tb.retentionWatcherWG.Go(tb.retentionWatcher)
}

func (tb *table) retentionWatcher() {
	d := timeutil.AddJitterToDuration(time.Minute)
	ticker := time.NewTicker(d)
	defer ticker.Stop()
	for {
		select {
		case <-tb.stopCh:
			return
		case <-ticker.C:
		}

		nowMsecs := int64(fasttime.UnixTimestamp() * 1000)
		minTimestamp := nowMsecs - tb.s.retentionMsecs
		maxTimestamp := nowMsecs + tb.s.futureRetentionMsecs
		var ptwsDrop []*partitionWrapper
		tb.ptwsLock.Lock()
		dst := tb.ptws[:0]
		for _, ptw := range tb.ptws {
			if ptw.pt.tr.MaxTimestamp < minTimestamp || ptw.pt.tr.MinTimestamp > maxTimestamp {
				ptwsDrop = append(ptwsDrop, ptw)
			} else {
				dst = append(dst, ptw)
			}
		}
		tb.ptws = dst
		tb.ptwsLock.Unlock()

		if len(ptwsDrop) == 0 {
			continue
		}

		// There are partitions to drop. Drop them.

		// Remove table references from partitions, so they will be eventually
		// closed and dropped after all the pending searches are done.
		for _, ptw := range ptwsDrop {
			ptw.scheduleToDrop()
			ptw.decRef()
		}
	}
}

func (tb *table) startOffloadWatcher() {
	if tb.s.offloadMsecs <= 0 {
		// Offloading is disabled.
		return
	}
	tb.offloadWatcherWG.Go(tb.offloadWatcher)
}

// offloadWatcher periodically offloads partitions older than -offload.period to object storage.
func (tb *table) offloadWatcher() {
	const d = time.Minute
	ticker := time.NewTicker(timeutil.AddJitterToDuration(d))
	defer ticker.Stop()

	for {
		select {
		case <-tb.stopCh:
			return
		case <-ticker.C:
		}
		if err := tb.offloadPartitions(); err != nil {
			if errors.Is(err, errForciblyStopped) {
				return
			}
			logger.Errorf("cannot offload partitions to object storage; retrying in %s: %s", d, err)
		}
	}
}

// offloadDelay is the delay after the -offload.period boundary before offloading a partition.
//
// Samples are accepted until the -offload.period boundary, so the delay guarantees that all the accepted samples
// are flushed to the partition before its offload.
const offloadDelay = time.Hour

// offloadPartitions offloads partitions with all the samples older than -offload.period to object storage.
func (tb *table) offloadPartitions() error {
	nowMsecs := int64(fasttime.UnixTimestamp() * 1000)
	offloadThresholdMsecs := nowMsecs - tb.s.offloadMsecs - offloadDelay.Milliseconds()

	for {
		ptw := tb.getPartitionToOffload(offloadThresholdMsecs)
		if ptw == nil {
			return nil
		}
		ptRemote, ok, err := ptw.pt.offload(tb.stopCh)
		if err != nil {
			tb.PutPartition(ptw)
			return fmt.Errorf("cannot offload partition %q: %w", ptw.pt.name, err)
		}
		if !ok {
			// The partition parts are being merged, so retry on the next offloadWatcher iteration.
			logger.Infof("postponing offload of partition %q to object storage, since its parts are being merged", ptw.pt.name)
			tb.PutPartition(ptw)
			return nil
		}
		tb.replacePartition(ptw, ptRemote)
		tb.PutPartition(ptw)
	}
}

// getPartitionToOffload returns the oldest partition with all the samples older than offloadThresholdMsecs, which isn't offloaded yet.
//
// The returned partition must be released with PutPartition.
func (tb *table) getPartitionToOffload(offloadThresholdMsecs int64) *partitionWrapper {
	tb.ptwsLock.Lock()
	defer tb.ptwsLock.Unlock()

	var ptwOldest *partitionWrapper
	for _, ptw := range tb.ptws {
		pt := ptw.pt
		if pt.offloaded || pt.tr.MaxTimestamp >= offloadThresholdMsecs {
			continue
		}
		if ptwOldest == nil || pt.tr.MinTimestamp < ptwOldest.pt.tr.MinTimestamp {
			ptwOldest = ptw
		}
	}
	if ptwOldest != nil {
		ptwOldest.incRef()
	}
	return ptwOldest
}

// replacePartition replaces ptwOld with ptNew in tb.
//
// ptwOld is dropped after all the searches release it.
func (tb *table) replacePartition(ptwOld *partitionWrapper, ptNew *partition) {
	ptwNew := &partitionWrapper{
		pt: ptNew,
	}
	ptwNew.incRef()

	tb.ptwsLock.Lock()
	idx := slices.Index(tb.ptws, ptwOld)
	if idx >= 0 {
		tb.ptws[idx] = ptwNew
	}
	tb.ptwsLock.Unlock()
	if idx < 0 {
		// ptwOld has been concurrently dropped by retentionWatcher, so drop ptNew too.
		logger.Warnf("partition %q was dropped before completing object storage offload", ptwOld.pt.name)
		ptwNew.scheduleToDrop()
		ptwNew.decRef()
		return
	}
	ptwOld.scheduleToDrop()
	ptwOld.decRef()
}

func (tb *table) startHistoricalMergeWatcher() {
	tb.historicalMergeWatcherWG.Go(tb.historicalMergeWatcher)
}

func (tb *table) historicalMergeWatcher() {
	if !isDedupEnabled() {
		// Deduplication and retentionFilters are disabled.
		return
	}

	f := func() {
		ptws := tb.GetAllPartitions(nil)
		defer tb.PutPartitions(ptws)
		timestamp := timestampFromTime(time.Now())
		currentPartitionName := timestampToPartitionName(timestamp)

		var ptwsToMerge []*partitionWrapper
		for _, ptw := range ptws {
			if ptw.pt.offloaded {
				// Offloaded partitions are read-only.
				continue
			}
			if ptw.pt.name == currentPartitionName {
				// Do not run force merge for the current month.
				// For the current month, the samples are continuously
				// deduplicated and retention filters applied by the background in-memory, small, and big part
				// merge tasks. See:
				// - partition.mergeParts() in partition.go and
				// - Block.deduplicateSamplesDuringMerge() in block.go.
				// - blockStreamMerger.getRetentionDeadline() in block_stream_merger.go
				continue
			}
			mergeScheduled := false
			if ptw.pt.isFinalDedupNeeded() {
				// mark partition with final deduplication marker
				ptw.pt.isDedupScheduled.Store(true)
				mergeScheduled = true
			}
			if mergeScheduled {
				ptwsToMerge = append(ptwsToMerge, ptw)
			}
		}
		for _, ptw := range ptwsToMerge {
			t := time.Now()
			pt := ptw.pt
			var logContext []string
			var logErrContext []string
			if pt.isDedupScheduled.Load() {
				logContext = append(logContext, "removing duplicate samples")
				logErrContext = append(logErrContext, "remove duplicate samples")
			}

			logger.Infof("start %s for partition (%s, %s)", strings.Join(logContext, " and "), pt.bigPartsPath, pt.smallPartsPath)
			if err := pt.ForceMergeAllParts(tb.stopCh); err != nil {
				logger.Errorf("cannot %s for partition (%s, %s): %s", strings.Join(logErrContext, " and "), pt.bigPartsPath, pt.smallPartsPath, err)
			}
			logger.Infof("finished %s for partition (%s, %s) in %.3f seconds", strings.Join(logContext, " and "), pt.bigPartsPath, pt.smallPartsPath, time.Since(t).Seconds())

			pt.isDedupScheduled.Store(false)
		}
	}

	// adds 25% jitter in order to prevent thundering herd problem
	// https://github.com/VictoriaMetrics/VictoriaMetrics/issues/7880
	addJitter := func(d time.Duration) time.Duration {
		dv := d / 4
		p := float64(fastrand.Uint32()) / (1 << 32)
		return d + time.Duration(p*float64(dv))
	}
	d := addJitter(finalDedupScheduleInterval)
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-tb.stopCh:
			return
		case <-t.C:
			f()
		}
	}
}

// MustGetPartition returns a partition that corresponds to the given timestamp.
//
// If the partition does not exist yet, it will be created.
//
// The function increments the ref counter for the found partition.
// The returned partition must be passed to PutPartition when no longer needed.
func (tb *table) MustGetPartition(timestamp int64) *partitionWrapper {
	tb.ptwsLock.Lock()
	defer tb.ptwsLock.Unlock()

	ptw := tb.getPartitionLocked(timestamp)
	if ptw != nil {
		return ptw
	}

	pt := mustCreatePartition(timestamp, tb.smallPartitionsPath, tb.bigPartitionsPath, tb.indexDBPath, tb.s)
	ptw = tb.addPartitionWrapperLocked(pt)
	ptw.incRef()
	return ptw
}

// GetPartition returns a partition that corresponds to the given timestamp or
// nil if such partition does not exist.
//
// If the partition is found, the function increments its ref counter. When no
// longer needed, the returned partition must be passed to PutPartition to
// decrement its ref counter.
func (tb *table) GetPartition(timestamp int64) *partitionWrapper {
	tb.ptwsLock.Lock()
	defer tb.ptwsLock.Unlock()
	return tb.getPartitionLocked(timestamp)
}

func (tb *table) getPartitionLocked(timestamp int64) *partitionWrapper {
	for _, ptw := range tb.ptws {
		if ptw.pt.HasTimestamp(timestamp) {
			ptw.incRef()
			return ptw
		}
	}
	return nil
}

// GetAllPartitions appends tb's partitions snapshot to dst and returns the result.
//
// The returned partitions must be passed to PutPartitions
// when they no longer needed.
func (tb *table) GetAllPartitions(dst []*partitionWrapper) []*partitionWrapper {
	tb.ptwsLock.Lock()
	for _, ptw := range tb.ptws {
		ptw.incRef()
		dst = append(dst, ptw)
	}
	tb.ptwsLock.Unlock()

	return dst
}

// GetPartitions returns snapshot of partitions whose time ranges overlap with the
// given time range.
//
// The returned partitions must be passed to PutPartitions
// when they no longer needed.
func (tb *table) GetPartitions(tr TimeRange) []*partitionWrapper {
	tb.ptwsLock.Lock()
	defer tb.ptwsLock.Unlock()

	var ptws []*partitionWrapper

	for _, ptw := range tb.ptws {
		if ptw.pt.tr.overlapsWith(tr) {
			ptw.incRef()
			ptws = append(ptws, ptw)
		}
	}

	return ptws
}

// PutPartition decrements the ref counter for the given partition.
func (tb *table) PutPartition(ptw *partitionWrapper) {
	ptw.decRef()
}

// PutPartitions deregisters ptws obtained via GetAllPartitions or GetPartitions.
func (tb *table) PutPartitions(ptws []*partitionWrapper) {
	for _, ptw := range ptws {
		tb.PutPartition(ptw)
	}
}

func mustOpenPartitions(smallPartitionsPath, bigPartitionsPath, indexDBPath string, s *Storage) []*partition {
	// Certain partition directories in either `big` or `small` dir may be missing
	// after restoring from backup. So populate partition names from both dirs.
	localNames := make(map[string]bool)
	mustPopulatePartitionNames(smallPartitionsPath, localNames)
	mustPopulatePartitionNames(bigPartitionsPath, localNames)
	mustPopulatePartitionNames(indexDBPath, localNames)

	var remoteNames map[string]bool
	if s.objFS != nil {
		// Offload is enabled, list remote partitions.
		remoteNames = mustListRemotePartitions(s, smallPartitionsPath, bigPartitionsPath, indexDBPath)
	}

	ptNames := maps.Clone(localNames)
	maps.Copy(ptNames, remoteNames)

	var pts []*partition
	var ptsLock sync.Mutex

	// Open partitions in parallel. This should reduce the time needed for opening multiple partitions.
	var wg sync.WaitGroup
	concurrencyLimiterCh := make(chan struct{}, cgroup.AvailableCPUs())
	for ptName := range ptNames {
		concurrencyLimiterCh <- struct{}{}

		wg.Go(func() {
			defer func() { <-concurrencyLimiterCh }()

			smallPartsPath := filepath.Join(smallPartitionsPath, ptName)
			bigPartsPath := filepath.Join(bigPartitionsPath, ptName)
			indexDBPartsPath := filepath.Join(indexDBPath, ptName)

			isRemote := remoteNames[ptName]
			isLocal := localNames[ptName]
			offloaded := false
			if isRemote {
				// parts.json is uploaded last and acts as a marker that the partition upload is complete.
				partsFileRemote := path.Join(mustGetRelPath(s.path, smallPartsPath), partsFilename)
				ok, err := s.objFS.IsFileExist(partsFileRemote)
				if err != nil {
					logger.Panicf("FATAL: cannot check whether partition %q is offloaded: %s", ptName, err)
				}
				offloaded = ok
			}

			var pt *partition
			switch {
			case offloaded:
				if isLocal {
					mustDropLocalCopyOfOffloadedPartition(s, smallPartsPath, bigPartsPath, indexDBPartsPath)
				}
				pt = mustOpenRemotePartition(smallPartsPath, bigPartsPath, indexDBPartsPath, s)
			case isRemote && !isLocal:
				// The remains of the interrupted offload or drop.
				logger.Infof("removing incomplete partition %q from object storage", ptName)
				mustDropRemotePartition(s, smallPartsPath, bigPartsPath, indexDBPartsPath)
				return
			default:
				pt = mustOpenPartition(smallPartsPath, bigPartsPath, indexDBPartsPath, s)
			}

			ptsLock.Lock()
			pts = append(pts, pt)
			ptsLock.Unlock()
		})
	}
	wg.Wait()

	return pts
}

// mustListRemotePartitions returns names of partitions found in object storage.
func mustListRemotePartitions(s *Storage, smallPartitionsPath, bigPartitionsPath, indexDBPath string) map[string]bool {
	partitions := make(map[string]bool)
	smallPartitionsPathRemote := mustGetRelPath(s.path, smallPartitionsPath)
	bigPartitionsPathRemote := mustGetRelPath(s.path, bigPartitionsPath)
	indexDBPathRemote := mustGetRelPath(s.path, indexDBPath)

	var smallNames, bigNames, indexDBNames []string
	var wg sync.WaitGroup
	wg.Go(func() {
		smallNames = mustListRemotePartitionNames(s.objFS, smallPartitionsPathRemote)
	})
	wg.Go(func() {
		bigNames = mustListRemotePartitionNames(s.objFS, bigPartitionsPathRemote)
	})
	wg.Go(func() {
		indexDBNames = mustListRemotePartitionNames(s.objFS, indexDBPathRemote)
	})
	wg.Wait()

	for _, names := range [][]string{smallNames, bigNames, indexDBNames} {
		for _, ptName := range names {
			partitions[ptName] = true
		}
	}
	return partitions
}

func mustListRemotePartitionNames(objFS objectstorage.FS, path string) []string {
	ptNames, err := objFS.ListDirs(path)
	if err != nil {
		logger.Panicf("FATAL: cannot list partitions at %q: %s", objFS.GetPath(path), err)
	}
	return ptNames
}

func mustPopulatePartitionNames(partitionsPath string, ptNames map[string]bool) {
	des := fs.MustReadDir(partitionsPath)
	for _, de := range des {
		if !fs.IsDirOrSymlink(de) {
			// Skip non-directories
			continue
		}
		ptName := de.Name()
		if ptName == snapshotsDirname {
			// Skip directory with snapshots
			continue
		}
		ptDirPath := filepath.Join(partitionsPath, ptName)
		if fs.IsPartiallyRemovedDir(ptDirPath) {
			// Finish the removal of partially deleted partition directories.
			// Partially deleted partition directories may occur when unclean shutdown happens
			// in the middle of directory removal.
			fs.MustRemoveDir(ptDirPath)
			continue
		}
		ptNames[ptName] = true
	}
}

type partitionWrappers struct {
	a []*partitionWrapper
}

func getPartitionWrappers() *partitionWrappers {
	v := ptwsPool.Get()
	if v == nil {
		return &partitionWrappers{}
	}
	return v.(*partitionWrappers)
}

func putPartitionWrappers(ptwsX *partitionWrappers) {
	ptwsX.a = ptwsX.a[:0]
	ptwsPool.Put(ptwsX)
}

var ptwsPool sync.Pool
