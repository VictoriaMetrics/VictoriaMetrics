package objectstorage

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

// FS provides a file system-like API on top of an object storage.
//
// Paths are relative to the storage root and use "/" as a separator.
type FS interface {
	// WriteFile creates or overwrites the file at path with data read from r.
	// Any missing parent directories are created automatically.
	WriteFile(path string, r io.ReadSeeker) error

	// ReadFile reads and returns the entire contents of the file at path.
	// It is intended for small files. To read large files in chunks, use ReadRange.
	ReadFile(path string) ([]byte, error)

	// ReadRange reads len(buf) bytes of the file at path starting at offset.
	//
	// The caller must read only the existing range of the file.
	ReadRange(path string, buf []byte, offset int64) (int, error)

	// DeleteFiles deletes files at the given paths. Missing files are ignored.
	DeleteFiles(paths []string) error

	// DeletePrefix deletes all the files under the directory at path recursively.
	DeletePrefix(path string) error

	// IsFileExist returns true if the file at path exists.
	IsFileExist(path string) (bool, error)

	// ListFilesRecursive returns sizes of all the files in the directory at path and its subdirectories.
	//
	// The returned map contains paths relative to the path argument.
	ListFilesRecursive(path string) (map[string]uint64, error)

	// ListDirs returns names of the directories located at path.
	//
	// The returned slice contains paths relative to the path argument.
	ListDirs(path string) ([]string, error)

	// GetPath returns human-readable representation of the path, e.g. s3://bucket/prefix/path.
	GetPath(path string) string

	// MustClose releases resources occupied by FS.
	MustClose()
}

type Options struct {
	// Destination is location to which data is offloaded after offload period.
	// Example: s3://bucket-name/path/to/dir
	Destination string
	Cache       CacheOptions
	S3          S3Options
}

// New returns FS for cfg.Destination.
func New(storageDataPath string, opts Options) FS {
	if opts.Cache.Path == "" {
		opts.Cache.Path = filepath.Join(storageDataPath, "cache/objectstorage")
	}
	scheme, dir, ok := strings.Cut(opts.Destination, "://")
	if !ok {
		logger.Fatalf("storage path %q should be prefixed with <proto>://", opts.Destination)
	}

	switch scheme {
	case "s3":
		bucket, prefix, _ := strings.Cut(dir, "/")
		if bucket == "" {
			logger.Fatalf("bucket name is missing in storage path %q", opts.Destination)
		}
		cache := openCache(opts.Cache)
		return newS3FS(bucket, prefix, opts.S3, cache)
	case "fs":
		// Relative paths are rejected in the same way as in vmbackup.
		if !filepath.IsAbs(dir) {
			logger.Fatalf("storage path %q must contain an absolute path, e.g. fs:///path/to/dir/", opts.Destination)
		}
		return newLocalFS(dir)
	}
	logger.Fatalf("unsupported scheme %q in %q; supported schemes: s3://, fs://", scheme, opts.Destination)
	return nil
}
