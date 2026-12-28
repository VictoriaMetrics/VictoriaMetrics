package objectstorage

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs/fsutil"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

// localFS implements FS on top of a local directory.
type localFS struct {
	dir string
}

func newLocalFS(dir string) *localFS {
	dir = filepath.Clean(dir)
	return &localFS{
		dir: dir,
	}
}

func (lfs *localFS) WriteFile(path string, r io.ReadSeeker) error {
	filePath := lfs.getLocalPath(path)
	dirPath := filepath.Dir(filePath)
	mustMkdirSync(dirPath)

	// Write to a temporary file at first, so the file at filePath is either complete or missing.
	tmpPath := filePath + tmpFileSuffix
	if err := writeFileSync(tmpPath, r); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("cannot rename file: %w", err)
	}
	fs.MustSyncPath(dirPath)
	return nil
}

const tmpFileSuffix = ".tmp"

// mustMkdirSync creates dirPath with all the missing parent directories and makes them durable.
func mustMkdirSync(dirPath string) {
	var missingDirs []string
	var dPrev string
	for d := dirPath; !fs.IsPathExist(d); d = filepath.Dir(d) {
		if d == dPrev {
			logger.Panicf("FATAL: cannot find existing parent directory for %q", dirPath)
		}
		dPrev = d
		missingDirs = append(missingDirs, d)
	}
	for i := len(missingDirs) - 1; i >= 0; i-- {
		d := missingDirs[i]
		fs.MustMkdirIfNotExist(d)
		fs.MustSyncPathAndParentDir(d)
	}
}

func writeFileSync(path string, r io.Reader) error {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("cannot create file %q: %w", path, err)
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return fmt.Errorf("cannot write file %q: %w", path, err)
	}
	if !fsutil.IsFsyncDisabled() {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return fmt.Errorf("cannot sync file %q: %w", path, err)
		}
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("cannot close file %q: %w", path, err)
	}
	return nil
}

func (lfs *localFS) ReadFile(path string) ([]byte, error) {
	filePath := lfs.getLocalPath(path)
	data, err := os.ReadFile(filePath)
	if err != nil {
		logger.Panicf("FATAL: cannot read file: %s", err)
	}
	return data, nil
}

func (lfs *localFS) ReadRange(path string, buf []byte, offset int64) (int, error) {
	filePath := lfs.getLocalPath(path)
	f, err := os.Open(filePath)
	if err != nil {
		logger.Panicf("FATAL: cannot open file: %s", err)
	}
	n, err := f.ReadAt(buf, offset)
	if err != nil {
		logger.Panicf("FATAL: cannot read %d bytes at offset %d from %q: %s", len(buf), offset, filePath, err)
	}
	fs.MustClose(f)
	return n, nil
}

func (lfs *localFS) DeleteFiles(paths []string) error {
	for _, path := range paths {
		filePath := lfs.getLocalPath(path)
		if fs.IsPathExist(filePath) {
			fs.MustRemovePath(filePath)
		}
	}
	return nil
}

func (lfs *localFS) DeletePrefix(path string) error {
	dirPath := lfs.getLocalPath(path)
	if dirPath == lfs.dir {
		logger.Panicf("BUG: cannot delete the root dir %q", lfs.dir)
	}
	fs.MustRemoveDir(dirPath)
	return nil
}

func (lfs *localFS) IsFileExist(path string) (bool, error) {
	filePath := lfs.getLocalPath(path)
	return fs.IsPathExist(filePath), nil
}

func (lfs *localFS) ListFilesRecursive(path string) (map[string]uint64, error) {
	dirPath := lfs.getLocalPath(path)
	files := make(map[string]uint64)
	if fs.IsPathExist(dirPath) {
		mustListFilesRecursive(dirPath, "", files)
	}
	return files, nil
}

func mustListFilesRecursive(dirPath, prefix string, files map[string]uint64) {
	des := fs.MustReadDir(dirPath)
	for _, de := range des {
		name := path.Join(prefix, de.Name())
		entryPath := filepath.Join(dirPath, de.Name())
		if de.IsDir() {
			mustListFilesRecursive(entryPath, name, files)
			continue
		}
		if strings.HasSuffix(name, tmpFileSuffix) {
			continue
		}
		files[name] = fs.MustFileSize(entryPath)
	}
}

func (lfs *localFS) ListDirs(path string) ([]string, error) {
	dirPath := lfs.getLocalPath(path)
	if !fs.IsPathExist(dirPath) {
		return nil, nil
	}
	var dirs []string
	des := fs.MustReadDir(dirPath)
	for _, de := range des {
		if de.IsDir() {
			dirs = append(dirs, de.Name())
		}
	}
	return dirs, nil
}

func (lfs *localFS) GetPath(path string) string {
	return "fs://" + lfs.getLocalPath(path)
}

func (lfs *localFS) MustClose() {}

// getLocalPath returns the local path for path relative to the storage root.
func (lfs *localFS) getLocalPath(path string) string {
	return filepath.Join(lfs.dir, path)
}
