package main

import (
	"flag"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/mergeset"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
)

var (
	path                  = flag.String("path", "/tmp/mergeset", "path to mergeset table dir")
	flushInterval         = flag.Duration("flushInterval", 5*time.Second, "flush interval")
	flushCallbackInterval = flag.Duration("flushCallbackInterval", 10*time.Second, "flush callback interval")
	readOnly              = flag.Bool("readOnly", false, "mergeset table read-only")
	actionName            = flag.String("action", "", "one of [addItems1, addItems2, forceMerge1, forceMerge2]")
	start                 = flag.String("start", "", "action start time in RFC3339 format")
	end                   = flag.String("end", "", "action end time in RFC3339 format")
	itemSizeBytes         = flag.Int("itemSizeBytes", 1024, "item size in bytes")
	itemsPerDay           = flag.Int("itemsPerDay", 1_000_000, "unique items per day")
)

func main() {
	flag.Parse()
	logger.Init()

	var action func(tb *mergeset.Table, tr storage.TimeRange)
	switch *actionName {
	case "addItems1":
		action = addItems1
	case "addItems2":
		action = addItems2
	case "forceMerge1":
		action = forceMerge1
	case "forceMerge2":
		action = forceMerge2
	default:
		logger.Fatalf("unknown action %q", *actionName)
	}

	var startTime, endTime time.Time
	var err error
	if startTime, err = time.Parse(time.RFC3339, *start); err != nil {
		logger.Fatalf("could not parse start time %q: %s", *start, err)
	}
	if endTime, err = time.Parse(time.RFC3339, *end); err != nil {
		logger.Fatalf("could not parse end time %q: %s", *end, err)
	}
	if endTime.Before(startTime) {
		logger.Fatalf("end cannot be before start")
	}
	tr := storage.TimeRange{
		MinTimestamp: startTime.UnixMilli(),
		MaxTimestamp: endTime.UnixMilli(),
	}

	if *itemSizeBytes < 64 || 64*1024 < *itemSizeBytes {
		logger.Fatalf("unexpected itemSizeBytes: got %d, 64 <= want <= 65536", *itemSizeBytes)
	}

	if *itemsPerDay <= 0 {
		logger.Fatalf("unexpected itemsPerDay: got %d, want > 0", *itemsPerDay)
	}

	flush := func() {}
	prepareBlock := func(data []byte, items []mergeset.Item) ([]byte, []mergeset.Item) {
		return data, items
	}
	var isReadOnly atomic.Bool
	isReadOnly.Store(*readOnly)
	tb := mergeset.MustOpenTable(*path, *flushInterval, flush, *flushCallbackInterval, prepareBlock, &isReadOnly)
	defer tb.MustClose()

	action(tb, tr)
}

func addItems1(tb *mergeset.Table, tr storage.TimeRange) {
	addItems(tb, tr, GenerateItems1)
}

func addItems2(tb *mergeset.Table, tr storage.TimeRange) {
	addItems(tb, tr, GenerateItems2)
}

func addItems(tb *mergeset.Table, tr storage.TimeRange, genItems func(tr storage.TimeRange, itemsSizeBytes, itemsPerDay int) <-chan [][]byte) {
	for items := range genItems(tr, *itemSizeBytes, *itemsPerDay) {
		tb.AddItems(items)
	}
	logMetrics(tb)
}

func forceMerge1(tb *mergeset.Table, tr storage.TimeRange) {
	forceMerge(tb, tr, dropItem1)
}

func forceMerge2(tb *mergeset.Table, tr storage.TimeRange) {
	forceMerge(tb, tr, dropItem2)
}

func forceMerge(tb *mergeset.Table, tr storage.TimeRange, dropItem func(tr storage.TimeRange, item []byte) bool) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tt := time.NewTicker(1 * time.Second)
		defer tt.Stop()
		for {
			select {
			case <-done:
				return
			case <-tt.C:
				logMetrics(tb)
			}
		}
	})

	tb.ForceMerge(func(item []byte) bool {
		return dropItem(tr, item)
	})
	close(done)
	wg.Wait()
	logMetrics(tb)
}

func logMetrics(tb *mergeset.Table) {
	var m mergeset.TableMetrics
	tb.UpdateMetrics(&m)
	logger.Infof("activeInmemoryMerges: %d", m.ActiveInmemoryMerges)
	logger.Infof("activeFileMerges: %d", m.ActiveFileMerges)
	logger.Infof("inmemoryMergesCount: %d", m.InmemoryMergesCount)
	logger.Infof("fileMergesCount: %d", m.FileMergesCount)
	logger.Infof("inmemoryItemsMerged: %d", m.InmemoryItemsMerged)
	logger.Infof("fileItemsMerged: %d", m.FileItemsMerged)
	logger.Infof("itemsAdded: %d", m.ItemsAdded)
	logger.Infof("itemsAddedSizeBytes: %d", m.ItemsAddedSizeBytes)
	logger.Infof("itemsDropped: %d", m.ItemsDropped)
	logger.Infof("itemsDroppedSizeBytes: %d", m.ItemsDroppedSizeBytes)
	logger.Infof("inmemoryPartsLimitReachedCount: %d", m.InmemoryPartsLimitReachedCount)
}
