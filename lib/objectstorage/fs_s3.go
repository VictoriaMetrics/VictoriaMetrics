package objectstorage

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sync/singleflight"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/logger"
)

type S3Options struct {
	Endpoint       string
	ForcePathStyle bool

	AccessKeyFile         string
	SecretKeyFile         string
	TLSCAFile             string
	TLSInsecureSkipVerify bool
}

// s3FS implements FS on top of an S3 bucket.
type s3FS struct {
	bucket string
	prefix string

	s3 *s3Client

	cache *cache
	// chunkDownloads deduplicates concurrent downloads of the same chunk on cache misses.
	chunkDownloads singleflight.Group

	ctx    context.Context
	cancel func()
}

func newS3FS(bucket, prefix string, opts S3Options, cache *cache) *s3FS {
	ctx, cancel := context.WithCancel(context.Background())

	client, err := newS3Client(ctx, bucket, opts)
	if err != nil {
		cancel()
		logger.Fatalf("cannot initialize connection to S3: %s", err)
	}

	return &s3FS{
		bucket: bucket,
		prefix: strings.Trim(prefix, "/"),

		s3: client,

		cache: cache,

		ctx:    ctx,
		cancel: cancel,
	}
}

func (fs *s3FS) WriteFile(path string, r io.ReadSeeker) error {
	key := fs.getS3Path(path)
	if err := fs.s3.uploadObject(fs.ctx, key, r); err != nil {
		return fmt.Errorf("failed to upload to %s: %w", fs.GetPath(path), err)
	}
	// Drop the cached content, since the file could be overwritten.
	fs.cache.removePrefix(path)
	return nil
}

func (fs *s3FS) ReadFile(path string) ([]byte, error) {
	data, ok := fs.cache.get(path)
	if ok {
		// Fast path: file is in the cache.
		return data, nil
	}

	// Slow path: fetch whole file from S3 and cache it.
	data, err := fs.s3.getObject(fs.ctx, fs.getS3Path(path))
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", fs.GetPath(path), err)
	}
	fs.cache.put(path, data)
	return data, nil
}

const chunkSize = 4 * 1024 * 1024

func (fs *s3FS) ReadRange(path string, buf []byte, offset int64) (int, error) {
	n := 0
	for n < len(buf) {
		pos := offset + int64(n)
		chunkIdx := int(pos / chunkSize)
		chunkOffset := int(pos % chunkSize)

		chunk := buf[n:]
		nn, err := fs.readChunk(path, chunk, chunkIdx, chunkOffset)
		if err != nil {
			return n, err
		}
		if nn == 0 {
			logger.Panicf("BUG: cannot read %d bytes at offset %d from %q: unexpected end of file", len(buf), offset, fs.GetPath(path))
		}
		n += nn
	}
	return n, nil
}

// readChunk reads chunk by given chunkIdx and offset within the chunk readOffset and returns number of bytes read.
func (fs *s3FS) readChunk(path string, buf []byte, chunkIdx, readOffset int) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	cacheKey := path + "." + strconv.Itoa(chunkIdx)
	n, ok := fs.cache.getRange(cacheKey, buf, int64(readOffset))
	if ok {
		// Fast path: chunk is in the cache.
		return n, nil
	}

	// Slow path: download the chunk from S3 and cache it.
	v, err, _ := fs.chunkDownloads.Do(cacheKey, func() (any, error) {
		chunk, err := fs.downloadChunk(path, chunkIdx)
		if err != nil {
			return nil, err
		}
		fs.cache.put(cacheKey, chunk)
		return chunk, nil
	})
	if err != nil {
		return 0, err
	}
	chunk := v.([]byte)

	if len(chunk) <= readOffset {
		logger.Panicf("BUG: read offset %d exceeds file %q size %d", readOffset, fs.GetPath(path), len(chunk))
	}
	nn := copy(buf, chunk[readOffset:])
	return nn, nil
}

func (fs *s3FS) downloadChunk(path string, chunkIdx int) ([]byte, error) {
	key := fs.getS3Path(path)
	chunk := make([]byte, chunkSize)
	chunkOffset := chunkIdx * chunkSize
	n, err := fs.s3.getObjectRange(fs.ctx, key, chunk, int64(chunkOffset))
	if err != nil {
		return nil, err
	}
	chunk = chunk[:n]
	return chunk, nil
}

