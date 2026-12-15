//go:build cgo && linux

package zstd

/*
#include <malloc.h>

static void setMmapThreshold(int threshold) {
#ifdef __GLIBC__
	mallopt(M_MMAP_THRESHOLD, threshold);
#endif
}
*/
import "C"

import (
	"os"
	"strings"
)

func init() {
	if os.Getenv("MALLOC_MMAP_THRESHOLD_") != "" || strings.Contains(os.Getenv("GLIBC_TUNABLES"), "glibc.malloc.mmap_threshold=") {
		return
	}
	// glibc keeps freed zstd buffers in its heaps instead of returning them to the OS, so RSS grows with every new connection.
	// 64 KiB makes glibc mmap every zstd buffer, including the 96 KiB decoder context, and munmap it on free.
	// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/12167
	C.setMmapThreshold(64 * 1024)
}
