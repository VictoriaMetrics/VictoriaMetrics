package handshake

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

// Each step opens a compressed connection pair, sends a payload and closes both ends.
// readLen < len(payload) closes the reader mid-stream, leaving unread data in the pooled zstd reader.
func TestBufferedConnReuseAcrossConnections(t *testing.T) {
	f := func(level, size, readLen int) {
		t.Helper()
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte('a' + (i*7+size+level)%26)
		}
		c1, c2 := net.Pipe()
		if err := c2.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
			t.Fatalf("cannot set read deadline: %s", err)
		}
		w := newBufferedConn(c1, level, false)
		r := newBufferedConn(c2, 0, true)
		// The write fails when the reader closes mid-stream, so its error is not checked.
		writeDone := make(chan struct{})
		go func() {
			if _, err := w.Write(payload); err == nil {
				_ = w.Flush()
			}
			close(writeDone)
		}()
		buf := make([]byte, readLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			t.Fatalf("level=%d size=%d: cannot read: %s", level, size, err)
		}
		if !bytes.Equal(buf, payload[:readLen]) {
			t.Fatalf("level=%d size=%d: unexpected data: got %q; want %q", level, size, buf[:min(32, len(buf))], payload[:min(32, readLen)])
		}
		_ = r.Close()
		<-writeDone
		_ = w.Close()
	}

	for i := range 10 {
		// full read
		f(1, 4<<10, 4<<10)
		// level changes between reuses of the pooled writer
		f(5, 64<<10, 64<<10)
		f(1+i%3, 300<<10, 300<<10)
		// reader closed mid-stream: leftovers must not leak into the next connection
		f(1, 512<<10, 100)
		f(3, 8<<10, 1)
		f(1, 4<<10, 4<<10)
	}
}
