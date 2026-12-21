// Copyright (c) 2021 Klaus Post. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package gzhttp

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// Transport will wrap an HTTP transport with a custom handler
// that will request gzip and automatically decompress it.
// Using this is significantly faster than using the default transport.
func Transport(parent http.RoundTripper, opts ...transportOption) http.RoundTripper {
	g := gzRoundtripper{parent: parent, withZstd: true, withGzip: true}
	for _, o := range opts {
		o(&g)
	}
	var ae []string
	if g.withZstd {
		ae = append(ae, "zstd")
	}
	if g.brotliDecoder != nil {
		ae = append(ae, "br")
	}
	if g.withGzip {
		ae = append(ae, "gzip")
	}
	g.acceptEncoding = strings.Join(ae, ",")
	return &g
}

type transportOption func(c *gzRoundtripper)

// TransportEnableZstd will send Zstandard as a compression option to the server.
// Enabled by default, but may be disabled if future problems arise.
func TransportEnableZstd(b bool) transportOption {
	return func(c *gzRoundtripper) {
		c.withZstd = b
	}
}

// TransportEnableGzip will send Gzip as a compression option to the server.
// Enabled by default.
func TransportEnableGzip(b bool) transportOption {
	return func(c *gzRoundtripper) {
		c.withGzip = b
	}
}

// TransportZstdDecoderOptions sets options for the decoders of zstd
// responses. They are applied after the defaults, which limit the window to
// 8 MiB, so zstd.WithDecoderMaxWindow can raise it.
// WithDecoderConcurrency(1) is forced.
func TransportZstdDecoderOptions(opts ...zstd.DOption) transportOption {
	var pool *sync.Pool
	if len(opts) > 0 {
		opts = append([]zstd.DOption{zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(zstdMaxWindow)}, opts...)
		opts = append(opts, zstd.WithDecoderConcurrency(1))
		pool = &sync.Pool{New: func() any {
			z, err := zstd.NewReader(nil, opts...)
			if err != nil {
				panic(err)
			}
			return z
		}}
		// Panic on invalid options here, not on the first response.
		pool.Put(pool.Get())
	}
	return func(c *gzRoundtripper) {
		c.zstdPool = pool
	}
}

// TransportBrotliDecoder sends brotli ("br") as a compression option to the
// server and decodes brotli responses with newReader. Disabled by default,
// since this package has no brotli decoder of its own.
// newReader must return a decoder reading r. Its Close releases the decoder
// and must not close r; it is not called during a Read.
// If newReader returns an error, the returned reader is not used.
func TransportBrotliDecoder(newReader func(r io.Reader) (io.ReadCloser, error)) transportOption {
	return func(c *gzRoundtripper) {
		c.brotliDecoder = newReader
	}
}

// TransportCustomEval will send the header of a response to a custom function.
// If the function returns false, the response will be returned as-is,
// Otherwise it will be decompressed based on Content-Encoding field, regardless
// of whether the transport added the encoding, unless the response body is
// writable (such as a 101 Switching Protocols upgrade).
func TransportCustomEval(fn func(header http.Header) bool) transportOption {
	return func(c *gzRoundtripper) {
		c.customEval = fn
	}
}

// TransportAlwaysDecompress will always decompress the response,
// regardless of whether we requested it or not.
// Default is false, which will pass compressed data through
// if we did not request compression.
func TransportAlwaysDecompress(enabled bool) transportOption {
	return func(c *gzRoundtripper) {
		c.alwaysDecomp = enabled
	}
}

type gzRoundtripper struct {
	parent             http.RoundTripper
	acceptEncoding     string
	withZstd, withGzip bool
	alwaysDecomp       bool
	customEval         func(header http.Header) bool
	zstdPool           *sync.Pool // nil uses zstdReaderPool
	brotliDecoder      func(io.Reader) (io.ReadCloser, error)
}

