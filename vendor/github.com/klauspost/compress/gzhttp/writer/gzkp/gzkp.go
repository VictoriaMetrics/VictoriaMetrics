// Package gzkp provides gzip compression through github.com/klauspost/compress/gzip.
package gzkp

import (
	"io"
	"sync"

	"github.com/klauspost/compress/gzhttp/writer"
	"github.com/klauspost/compress/gzip"
)

// gzipWriterPools stores a sync.Pool for each compression level for reuse of
// gzip.Writers. Use poolIndex to covert a compression level to an index into
// gzipWriterPools.
var gzipWriterPools [gzip.BestCompression - gzip.StatelessCompression + 1]*sync.Pool

func init() {
	for i := gzip.StatelessCompression; i <= gzip.BestCompression; i++ {
		addLevelPool(i)
	}
}

// poolIndex maps a compression level to its index into gzipWriterPools. It
// assumes that level is a valid gzip compression level.
func poolIndex(level int) int {
	if level > gzip.BestCompression {
		level = gzip.BestCompression
	}
	if level < gzip.StatelessCompression {
		level = gzip.BestSpeed
	}
	return level - gzip.StatelessCompression
}

func addLevelPool(level int) {
	gzipWriterPools[poolIndex(level)] = &sync.Pool{
		New: func() any { return newDest(level) },
	}
}

// dest is the destination of a pooled gzip.Writer. Close clears it, so the
// pool does not keep the caller's writer reachable. Reset(nil) would clear
// the hash tables, which is slow at levels 7-9.
type dest struct {
	io.Writer
	gz *gzip.Writer
}

// WriteString keeps io.WriteString from copying the header strings.
func (d *dest) WriteString(s string) (int, error) {
	return io.WriteString(d.Writer, s)
}

func newDest(level int) *dest {
	d := &dest{}
	// NewWriterLevel only returns error on a bad level, we are guaranteeing
	// that this will be a valid level so it is okay to ignore the returned
	// error.
	d.gz, _ = gzip.NewWriterLevel(d, level)
	return d
}

type pooledWriter struct {
	*gzip.Writer
	d     *dest
	index int
}

func (pw *pooledWriter) Close() error {
	err := pw.Writer.Close()
	pw.d.Writer = nil
	gzipWriterPools[pw.index].Put(pw.d)
	pw.Writer, pw.d = nil, nil
	return err
}

func NewWriter(w io.Writer, level int) writer.GzipWriter {
	index := poolIndex(level)
	d, ok := gzipWriterPools[index].Get().(*dest)
	if !ok {
		d = newDest(index + gzip.StatelessCompression)
	}
	d.Writer = w
	d.gz.Reset(d)
	return &pooledWriter{
		Writer: d.gz,
		d:      d,
		index:  index,
	}
}

// SetHeader will override the gzip header on pw.
func (pw *pooledWriter) SetHeader(h writer.Header) {
	pw.Name = h.Name
	pw.Extra = h.Extra
	pw.Comment = h.Comment
	pw.ModTime = h.ModTime
	pw.OS = h.OS
}

func Levels() (min, max int) {
	return gzip.StatelessCompression, gzip.BestCompression
}

func ImplementationInfo() string {
	return "klauspost/compress/gzip"
}
