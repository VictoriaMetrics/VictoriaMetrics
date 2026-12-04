//go:build !windows

package fs

import "os"

func renameFile(src, dst string, _ bool) error {
	return os.Rename(src, dst)
}
