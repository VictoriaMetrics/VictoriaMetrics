package persistentqueue

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/encoding"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fasttime"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
)

func TestQueueOpenClose(t *testing.T) {
	path := "queue-open-close"
	fs.MustRemoveDir(path)
	for range 3 {
		q := mustOpen(path, "foobar", 0)
		if n := q.GetPendingBytes(); n > 0 {
			t.Fatalf("pending bytes must be 0; got %d", n)
		}
		q.MustClose()
	}
	fs.MustRemoveDir(path)
}

func TestQueueOpen(t *testing.T) {
	t.Run("invalid-metainfo", func(_ *testing.T) {
		path := "queue-open-invalid-metainfo"
		mustCreateDir(path)
		mustCreateFile(filepath.Join(path, metainfoFilename), "foobarbaz")
		q := mustOpen(path, "foobar", 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("junk-files-and-dirs", func(_ *testing.T) {
		path := "queue-open-junk-files-and-dir"
		mustCreateDir(path)
		mustCreateEmptyMetainfo(path, "foobar")
		mustCreateFile(filepath.Join(path, "junk-file"), "foobar")
		mustCreateDir(filepath.Join(path, "junk-dir"))
		q := mustOpen(path, "foobar", 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("invalid-chunk-offset", func(_ *testing.T) {
		path := "queue-open-invalid-chunk-offset"
		mustCreateDir(path)
		mustCreateEmptyMetainfo(path, "foobar")
		mustCreateFile(filepath.Join(path, fmt.Sprintf("%016X", 1234)), "qwere")
		q := mustOpen(path, "foobar", 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("too-new-chunk", func(_ *testing.T) {
		path := "queue-open-too-new-chunk"
		mustCreateDir(path)
		mustCreateEmptyMetainfo(path, "foobar")
		mustCreateFile(filepath.Join(path, fmt.Sprintf("%016X", 100*uint64(DefaultChunkFileSize))), "asdf")
		q := mustOpen(path, "foobar", 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("too-old-chunk", func(t *testing.T) {
		path := "queue-open-too-old-chunk"
		mustCreateDir(path)
		mi := &metainfo{
			Name:         "foobar",
			ReaderOffset: DefaultChunkFileSize,
			WriterOffset: DefaultChunkFileSize,
		}
		if err := mi.WriteToFile(filepath.Join(path, metainfoFilename)); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		mustCreateFile(filepath.Join(path, fmt.Sprintf("%016X", 0)), "adfsfd")
		q := mustOpen(path, mi.Name, 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("too-big-reader-offset", func(t *testing.T) {
		path := "queue-open-too-big-reader-offset"
		mustCreateDir(path)
		mi := &metainfo{
			Name:         "foobar",
			ReaderOffset: DefaultChunkFileSize + 123,
		}
		if err := mi.WriteToFile(filepath.Join(path, metainfoFilename)); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		q := mustOpen(path, mi.Name, 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("metainfo-dir", func(_ *testing.T) {
		path := "queue-open-metainfo-dir"
		mustCreateDir(path)
		mustCreateDir(filepath.Join(path, metainfoFilename))
		q := mustOpen(path, "foobar", 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("too-small-reader-file", func(t *testing.T) {
		path := "too-small-reader-file"
		mustCreateDir(path)
		mi := &metainfo{
			Name:         "foobar",
			ReaderOffset: 123,
			WriterOffset: 123,
		}
		if err := mi.WriteToFile(filepath.Join(path, metainfoFilename)); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		mustCreateFile(filepath.Join(path, fmt.Sprintf("%016X", 0)), "sdf")
		q := mustOpen(path, mi.Name, 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("invalid-writer-file-size", func(_ *testing.T) {
		path := "too-small-reader-file"
		mustCreateDir(path)
		mustCreateEmptyMetainfo(path, "foobar")
		mustCreateFile(filepath.Join(path, fmt.Sprintf("%016X", 0)), "sdfdsf")
		q := mustOpen(path, "foobar", 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
	t.Run("invalid-queue-name", func(t *testing.T) {
		path := "invalid-queue-name"
		mustCreateDir(path)
		mi := &metainfo{
			Name: "foobar",
		}
		if err := mi.WriteToFile(filepath.Join(path, metainfoFilename)); err != nil {
			t.Fatalf("unexpected error: %s", err)
		}
		mustCreateFile(filepath.Join(path, fmt.Sprintf("%016X", 0)), "sdf")
		q := mustOpen(path, "baz", 0)
		q.MustClose()
		fs.MustRemoveDir(path)
	})
}

func TestQueueResetIfEmpty(t *testing.T) {
	path := "queue-reset-if-empty"
	fs.MustRemoveDir(path)
	q := mustOpen(path, "foobar", 0)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(path)
	}()

	block := make([]byte, 1024*1024)
	var buf []byte
	for range 10 {
		for range 10 {
			q.MustWriteBlock(block)
			var ok bool
			buf, ok = q.MustReadBlockNonblocking(buf[:0])
			if !ok {
				t.Fatalf("unexpected ok=false returned from MustReadBlockNonblocking")
			}
		}
		q.ResetIfEmpty()
		if n := q.GetPendingBytes(); n > 0 {
			t.Fatalf("unexpected non-zero pending bytes after queue reset: %d", n)
		}
		q.ResetIfEmpty()
		if n := q.GetPendingBytes(); n > 0 {
			t.Fatalf("unexpected non-zero pending bytes after queue reset: %d", n)
		}
	}
}

func TestQueueWriteRead(t *testing.T) {
	path := "queue-write-read"
	fs.MustRemoveDir(path)
	q := mustOpen(path, "foobar", 0)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(path)
	}()

	for j := range 5 {
		var blocks [][]byte
		for i := range 10 {
			block := fmt.Appendf(nil, "block %d+%d", j, i)
			q.MustWriteBlock(block)
			blocks = append(blocks, block)
		}
		if n := q.GetPendingBytes(); n <= 0 {
			t.Fatalf("pending bytes must be greater than 0; got %d", n)
		}
		var buf []byte
		var ok bool
		for _, block := range blocks {
			buf, ok = q.MustReadBlockNonblocking(buf[:0])
			if !ok {
				t.Fatalf("unexpected ok=%v returned from MustReadBlockNonblocking; want true", ok)
			}
			if string(buf) != string(block) {
				t.Fatalf("unexpected block read; got %q; want %q", buf, block)
			}
		}
		if n := q.GetPendingBytes(); n > 0 {
			t.Fatalf("pending bytes must be 0; got %d", n)
		}
	}
}

func TestQueueWriteCloseRead(t *testing.T) {
	path := "queue-write-close-read"
	fs.MustRemoveDir(path)
	q := mustOpen(path, "foobar", 0)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(path)
	}()

	for j := range 5 {
		var blocks [][]byte
		for i := range 10 {
			block := fmt.Appendf(nil, "block %d+%d", j, i)
			q.MustWriteBlock(block)
			blocks = append(blocks, block)
		}
		if n := q.GetPendingBytes(); n <= 0 {
			t.Fatalf("pending bytes must be greater than 0; got %d", n)
		}
		q.MustClose()
		q = mustOpen(path, "foobar", 0)
		if n := q.GetPendingBytes(); n <= 0 {
			t.Fatalf("pending bytes must be greater than 0; got %d", n)
		}
		var buf []byte
		var ok bool
		for _, block := range blocks {
			buf, ok = q.MustReadBlockNonblocking(buf[:0])
			if !ok {
				t.Fatalf("unexpected ok=%v returned from MustReadBlockNonblocking; want true", ok)
			}
			if string(buf) != string(block) {
				t.Fatalf("unexpected block read; got %q; want %q", buf, block)
			}
		}
		if n := q.GetPendingBytes(); n > 0 {
			t.Fatalf("pending bytes must be 0; got %d", n)
		}
	}
}

func TestQueueChunkManagementSimple(t *testing.T) {
	path := "queue-chunk-management-simple"
	fs.MustRemoveDir(path)
	const chunkFileSize = 100
	const maxBlockSize = 20
	q := mustOpenInternal(path, "foobar", chunkFileSize, maxBlockSize, 0)
	defer fs.MustRemoveDir(path)
	defer q.MustClose()
	var blocks []string
	for i := range 100 {
		block := fmt.Sprintf("block %d", i)
		q.MustWriteBlock([]byte(block))
		blocks = append(blocks, block)
	}
	if n := q.GetPendingBytes(); n == 0 {
		t.Fatalf("unexpected zero number of bytes pending")
	}
	for _, block := range blocks {
		data, ok := q.MustReadBlockNonblocking(nil)
		if !ok {
			t.Fatalf("unexpected ok=false")
		}
		if block != string(data) {
			t.Fatalf("unexpected block read; got %q; want %q", data, block)
		}
	}
	if n := q.GetPendingBytes(); n != 0 {
		t.Fatalf("unexpected non-zero number of pending bytes: %d", n)
	}
}

func TestQueueChunkManagementPeriodicClose(t *testing.T) {
	path := "queue-chunk-management-periodic-close"
	fs.MustRemoveDir(path)
	const chunkFileSize = 100
	const maxBlockSize = 20
	q := mustOpenInternal(path, "foobar", chunkFileSize, maxBlockSize, 0)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(path)
	}()
	var blocks []string
	for i := range 100 {
		block := fmt.Sprintf("block %d", i)
		q.MustWriteBlock([]byte(block))
		blocks = append(blocks, block)
		q.MustClose()
		q = mustOpenInternal(path, "foobar", chunkFileSize, maxBlockSize, 0)
	}
	if n := q.GetPendingBytes(); n == 0 {
		t.Fatalf("unexpected zero number of bytes pending")
	}
	for _, block := range blocks {
		data, ok := q.MustReadBlockNonblocking(nil)
		if !ok {
			t.Fatalf("unexpected ok=false")
		}
		if block != string(data) {
			t.Fatalf("unexpected block read; got %q; want %q", data, block)
		}
		q.MustClose()
		q = mustOpenInternal(path, "foobar", chunkFileSize, maxBlockSize, 0)
	}
	if n := q.GetPendingBytes(); n != 0 {
		t.Fatalf("unexpected non-zero number of pending bytes: %d", n)
	}
}

func TestQueueLimitedSize(t *testing.T) {
	const maxPendingBytes = 1000
	path := "queue-limited-size"
	fs.MustRemoveDir(path)
	q := mustOpen(path, "foobar", maxPendingBytes)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(path)
	}()

	// Check that small blocks are successfully buffered and read
	var blocks []string
	for i := range 10 {
		block := fmt.Sprintf("block_%d", i)
		q.MustWriteBlock([]byte(block))
		blocks = append(blocks, block)
	}
	var buf []byte
	var ok bool
	for _, block := range blocks {
		buf, ok = q.MustReadBlockNonblocking(buf[:0])
		if !ok {
			t.Fatalf("unexpected ok=false")
		}
		if string(buf) != block {
			t.Fatalf("unexpected block read; got %q; want %q", buf, block)
		}
	}

	// Make sure that old blocks are dropped on queue size overflow
	for i := range maxPendingBytes {
		block := fmt.Sprintf("%d", i)
		q.MustWriteBlock([]byte(block))
	}
	if n := q.GetPendingBytes(); n > maxPendingBytes {
		t.Fatalf("too many pending bytes; got %d; mustn't exceed %d", n, maxPendingBytes)
	}
	buf, ok = q.MustReadBlockNonblocking(buf[:0])
	if !ok {
		t.Fatalf("unexpected ok=false")
	}
	blockNum, err := strconv.Atoi(string(buf))
	if err != nil {
		t.Fatalf("cannot parse block contents: %s", err)
	}
	if blockNum < 20 {
		t.Fatalf("too small block number: %d; it looks like it wasn't dropped", blockNum)
	}

	// Try writing a block with too big size
	block := make([]byte, maxPendingBytes+1)
	q.MustWriteBlock(block)
	if n := q.GetPendingBytes(); n != 0 {
		t.Fatalf("unexpected non-empty queue after writing a block with too big size; queue size: %d bytes", n)
	}
}

func TestQueueReaderRolloverSurvivesCrash(t *testing.T) {
	const queueDir = "queue-reader-rollover-crash"
	const chunkFileSize = 64
	const maxBlockSize = 8

	if os.Getenv("VM_PQ_TEST_CHILD") == "1" {
		// Simulate a process killed while the reader switches to the next
		// chunk file and the writer still has buffered data to flush.
		fs.MustRemoveDir(queueDir)
		q := mustOpenInternal(queueDir, "foobar", chunkFileSize, maxBlockSize, 0)
		// Prevent the time-based flush from masking the crash state.
		q.lastMetainfoFlushTime = fasttime.UnixTimestamp()
		for _, block := range []string{"aaaa", "bbbb", "cccc", "dddd", "eeee", "ffff", "gggg"} {
			q.MustWriteBlock([]byte(block))
		}
		for i := 0; i < 5; i++ {
			if _, ok := q.MustReadBlockNonblocking(nil); !ok {
				fmt.Printf("unexpected empty queue at block %d\n", i)
				os.Exit(2)
			}
		}
		if err := q.nextChunkFileForRead(); err != nil {
			fmt.Printf("unexpected error: %s\n", err)
			os.Exit(2)
		}
		// Exit without closing the queue: buffered writer data and the open
		// files die with the process, like on an OOM kill.
		os.Exit(0)
	}

	fs.MustRemoveDir(queueDir)
	cmd := exec.Command(os.Args[0], "-test.run", "^TestQueueReaderRolloverSurvivesCrash$")
	cmd.Env = append(os.Environ(), "VM_PQ_TEST_CHILD=1")
	if err := cmd.Run(); err != nil {
		t.Fatalf("unexpected error when running the child process: %s", err)
	}
	q := mustOpenInternal(queueDir, "foobar", chunkFileSize, maxBlockSize, 0)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(queueDir)
	}()
	var blocks []string
	for {
		buf, ok := q.MustReadBlockNonblocking(nil)
		if !ok {
			break
		}
		blocks = append(blocks, string(buf))
	}
	expectedBlocks := "ffff,gggg"
	gotBlocks := strings.Join(blocks, ",")
	if gotBlocks != expectedBlocks {
		t.Fatalf("unexpected blocks after restart; got %q; want %q", gotBlocks, expectedBlocks)
	}
}

func TestQueueChunkRemovedAfterMetainfoPublish(t *testing.T) {
	const queueDir = "queue-chunk-removal-crash"
	const chunkFileSize = 64
	const maxBlockSize = 8

	if os.Getenv("VM_PQ_TEST_CHILD") == "1" {
		fs.MustRemoveDir(queueDir)
		q := mustOpenInternal(queueDir, "foobar", chunkFileSize, maxBlockSize, 0)
		q.lastMetainfoFlushTime = fasttime.UnixTimestamp()
		for _, block := range []string{"aaaa", "bbbb", "cccc", "dddd", "eeee", "ffff", "gggg"} {
			q.MustWriteBlock([]byte(block))
		}
		for i := 0; i < 5; i++ {
			if _, ok := q.MustReadBlockNonblocking(nil); !ok {
				fmt.Printf("unexpected empty queue at block %d\n", i)
				os.Exit(2)
			}
		}
		// Make the metainfo publication fail, so the reader chunk switch
		// crashes in the middle of it, like a process kill would.
		metainfoPath := filepath.Join(queueDir, metainfoFilename)
		fs.MustRemovePath(metainfoPath)
		fs.MustMkdirFailIfExist(metainfoPath)
		_, _ = q.readBlock(nil)
		// The process must die at the metainfo write; reaching this line
		// means the queue survived the crash simulation unexpectedly.
		os.Exit(2)
	}

	fs.MustRemoveDir(queueDir)
	cmd := exec.Command(os.Args[0], "-test.run", "^TestQueueChunkRemovedAfterMetainfoPublish$")
	cmd.Env = append(os.Environ(), "VM_PQ_TEST_CHILD=1")
	if err := cmd.Run(); err == nil {
		t.Fatalf("unexpected: the child process survived the simulated crash")
	}
	// Restore a valid metainfo file with the offsets the queue had before
	// the crash and reopen it.
	if err := os.RemoveAll(filepath.Join(queueDir, metainfoFilename)); err != nil {
		t.Fatalf("cannot remove the fake metainfo dir: %s", err)
	}
	mi := &metainfo{
		Name:         "foobar",
		ReaderOffset: 0,
		WriterOffset: chunkFileSize,
	}
	if err := mi.WriteToFile(filepath.Join(queueDir, metainfoFilename)); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	q := mustOpenInternal(queueDir, "foobar", chunkFileSize, maxBlockSize, 0)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(queueDir)
	}()
	var blocks []string
	for {
		buf, ok := q.MustReadBlockNonblocking(nil)
		if !ok {
			break
		}
		blocks = append(blocks, string(buf))
	}
	expectedBlocks := "aaaa,bbbb,cccc,dddd,eeee"
	gotBlocks := strings.Join(blocks, ",")
	if gotBlocks != expectedBlocks {
		t.Fatalf("unexpected blocks after restart; got %q; want %q", gotBlocks, expectedBlocks)
	}
}

func TestQueueReopenTruncatesWriterTail(t *testing.T) {
	const chunkFileSize = 64
	const maxBlockSize = 8
	path := "queue-reopen-truncates-writer-tail"
	fs.MustRemoveDir(path)
	q := mustOpenInternal(path, "foobar", chunkFileSize, maxBlockSize, 0)
	q.MustWriteBlock([]byte("one!"))
	q.MustClose()

	// Simulate an unclean shutdown: the chunk file contains a block which
	// wasn't acknowledged in metainfo.json.
	var tail []byte
	tail = encoding.MarshalUint64(tail, 6)
	tail = append(tail, "stale!"...)
	f, err := os.OpenFile(q.chunkFilePath(0), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("cannot open the chunk file: %s", err)
	}
	if _, err := f.Write(tail); err != nil {
		t.Fatalf("cannot write the stale tail: %s", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("cannot close the chunk file: %s", err)
	}

	q = mustOpenInternal(path, "foobar", chunkFileSize, maxBlockSize, 0)
	defer func() {
		q.MustClose()
		fs.MustRemoveDir(path)
	}()
	// The unacknowledged tail must be truncated away on open.
	if fi, err := os.Stat(q.writerPath); err != nil {
		t.Fatalf("unexpected error: %s", err)
	} else if n := fi.Size(); n != 12 {
		t.Fatalf("unexpected writer chunk size after open; got %d; want 12", n)
	}
	if buf, ok := q.MustReadBlockNonblocking(nil); !ok || string(buf) != "one!" {
		t.Fatalf("unexpected block; got %q; ok=%v; want %q", buf, ok, "one!")
	}
	q.MustWriteBlock([]byte("two!"))
	if buf, ok := q.MustReadBlockNonblocking(nil); !ok || string(buf) != "two!" {
		t.Fatalf("unexpected block after reuse of the writer tail; got %q; ok=%v; want %q", buf, ok, "two!")
	}
}

func mustCreateFile(path, contents string) {
	fs.MustWriteSync(path, []byte(contents))
}

func mustCreateDir(path string) {
	fs.MustRemoveDir(path)
	if err := os.MkdirAll(path, 0700); err != nil {
		panic(fmt.Errorf("cannot create dir %q: %w", path, err))
	}
}

func mustCreateEmptyMetainfo(path, name string) {
	var mi metainfo
	mi.Name = name
	if err := mi.WriteToFile(filepath.Join(path, metainfoFilename)); err != nil {
		panic(fmt.Errorf("cannot create metainfo: %w", err))
	}
}
