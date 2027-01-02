package opentsdb

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

type switchTestListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newSwitchTestListener() *switchTestListener {
	return &switchTestListener{
		conns:  make(chan net.Conn),
		closed: make(chan struct{}),
	}
}

func (ln *switchTestListener) Accept() (net.Conn, error) {
	select {
	case c := <-ln.conns:
		return c, nil
	case <-ln.closed:
		return nil, net.ErrClosed
	}
}

func (ln *switchTestListener) Close() error {
	ln.once.Do(func() { close(ln.closed) })
	return nil
}

func (ln *switchTestListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
}

// Stop must not wait for a consumer to accept a connection that has already
// been classified as HTTP or telnet.
func TestListenerSwitchStopWithPendingConnectionHTTP(t *testing.T) {
	testListenerSwitchStopWithPendingConnection(t, 'P')
}

func TestListenerSwitchStopWithPendingConnectionTelnet(t *testing.T) {
	testListenerSwitchStopWithPendingConnection(t, 'p')
}

func testListenerSwitchStopWithPendingConnection(t *testing.T, first byte) {
	t.Helper()

	ln := newSwitchTestListener()
	ls := newListenerSwitch(ln)
	client, server := net.Pipe()
	defer client.Close()
	ln.conns <- server
	if err := client.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Write([]byte{first}); err != nil {
		t.Fatal(err)
	}

	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- ls.stop() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		// Release the blocked handoff to avoid leaking a goroutine
		// when the regression is run against an unfixed build.
		ch := ls.httpConnsCh
		if first == 'p' {
			ch = ls.telnetConnsCh
		}
		select {
		case c, ok := <-ch:
			if ok {
				_ = c.Close()
			}
		case <-time.After(time.Second):
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("cleanup listener stop: %v", err)
			}
		case <-time.After(time.Second):
		}
		t.Fatal("listener switch failed to stop with an unaccepted classified connection")
	}
	if _, err := ls.newHTTPListener().Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("HTTP Accept after stop: got %v; want net.ErrClosed", err)
	}
	if _, err := ls.newTelnetListener().Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("telnet Accept after stop: got %v; want net.ErrClosed", err)
	}
	var b [1]byte
	if _, err := client.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Errorf("pending connection wasn't closed: got %v; want EOF", err)
	}
}

type gatedHTTPTestListener struct {
	net.Listener
	accepted   chan struct{}
	closing    chan struct{}
	closeOnce  sync.Once
	acceptOnce sync.Once
}

func (ln *gatedHTTPTestListener) Accept() (net.Conn, error) {
	c, err := ln.Listener.Accept()
	if err == nil {
		ln.acceptOnce.Do(func() {
			close(ln.accepted)
			<-ln.closing
		})
	}
	return c, err
}

func (ln *gatedHTTPTestListener) Close() error {
	ln.closeOnce.Do(func() { close(ln.closing) })
	return ln.Listener.Close()
}

// observedTCPListener signals after the classifier has read the first byte
// and cleared its read deadline. It does not change socket behavior.
type observedTCPListener struct {
	net.Listener
	classified chan struct{}
}

func (ln *observedTCPListener) Accept() (net.Conn, error) {
	c, err := ln.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &observedTCPConn{Conn: c, classified: ln.classified}, nil
}

type observedTCPConn struct {
	net.Conn
	classified chan struct{}
	once       sync.Once
}

func (c *observedTCPConn) SetReadDeadline(t time.Time) error {
	err := c.Conn.SetReadDeadline(t)
	if err == nil && t.IsZero() {
		c.once.Do(func() { c.classified <- struct{}{} })
	}
	return err
}

// Reproduce the cycle with a real TCP listener and net/http.Server. The
// gate ensures the first Accept returns while Shutdown is closing listeners.
func TestListenerSwitchHTTPShutdown(t *testing.T) {
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	observed := &observedTCPListener{Listener: tcp, classified: make(chan struct{}, 2)}
	ls := newListenerSwitch(observed)
	ln := &gatedHTTPTestListener{
		Listener: ls.newHTTPListener(),
		accepted: make(chan struct{}),
		closing:  make(chan struct{}),
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}
	served := make(chan error, 1)
	go func() { served <- s.Serve(ln) }()

	const req = "POST /api/put HTTP/1.1\r\nHost: localhost\r\nContent-Length: 0\r\n\r\n"
	dial := func() net.Conn {
		t.Helper()
		c, err := net.DialTimeout("tcp4", tcp.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(c, req); err != nil {
			_ = c.Close()
			t.Fatal(err)
		}
		return c
	}
	first := dial()
	defer first.Close()
	select {
	case <-ln.accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP server did not accept the first connection")
	}
	// The HTTP Accept loop is gated, so the second classified HTTP
	// connection cannot be handed off to it.
	second := dial()
	defer second.Close()
	for range 2 {
		select {
		case <-observed.classified:
		case <-time.After(2 * time.Second):
			t.Fatal("both connections should be classified before Shutdown")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- s.Shutdown(ctx) }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		// Release the pending switch handoff on baseline to unblock the
		// HTTP server and keep the failure bounded.
		select {
		case c, ok := <-ls.httpConnsCh:
			if ok {
				_ = c.Close()
			}
		case <-time.After(time.Second):
		}
		select {
		case err := <-stopped:
			if err != nil {
				t.Errorf("cleanup HTTP shutdown: %v", err)
			}
		case <-time.After(3 * time.Second):
		}
		t.Fatal("HTTP Shutdown did not return while a classified connection was pending")
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		t.Errorf("Serve: got %v; want http.ErrServerClosed", err)
	}
}

// Routing a connection to a live consumer preserves every byte including
// the first byte used for classification. Closing either consumer also ends
// the underlying listener switch.
func TestListenerSwitchDispatchPOST(t *testing.T) {
	testListenerSwitchDispatch(t, "POST")
}

func TestListenerSwitchDispatchTelnet(t *testing.T) {
	testListenerSwitchDispatch(t, "put")
}

func TestListenerSwitchDispatchGET(t *testing.T) {
	testListenerSwitchDispatch(t, "GET")
}

func testListenerSwitchDispatch(t *testing.T, payload string) {
	t.Helper()

	ln := newSwitchTestListener()
	ls := newListenerSwitch(ln)
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	ln.conns <- server

	if err := client.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	written := make(chan error, 1)
	go func() {
		_, err := io.WriteString(client, payload)
		written <- err
	}()
	listener := ls.newHTTPListener()
	if payload[0] == 'p' {
		listener = ls.newTelnetListener()
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := listener.Accept()
		accepted <- c
	}()
	var c net.Conn
	select {
	case c = <-accepted:
		if c == nil {
			t.Fatal("expected an accepted connection")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected the classified connection on the selected listener")
	}
	defer c.Close()

	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != payload {
		t.Fatalf("received %q; want %q", got, payload)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	// Simultaneous calls to either logical listener's Close
	// must not double-close the shared cancellation channel.
	stopped := make(chan error, 2)
	go func() { stopped <- ls.newHTTPListener().Close() }()
	go func() { stopped <- ls.newTelnetListener().Close() }()
	for range 2 {
		select {
		case err := <-stopped:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("listener close did not finish")
		}
	}
	// A connection already owned by a consumer is not abandoned:
	// stopping the listener does not close the accepted socket.
	if err := client.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := c.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	go func() {
		_, err := io.WriteString(client, "!")
		written <- err
	}()
	var b [1]byte
	if _, err := io.ReadFull(c, b[:]); err != nil || b[0] != '!' {
		t.Errorf("accepted connection after stop: got %q, %v; want !", b, err)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
}
