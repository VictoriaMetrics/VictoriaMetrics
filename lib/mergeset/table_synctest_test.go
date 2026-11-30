//go:build synctest

package mergeset

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs/fsutil"
)

// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/11989
func TestTableInmemoryMergeWithWaitingWriters(t *testing.T) {
	path := t.TempDir()
	// Initialize the process-wide filesystem channel outside the synctest bubble.
	_ = fsutil.GetConcurrencyCh()
	synctest.Test(t, func(t *testing.T) {
		// Channels must belong to the bubble for synctest.Wait to observe blocked sends.
		old := inmemoryPartsConcurrencyCh
		inmemoryPartsConcurrencyCh = make(chan struct{}, cap(old))
		defer func() { inmemoryPartsConcurrencyCh = old }()
		n := cap(inmemoryPartsConcurrencyCh)
		entered := make(chan struct{}, n)
		release := make(chan struct{})
		var tables []*Table
		newPart := func(tb *Table) *partWrapper {
			ib := &inmemoryBlock{}
			ib.Add([]byte("item"))
			return tb.createInmemoryPart([]*inmemoryBlock{ib})
		}
		// Gate one real merge per permit before letting writers queue on each full table.
		for i := 0; i < n; i++ {
			var ro atomic.Bool
			ro.Store(true)
			var once sync.Once
			prepare := func(data []byte, items []Item) ([]byte, []Item) {
				once.Do(func() { entered <- struct{}{}; <-release })
				return data, items
			}
			tb := MustOpenTable(filepath.Join(path, fmt.Sprint(i)), time.Hour, nil, 0, prepare, &ro)
			tables = append(tables, tb)
			for range maxInmemoryParts {
				tb.addToInmemoryParts(newPart(tb), false)
			}
		}
		synctest.Wait()
		for _, tb := range tables {
			tb.isReadOnly.Store(false)
			tb.partsLock.Lock()
			tb.startInmemoryPartsMergerLocked()
			tb.partsLock.Unlock()
		}
		for range n {
			<-entered
		}
		var writers atomic.Int64
		for _, tb := range tables {
			for range defaultPartsToMerge {
				pw := newPart(tb)
				go func() { tb.addToInmemoryParts(pw, false); writers.Add(1) }()
			}
		}
		synctest.Wait()
		for _, tb := range tables {
			if got := tb.inmemoryPartsLimitReachedCount.Load(); got != defaultPartsToMerge {
				t.Errorf("unexpected waiting writers; got %d; want %d", got, defaultPartsToMerge)
			}
		}
		close(release)
		synctest.Wait()
		if got := len(inmemoryPartsConcurrencyCh); got != 0 {
			t.Errorf("merge workers kept %d shared permits with waiting writers", got)
		}
		if got, want := writers.Load(), int64(n*defaultPartsToMerge); got != want {
			t.Errorf("unexpected completed writers; got %d; want %d", got, want)
		}
		for _, tb := range tables {
			var m TableMetrics
			tb.UpdateMetrics(&m)
			if got, want := uint64(len(tb.inmemoryPartsLimitCh)), m.InmemoryPartsCount; got != want {
				t.Errorf("unexpected part accounting; got %d tokens; want %d", got, want)
			}
			if got, want := m.TotalItemsCount(), uint64(maxInmemoryParts+defaultPartsToMerge); got != want {
				t.Errorf("unexpected items count; got %d; want %d", got, want)
			}
		}

		// A merge in one table must not prevent ingestion from being flushed in another.
		var isReadOnly atomic.Bool
		other := MustOpenTable(filepath.Join(path, "other"), time.Hour, nil, 0, nil, &isReadOnly)
		flushed := false
		go func() {
			other.AddItems([][]byte{[]byte("other")})
			other.DebugFlush()
			flushed = true
		}()
		synctest.Wait()
		if !flushed {
			t.Error("pending items in another table could not be flushed")
		}

		// Closing the source tables must also unblock mergers if a check above failed.
		for _, tb := range tables {
			tb.MustClose()
		}
		synctest.Wait()
		other.MustClose()
	})
}