func (g *gzRoundtripper) RoundTrip(req *http.Request) (*http.Response, error) {
	var requestedComp bool
	if req.Header.Get("Accept-Encoding") == "" &&
		req.Header.Get("Range") == "" &&
		req.Method != "HEAD" {
		// Request gzip only, not deflate. Deflate is ambiguous and
		// not as universally supported anyway.
		// See: https://zlib.net/zlib_faq.html#faq39
		//
		// Note that we don't request this for HEAD requests,
		// due to a bug in nginx:
		//   https://trac.nginx.org/nginx/ticket/358
		//   https://golang.org/issue/5522
		//
		// We don't request gzip if the request is for a range, since
		// auto-decoding a portion of a gzipped document will just fail
		// anyway. See https://golang.org/issue/8923
		requestedComp = len(g.acceptEncoding) > 0
		req = req.Clone(req.Context())
		req.Header.Set("Accept-Encoding", g.acceptEncoding)
	}

	resp, err := g.parent.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	decompress := g.alwaysDecomp
	if g.customEval != nil {
		if !g.customEval(resp.Header) {
			return resp, nil
		}
		decompress = true
	} else {
		if !requestedComp && !g.alwaysDecomp {
			return resp, nil
		}
	}
	// Do not wrap writable bodies (such as 101 Switching Protocols or
	// tunnels), since the decoders only implement io.ReadCloser.
	if _, ok := resp.Body.(io.Writer); ok {
		return resp, nil
	}
	// Decompress
	if (decompress || g.withGzip) && asciiEqualFold(resp.Header.Get("Content-Encoding"), "gzip") {
		resp.Body = &gzipReader{body: resp.Body}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
	}
	if (decompress || g.withZstd) && asciiEqualFold(resp.Header.Get("Content-Encoding"), "zstd") {
		resp.Body = &zstdReader{body: resp.Body, pool: g.zstdPool}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
	}
	if g.brotliDecoder != nil && asciiEqualFold(resp.Header.Get("Content-Encoding"), "br") {
		resp.Body = &brotliReader{body: resp.Body, newReader: g.brotliDecoder}
		resp.Header.Del("Content-Encoding")
		resp.Header.Del("Content-Length")
		resp.ContentLength = -1
		resp.Uncompressed = true
	}

	return resp, nil
}

var errReadOnClosedBody = errors.New("gzhttp: read on closed body")

const (
	guardReading = 1 << iota
	guardClosed
)

// readGuard lets Close be called while a Read is in progress, as net/http
// allows for response bodies. The decoder must then stay with that Read
// until it returns, so it is released by whichever of the two finishes last.
type readGuard struct {
	state atomic.Uint32
}

// start marks a Read as in progress, unless the body is closed.
func (g *readGuard) start() bool {
	return g.state.CompareAndSwap(0, guardReading)
}

// done ends a Read and reports whether it must release the decoder.
func (g *readGuard) done() bool {
	return g.state.And(^uint32(guardReading))&guardClosed != 0
}

// close marks the body closed and reports whether Close must release the
// decoder, which is when no Read is in progress.
func (g *readGuard) close() bool {
	return g.state.Or(guardClosed) == 0
}

var gzReaderPool sync.Pool

// gzipReader wraps a request or response body so it can lazily
// call gzip.NewReader on the first call to Read
type gzipReader struct {
	body  io.ReadCloser // underlying HTTP/1 body framing
	zr    *gzip.Reader  // lazily-initialized gzip reader
	zerr  error         // any error from gzip.NewReader; sticky
	guard readGuard     // lets Close run during a Read
}

func (gz *gzipReader) Read(p []byte) (n int, err error) {
	if !gz.guard.start() {
		return 0, errReadOnClosedBody
	}
	defer func() {
		if gz.guard.done() {
			gz.release()
		}
	}()
	if gz.zr == nil {
		if gz.zerr == nil {
			zr, ok := gzReaderPool.Get().(*gzip.Reader)
			if ok {
				gz.zr, gz.zerr = zr, zr.Reset(gz.body)
			} else {
				gz.zr, gz.zerr = gzip.NewReader(gz.body)
			}
		}
		if gz.zerr != nil {
			return 0, gz.zerr
		}
	}

	return gz.zr.Read(p)
}

func (gz *gzipReader) Close() error {
	if gz.guard.close() {
		gz.release()
	}
	return gz.body.Close()
}

// closeDecoder is Close without closing the body.
func (gz *gzipReader) closeDecoder() {
	if gz.guard.close() {
		gz.release()
	}
}

func (gz *gzipReader) release() {
	if gz.zr != nil {
		// Don't keep the body reachable from the pool.
		gz.zr.Reset(nil)
		gzReaderPool.Put(gz.zr)
		gz.zr = nil
	}
}

