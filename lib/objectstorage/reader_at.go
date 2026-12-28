package objectstorage

import (
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

// ReaderAt implements fs.MustReadAtCloser for the file at path in fs.
type ReaderAt struct {
	fs   FS
	path string
}

// NewReaderAt returns ReaderAt for the file at path in fs.
func NewReaderAt(fs FS, path string) *ReaderAt {
	return &ReaderAt{
		fs:   fs,
		path: path,
	}
}

// Path implements fs.MustReadAtCloser interface.
func (r *ReaderAt) Path() string {
	return r.fs.GetPath(r.path)
}

// MustReadAt implements fs.MustReadAtCloser interface.
func (r *ReaderAt) MustReadAt(p []byte, off int64) {
	if _, err := r.fs.ReadRange(r.path, p, off); err != nil {
		logger.Panicf("FATAL: cannot read %d bytes at offset %d from %q: %s", len(p), off, r.Path(), err)
	}
}

// MustClose implements fs.MustReadAtCloser interface.
func (r *ReaderAt) MustClose() {}
