package api

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeGracefulShutdownCompletesInFlightRequest(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	started := make(chan struct{})
	release := make(chan struct{})
	server := New(Options{})
	server.router = chi.NewRouter()
	server.router.Get("/in-flight", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "completed")
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()

	response := make(chan struct {
		status int
		body   string
		err    error
	}, 1)
	go func() {
		resp, err := http.Get("http://" + listener.Addr().String() + "/in-flight")
		if err != nil {
			response <- struct {
				status int
				body   string
				err    error
			}{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		response <- struct {
			status int
			body   string
			err    error
		}{status: resp.StatusCode, body: string(body), err: err}
	}()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach the handler")
	}
	cancel()
	select {
	case err := <-done:
		t.Fatalf("server stopped before the in-flight request completed: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	close(release)

	select {
	case result := <-response:
		require.NoError(t, result.err)
		assert.Equal(t, http.StatusOK, result.status)
		assert.Equal(t, "completed", result.body)
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight request did not complete")
	}
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("server did not stop after the request completed")
	}
}

func TestListenAndServeReturnsAddressInUse(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	server := New(Options{Addr: listener.Addr().String()})
	assert.Error(t, server.ListenAndServe(context.Background()))
}

func TestListenAndServeCancelledContextReturnsPromptly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	server := New(Options{Addr: "127.0.0.1:0"})
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe(ctx) }()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("server did not honor the canceled context")
	}
}

func TestServerTimeoutsOutlastTheRequestTimeout(t *testing.T) {
	for _, requestTimeout := range []time.Duration{time.Second, 60 * time.Second, 5 * time.Minute} {
		got := timeoutsFor(requestTimeout)
		assert.Equal(t, readHeaderTimeout, got.ReadHeader)
		assert.Positive(t, got.Read, "slow request bodies must time out")
		assert.Positive(t, got.Idle, "idle keep-alive connections must time out")
		assert.Greater(t, got.Write, requestTimeout, "a request the router allows must be able to write its answer")
		assert.Greater(t, got.Shutdown, got.Write, "shutdown must wait for a request that is still writing")
	}
	// The default request timeout is 60s; the old fixed 10s grace cut those requests off.
	assert.Greater(t, New(Options{}).timeouts.Shutdown, 60*time.Second)
	assert.Equal(t, timeoutsFor(90*time.Second), New(Options{Timeout: 90 * time.Second}).timeouts)
}

func TestServeClosesIdleAndSlowConnections(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	server := New(Options{})
	server.timeouts = serverTimeouts{
		ReadHeader: 200 * time.Millisecond, Read: 200 * time.Millisecond,
		Write: time.Second, Idle: 200 * time.Millisecond, Shutdown: time.Second,
	}
	server.router = chi.NewRouter()
	server.router.Post("/upload", func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusRequestTimeout)
			return
		}
		_, _ = io.WriteString(w, "read")
	})
	server.router.Get("/ok", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	defer func() { cancel(); <-done }()

	closedWithin := func(conn net.Conn, limit time.Duration) bool {
		_ = conn.SetReadDeadline(time.Now().Add(limit))
		buf := make([]byte, 4096)
		for {
			if _, err := conn.Read(buf); err != nil {
				var netErr net.Error
				return !errors.As(err, &netErr) || !netErr.Timeout()
			}
		}
	}

	// A body that never finishes arriving is cut off by ReadTimeout.
	slow, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	defer func() { _ = slow.Close() }()
	_, err = io.WriteString(slow, "POST /upload HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\npartial")
	require.NoError(t, err)
	assert.True(t, closedWithin(slow, 3*time.Second), "a stalled request body held the connection open")

	// An idle keep-alive connection is closed by IdleTimeout.
	idle, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	defer func() { _ = idle.Close() }()
	_, err = io.WriteString(idle, "GET /ok HTTP/1.1\r\nHost: x\r\n\r\n")
	require.NoError(t, err)
	assert.True(t, closedWithin(idle, 3*time.Second), "an idle keep-alive connection was held open")
}

func TestServeShutdownWaitsForARequestUpToTheRequestTimeout(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = listener.Close() }()

	// A request that runs for most of a 1s request timeout must still finish
	// when shutdown starts right after it arrives.
	server := New(Options{Timeout: time.Second})
	started := make(chan struct{})
	server.router = chi.NewRouter()
	server.router.Get("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(800 * time.Millisecond)
		_, _ = io.WriteString(w, "completed")
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()

	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + listener.Addr().String() + "/slow")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		got <- result{string(b), err}
	}()
	<-started
	cancel()
	r := <-got
	require.NoError(t, r.err)
	assert.Equal(t, "completed", r.body)
	assert.NoError(t, <-done)
}