// asciiEqualFold is strings.EqualFold, ASCII only. It reports whether s and t
// are equal, ASCII-case-insensitively.
func asciiEqualFold(s, t string) bool {
	if len(s) != len(t) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if lower(s[i]) != lower(t[i]) {
			return false
		}
	}
	return true
}

// lower returns the ASCII lowercase version of b.
func lower(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

// zstdMaxWindow is the window size limit RFC 9659 sets for the zstd
// content coding. Chrome enforces the same limit.
const zstdMaxWindow = 8 << 20

// zstdReaderPool pools zstd decoders.
var zstdReaderPool = sync.Pool{New: func() any {
	z, err := zstd.NewReader(nil, zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(zstdMaxWindow), zstd.WithDecoderConcurrency(1))
	if err != nil {
		panic(err)
	}
	return z
}}

// zstdReader wraps a request or response body so it can lazily
// get a pooled zstd decoder on the first call to Read
type zstdReader struct {
	body  io.ReadCloser // underlying HTTP/1 body framing
	zr    *zstd.Decoder // lazily-initialized zstd reader
	zerr  error         // any error from the decoder; sticky
	pool  *sync.Pool    // nil uses zstdReaderPool
	guard readGuard     // lets Close run during a Read
}

func (zr *zstdReader) Read(p []byte) (n int, err error) {
	if !zr.guard.start() {
		return 0, errReadOnClosedBody
	}
	defer func() {
		if zr.guard.done() {
			zr.release()
		}
	}()
	if zr.zerr != nil {
		return 0, zr.zerr
	}
	if zr.zr == nil {
		if zr.pool == nil {
			zr.pool = &zstdReaderPool
		}
		zr.zr = zr.pool.Get().(*zstd.Decoder)
		zr.zerr = zr.zr.Reset(zr.body)
		if zr.zerr != nil {
			return 0, zr.zerr
		}
	}
	n, err = zr.zr.Read(p)
	if err != nil {
		// Usually this will be io.EOF,
		// stash the decoder and keep the error.
		zr.release()
		zr.zerr = err
	}
	return
}

func (zr *zstdReader) Close() error {
	if zr.guard.close() {
		zr.release()
	}
	return zr.body.Close()
}

// closeDecoder is Close without closing the body.
func (zr *zstdReader) closeDecoder() {
	if zr.guard.close() {
		zr.release()
	}
}

func (zr *zstdReader) release() {
	if zr.zr != nil {
		zr.zr.Reset(nil)
		zr.pool.Put(zr.zr)
		zr.zr = nil
	}
}

// brotliReader wraps a request or response body so it can lazily
// get a decoder from newReader on the first call to Read.
type brotliReader struct {
	body      io.ReadCloser // underlying HTTP/1 body framing
	newReader func(io.Reader) (io.ReadCloser, error)
	br        io.ReadCloser // lazily-initialized brotli reader
	berr      error         // any error from the decoder; sticky
	guard     readGuard     // lets Close run during a Read
}

func (br *brotliReader) Read(p []byte) (n int, err error) {
	if !br.guard.start() {
		return 0, errReadOnClosedBody
	}
	defer func() {
		if br.guard.done() {
			br.release()
		}
	}()
	if br.berr != nil {
		return 0, br.berr
	}
	if br.br == nil {
		// net/http uses NoBody for messages without a body, such as a 304.
		// An empty brotli stream is invalid, so read it as empty like gzip does.
		if br.body == http.NoBody {
			br.berr = io.EOF
			return 0, io.EOF
		}
		dec, err := br.newReader(br.body)
		if err != nil {
			br.berr = err
			return 0, err
		}
		br.br = dec
	}
	n, err = br.br.Read(p)
	if err != nil {
		// Usually io.EOF: release the decoder and keep the error.
		br.release()
		br.berr = err
	}
	return n, err
}

func (br *brotliReader) Close() error {
	if br.guard.close() {
		br.release()
	}
	return br.body.Close()
}

// closeDecoder is Close without closing the body.
func (br *brotliReader) closeDecoder() {
	if br.guard.close() {
		br.release()
	}
}

func (br *brotliReader) release() {
	if br.br != nil {
		br.br.Close()
		br.br = nil
	}
}
