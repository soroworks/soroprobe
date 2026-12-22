package main

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/soroworks/soroprobe/internal/config"
)

func TestIsLoopbackAddr(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:8080":   true,
		"127.1.2.3:8080":   true,
		"[::1]:8080":       true,
		"localhost:8080":   true,
		"LOCALHOST:8080":   true,
		":8080":            false,
		"0.0.0.0:8080":     false,
		"[::]:8080":        false,
		"10.0.0.5:8080":    false,
		"192.168.1.2:80":   false,
		"example.com:8080": false,
		"api.internal:443": false,
	}
	for addr, want := range cases {
		assert.Equal(t, want, isLoopbackAddr(addr), addr)
	}
	assert.True(t, isLoopbackAddr(config.DefaultHTTPAddr), "the default must not warn")
}

func TestWarnIfPlaintext(t *testing.T) {
	capture := func(addr string, tls, token bool) string {
		var buf bytes.Buffer
		warnIfPlaintext(slog.New(slog.NewTextHandler(&buf, nil)), addr, tls, token)
		return buf.String()
	}

	// A non-loopback plaintext listener warns, and names the token when one is set.
	out := capture("0.0.0.0:8080", false, true)
	assert.Contains(t, out, "level=WARN")
	assert.Contains(t, out, "API_TOKEN bearer token is sent in the clear")
	assert.Contains(t, out, "addr=0.0.0.0:8080")
	assert.Contains(t, out, "--tls-cert")

	out = capture(":8080", false, false)
	assert.Contains(t, out, "level=WARN")
	assert.Contains(t, out, "unencrypted")
	assert.NotContains(t, out, "API_TOKEN")

	// TLS, or a loopback address, is quiet.
	for _, quiet := range []struct {
		addr string
		tls  bool
	}{{"0.0.0.0:8080", true}, {"127.0.0.1:8080", false}, {"[::1]:9000", false}, {"localhost:8080", false}} {
		assert.Empty(t, capture(quiet.addr, quiet.tls, true), "%+v", quiet)
	}
	assert.Equal(t, 1, strings.Count(capture("10.0.0.5:8080", false, true), "\n"), "one warning line")
}