func (fs *s3FS) DeleteFiles(paths []string) error {
	keys := make([]string, 0, len(paths))
	for _, path := range paths {
		keys = append(keys, fs.getS3Path(path))
	}
	defer func() {
		for _, path := range paths {
			fs.cache.removePrefix(path)
		}
	}()
	return fs.deleteKeys(keys)
}

func (fs *s3FS) DeletePrefix(path string) error {
	defer fs.cache.removePrefix(path)

	prefix := fs.getS3Prefix(path)
	if prefix == "" || prefix == "/" {
		logger.Panicf("BUG: attempt to remove all objects in the bucket")
	}

	// List keys directly instead of ListFiles, so directory markers are deleted too.
	objects, err := fs.s3.listObjects(fs.ctx, prefix)
	if err != nil {
		return fmt.Errorf("failed to list files at %s that are expected to be removed: %w", fs.GetPath(path), err)
	}

	keys := make([]string, 0, len(objects))
	for object := range objects {
		keys = append(keys, object)
	}

	if err := fs.deleteKeys(keys); err != nil {
		return fmt.Errorf("failed to remove data at %s: %w", fs.GetPath(path), err)
	}
	return nil
}

// maxDeleteObjects is the maximum number of keys per DeleteObjects request.
const maxDeleteObjects = 1_000

func (fs *s3FS) deleteKeys(keys []string) error {
	for len(keys) > 0 {
		batchLen := maxDeleteObjects
		if batchLen > len(keys) {
			batchLen = len(keys)
		}

		batch := keys[:batchLen]
		keys = keys[batchLen:]

		if err := fs.s3.deleteObjects(fs.ctx, batch); err != nil {
			return fmt.Errorf("failed to delete objects: %w", err)
		}
	}

	return nil
}

func (fs *s3FS) IsFileExist(path string) (bool, error) {
	key := fs.getS3Path(path)
	ok, err := fs.s3.headObject(fs.ctx, key)
	if err != nil {
		return false, fmt.Errorf("cannot check if file %q exists: %w", fs.GetPath(path), err)
	}
	return ok, nil
}

func (fs *s3FS) ListFilesRecursive(path string) (map[string]uint64, error) {
	prefix := fs.getS3Prefix(path)
	objects, err := fs.s3.listObjects(fs.ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("failed to list files at %s: %w", fs.GetPath(path), err)
	}

	files := make(map[string]uint64)
	for object, size := range objects {
		rel := strings.TrimPrefix(object, prefix)
		if rel == "" || strings.HasSuffix(rel, "/") {
			// Skip directories.
			continue
		}
		if size < 0 {
			logger.Panicf("object %s has negative size %d", object, size)
		}
		files[rel] = uint64(size)
	}
	return files, nil
}

func (fs *s3FS) ListDirs(path string) ([]string, error) {
	prefix := fs.getS3Prefix(path)
	prefixes, err := fs.s3.listCommonPrefixes(fs.ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("failed to list directories at %s: %w", fs.GetPath(path), err)
	}
	dirs := make([]string, 0, len(prefixes))
	for _, s := range prefixes {
		// s has the form <prefix><dir>/
		s = strings.TrimPrefix(s, prefix)
		s = strings.TrimSuffix(s, "/")
		dirs = append(dirs, s)
	}
	return dirs, nil
}

// getS3Path returns the object key for path relative to the storage root.
func (fs *s3FS) getS3Path(path string) string {
	key := filepath.Join(fs.prefix, path)
	// Replace \ with /
	key = filepath.ToSlash(key)
	// S3 keys must not start with "/", since the bucket root is an empty prefix,
	// and a leading slash creates an empty-named folder in the root.
	key = strings.TrimLeft(key, "/")
	if key == "." {
		return ""
	}
	return key
}

// getS3Prefix returns the key prefix for objects under path. It is empty for the bucket root.
func (fs *s3FS) getS3Prefix(path string) string {
	key := fs.getS3Path(path)
	if key == "" {
		return ""
	}
	return key + "/"
}

func (fs *s3FS) GetPath(path string) string {
	return "s3://" + fs.bucket + "/" + fs.getS3Path(path)
}

func (fs *s3FS) MustClose() {
	fs.cancel()
}
