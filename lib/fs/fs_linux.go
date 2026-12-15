//go:build linux

package fs

import (
	"os"
	"strconv"
	"strings"

	"github.com/VictoriaMetrics/metrics"
	"golang.org/x/sys/unix"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

type statfs_t = unix.Statfs_t

func freeSpace(stat statfs_t) uint64 {
	return uint64(stat.Bavail) * uint64(stat.Bsize)
}

// totalSpace returns the total capacity of the filesystem described by stat in bytes.
func totalSpace(stat statfs_t) uint64 {
	return uint64(stat.Blocks) * uint64(stat.Bsize)
}

func statfs(path string, stat *statfs_t) (err error) {
	return unix.Statfs(path, stat)
}

// https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git/tree/include/uapi/linux/magic.h
var fsMagicNumberToName = map[int64]string{
	0xEF53:     "ext2/ext3/ext4",
	0xabba1974: "xenfs",
	0x9123683E: "btrfs",
	0x3434:     "nilfs",
	0xF2F52010: "f2fs",
	0xf995e849: "hpfs",
	0x9660:     "isofs",
	0x72b6:     "jffs2",
	0x58465342: "xfs",
	0x6165676C: "pstorefs",
	0xde5e81e4: "efivarfs",
	0x00c0ffee: "hostfs",
	0x794c7630: "overlayfs",
	0x65735546: "fuse",
	0xca451a4e: "bcachefs",
	0xadf5:     "adfs",
	0xadff:     "affs",
	0x5346414F: "afs",
	0x0187:     "autofs",
	0xf15f:     "ecryptfs",
	0x414A53:   "efs",
	0xE0F5E1E2: "erofs",
	0x6969:     "nfs",
	0xFF534D42: "cifs",
	0x6c6f6f70: "binderfs",
	0xBAD1DEA:  "futexfs",
}

func getFsType(path string) string {
	var stat statfs_t
	fsName := "unknown"
	err := statfs(path, &stat)
	if err != nil {
		return fsName
	}
	if fsn, ok := fsMagicNumberToName[int64(stat.Type)]; ok {
		fsName = fsn
	}
	return fsName
}

// vm_max_map_count is the per-process limit on memory-mapped areas. mmapFile fails when vm_mmapped_files gets close to it.
var _ = metrics.NewGauge("vm_max_map_count", func() float64 {
	n, err := getMaxMapCount()
	if err != nil {
		logger.Errorf("cannot read /proc/sys/vm/max_map_count: %s", err)
		return 0
	}
	return float64(n)
})

func getMaxMapCount() (uint64, error) {
	data, err := os.ReadFile("/proc/sys/vm/max_map_count")
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
}
