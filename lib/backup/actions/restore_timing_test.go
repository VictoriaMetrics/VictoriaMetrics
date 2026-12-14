package actions

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/backup/common"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/backup/fslocal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

func BenchmarkRestore(b *testing.B) {
	// A 4.5GiB snapshot with two big multi-part files, as left after a big merge, plus many single-part files.
	// It must exceed the dirty page limits, so writes on a slow disk stall in balance_dirty_pages.
	const partSize = 64 << 20
	var parts []common.Part
	addFile := func(path string, partsCount int) {
		fileSize := uint64(partsCount * partSize)
		for i := range partsCount {
			parts = append(parts, common.Part{
				Path:       path,
				FileSize:   fileSize,
				Offset:     uint64(i * partSize),
				Size:       partSize,
				ActualSize: partSize,
			})
		}
	}
	addFile("data/big/2026_11/18A1B2C3D4E5F601/values.bin", 32)
	addFile("data/big/2026_11/18A1B2C3D4E5F601/timestamps.bin", 16)
	for i := range 24 {
		addFile(fmt.Sprintf("data/small/2026_11/18A1B2C3D4E5F6%02X/values.bin", i), 1)
	}

	f := func(b *testing.B, skipPreallocation bool) {
		b.Helper()

		// Every download is limited to 128MiB/s, like a single connection to object storage.
		src := &throttledRemoteFS{
			parts:          parts,
			bytesPerSecond: 128 << 20,
		}
		b.SetBytes(int64(getPartsSize(parts)))
		for b.Loop() {
			dst := &fslocal.FS{Dir: b.TempDir()}
			if err := dst.Init(); err != nil {
				b.Fatalf("cannot init dst: %s", err)
			}
			r := &Restore{
				Concurrency:             8,
				Src:                     src,
				Dst:                     dst,
				SkipBackupCompleteCheck: true,
				SkipPreallocation:       skipPreallocation,
			}
			if err := r.Run(context.Background()); err != nil {
				b.Fatalf("cannot restore: %s", err)
			}
			dst.MustStop()
			// Free the space for the next iteration; b.TempDir is removed only at the end.
			if err := os.RemoveAll(dst.Dir); err != nil {
				b.Fatalf("cannot remove dst: %s", err)
			}
		}
	}

	logger.SetOutputForTests(io.Discard)
	defer logger.ResetOutputForTest()

	b.Run("preallocation", func(b *testing.B) {
		f(b, false)
	})
	b.Run("skipPreallocation", func(b *testing.B) {
		f(b, true)
	})
}

type throttledRemoteFS struct {
	parts          []common.Part
	bytesPerSecond int
}

func (fs *throttledRemoteFS) DownloadPart(p common.Part, w io.Writer) error {
	buf := make([]byte, 1<<20)
	chunkDuration := time.Duration(len(buf)) * time.Second / time.Duration(fs.bytesPerSecond)
	for n := p.Size; n > 0; {
		chunk := buf[:min(n, uint64(len(buf)))]
		time.Sleep(chunkDuration)
		if _, err := w.Write(chunk); err != nil {
			return err
		}
		n -= uint64(len(chunk))
	}
	return nil
}

func (fs *throttledRemoteFS) ListParts() ([]common.Part, error) {
	return fs.parts, nil
}

func (fs *throttledRemoteFS) MustStop()                                       {}
func (fs *throttledRemoteFS) String() string                                  { return "throttledRemoteFS" }
func (fs *throttledRemoteFS) DeletePart(_ common.Part) error                  { return nil }
func (fs *throttledRemoteFS) RemoveEmptyDirs() error                          { return nil }
func (fs *throttledRemoteFS) CopyPart(_ common.OriginFS, _ common.Part) error { return nil }
func (fs *throttledRemoteFS) UploadPart(_ common.Part, _ io.Reader) error     { return nil }
func (fs *throttledRemoteFS) DeleteFile(_ string) error                       { return nil }
func (fs *throttledRemoteFS) CreateFile(_ string, _ []byte) error             { return nil }
func (fs *throttledRemoteFS) HasFile(_ string) (bool, error)                  { return false, nil }
func (fs *throttledRemoteFS) ReadFile(_ string) ([]byte, error)               { return nil, nil }
