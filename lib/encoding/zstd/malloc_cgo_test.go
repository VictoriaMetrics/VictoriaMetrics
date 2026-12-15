//go:build cgo && linux

package zstd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestReaderReleaseReturnsMemoryToOS(t *testing.T) {
	var raw bytes.Buffer
	for i := 0; raw.Len() < 1<<20; i++ {
		fmt.Fprintf(&raw, "metric_%d{instance=\"host-%d\",job=\"job-%d\"} %d\n", i%1000, i%97, i%13, i)
	}
	stream := CompressLevel(nil, raw.Bytes(), 1)

	debug.FreeOSMemory()
	rssBefore := readRSSAnon(t)

	// Readers are opened on one set of OS threads and released on another,
	// like vmselect connections, so glibc spreads them over many arenas.
	const workers = 32
	const readersPerWorker = 64
	const liveReadersPerWorker = 8
	toRelease := make(chan *Reader, workers)
	var releaseWG sync.WaitGroup
	for range workers {
		releaseWG.Go(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			for zr := range toRelease {
				zr.Release()
			}
		})
	}
	var openWG sync.WaitGroup
	for range workers {
		openWG.Go(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			var live []*Reader
			for range readersPerWorker {
				zr := NewReader(bytes.NewReader(stream))
				if _, err := io.Copy(io.Discard, zr); err != nil {
					t.Errorf("cannot read zstd stream: %s", err)
				}
				live = append(live, zr)
				if len(live) > liveReadersPerWorker {
					toRelease <- live[0]
					live = live[1:]
				}
			}
			for _, zr := range live {
				toRelease <- zr
			}
		})
	}
	openWG.Wait()
	close(toRelease)
	releaseWG.Wait()

	debug.FreeOSMemory()
	rssAfter := readRSSAnon(t)
	const maxKeptBytes = 10 << 20
	if kept := rssAfter - rssBefore; kept > maxKeptBytes {
		t.Fatalf("RssAnon grew by %d MiB after all zstd readers were released; want at most %d MiB", kept>>20, maxKeptBytes>>20)
	}
}

func readRSSAnon(t *testing.T) int64 {
	t.Helper()
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatalf("cannot read /proc/self/status: %s", err)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		value, ok := strings.CutPrefix(line, "RssAnon:")
		if !ok {
			continue
		}
		kb, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), " kB"), 10, 64)
		if err != nil {
			t.Fatalf("cannot parse RssAnon from %q: %s", line, err)
		}
		return kb << 10
	}
	t.Fatalf("cannot find RssAnon in /proc/self/status")
	return 0
}
