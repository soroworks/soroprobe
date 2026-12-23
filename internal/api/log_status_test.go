package api_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/api"
	"github.com/soroworks/soroprobe/internal/probe"
	"github.com/soroworks/soroprobe/internal/stellar/stellartest"
)

// TestLogRequestsRecordsStatusCode verifies that logRequests logs the
// response status alongside method, path and duration. Before this fix, the
// request log carried no status at all, so a 4xx or 5xx response left no
// trace of what actually happened at debug level.
func TestLogRequestsRecordsStatusCode(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	p, err := probe.New(probe.Options{
		Client:        stellartest.NewFake(t),
		SourceAccount: stellartest.SourceAccount,
	})
	require.NoError(t, err)

	h := api.New(api.Options{Prober: p, Logger: logger}).Handler()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil).WithContext(context.Background())
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, buf.String(), `"status":200`)
	assert.Contains(t, buf.String(), `"path":"/healthz"`)

	buf.Reset()
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/does-not-exist", nil).WithContext(context.Background())
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, buf.String(), `"status":404`)
}
