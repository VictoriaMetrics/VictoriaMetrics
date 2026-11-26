package objectstorage

import (
	"io"
	"os"
	"path"
	"path/filepath"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/filestream"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/fs"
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

func (lfs *localFS) WriteFile(path string, r io.Reader) error {
	filePath := lfs.getLocalPath(path)
	dirPath := filepath.Dir(filePath)
	fs.MustMkdirIfNotExist(dirPath)

	// Write to a temporary file at first, so the file at filePath is either complete or missing.
	tmpPath := filePath + ".tmp"
	w := filestream.MustCreate(tmpPath, false)
	if _, err := io.Copy(w, r); err != nil {
		logger.Panicf("FATAL: cannot write file %q: %s", tmpPath, err)
	}
	w.MustClose()
	if err := os.Rename(tmpPath, filePath); err != nil {
		logger.Panicf("FATAL: cannot rename file: %s", err)
	}
	fs.MustSyncPath(dirPath)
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
