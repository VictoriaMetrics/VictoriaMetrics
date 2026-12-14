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
	flushInterval         = flag.Duration("flushIntevel", 5*time.Second, "flush interval")
	flushCallbackInterval = flag.Duration("flushCallbackIntevel", 10*time.Second, "flush callback interval")
	readOnly              = flag.Bool("readOnly", false, "mergeset table read-only")
	actionName            = flag.String("action", "", "one of [StartStop, AddItems, ForceMerge]")
	start                 = flag.String("start", "", "action start time in RFC3339 format")
	end                   = flag.String("end", "", "action end time in RFC3339 format")
	itemSizeBytes         = flag.Int("itemSizeBytes", 1024, "item size in bytes")
	itemsPerDay           = flag.Int("itemsPerDay", 1_000_000, "unique items per day")
)

func main() {
	flag.Parse()

	var action func(tb *mergeset.Table, tr storage.TimeRange)
	switch *actionName {
	case "StartStop":
		action = StartStop
	case "AddItems1":
		action = AddItems1
	case "AddItems2":
		action = AddItems2
	case "ForceMerge1":
		action = ForceMerge1
	case "ForceMerge2":
		action = ForceMerge2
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
	tr := storage.TimeRange{
		MinTimestamp: startTime.UnixMilli(),
		MaxTimestamp: endTime.UnixMilli(),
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

func StartStop(tb *mergeset.Table, tr storage.TimeRange) {
	time.Sleep(5 * time.Second)
	logMetrics(tb)
}

func AddItems1(tb *mergeset.Table, tr storage.TimeRange) {
	addItems(tb, tr, GenerateItems1)
}

func AddItems2(tb *mergeset.Table, tr storage.TimeRange) {
	addItems(tb, tr, GenerateItems2)
}

func addItems(tb *mergeset.Table, tr storage.TimeRange, genItems func(tr storage.TimeRange, itemsSizeBytes, itemsPerDay int) <-chan [][]byte) {
	for items := range genItems(tr, *itemSizeBytes, *itemsPerDay) {
		tb.AddItems(items)
	}
	logMetrics(tb)
}

func ForceMerge1(tb *mergeset.Table, tr storage.TimeRange) {
	forceMerge(tb, tr, dropItem1)
}

func ForceMerge2(tb *mergeset.Table, tr storage.TimeRange) {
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
