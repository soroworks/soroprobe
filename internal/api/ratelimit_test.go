package api

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTakeTokensOversizedBatchGoesIntoDebtInsteadOfRaisingCapacity proves the
// fix for the bug where a batch larger than the configured burst permanently
// raised that client's capacity. A batch costing more than the burst can
// never be served by waiting (tokens can never climb past capacity), so it
// must be let through immediately, going into debt, rather than rejected
// forever or allowed by inflating capacity for every later request.
func TestTakeTokensOversizedBatchGoesIntoDebtInsteadOfRaisingCapacity(t *testing.T) {
	s := New(Options{RateLimitPerMinute: 6_000, RateLimitBurst: 1})
	now := time.Now()

	// A normal request spends the client's only token.
	require.Equal(t, 0, s.takeTokens("client", 1, now))

	bucket := s.clients["client"]
	require.NotNil(t, bucket)
	require.Equal(t, 1.0, bucket.capacity, "capacity starts at the configured burst")
	require.Equal(t, 0.0, bucket.tokens)

	// A batch costing twice the burst can never be served by waiting, since
	// tokens never climb past capacity. It must be let through now.
	assert.Equal(t, 0, s.takeTokens("client", 2, now), "an oversized batch must be served, not rejected outright")
	assert.Equal(t, 1.0, bucket.capacity, "capacity must stay at the configured burst, not grow to the batch's cost")
	assert.Equal(t, -2.0, bucket.tokens, "the oversized batch goes into debt instead")

	// While in debt, even a normal-sized request waits for the debt to clear.
	now = now.Add(1 * time.Millisecond)
	retryAfter := s.takeTokens("client", 1, now)
	assert.Positive(t, retryAfter, "a normal request must still wait while the client is in debt")

	// Once the debt is fully repaid, the client is back to exactly its
	// configured burst: a normal request is served immediately, and nothing
	// about the earlier oversized batch left it with extra headroom.
	now = now.Add(time.Duration(float64(time.Second) * 3 / s.ratePerSecond))
	assert.GreaterOrEqual(t, bucket.tokens+(now.Sub(bucket.updatedAt).Seconds()*s.ratePerSecond), 0.0)
	assert.Equal(t, 0, s.takeTokens("client", 1, now), "a normal request is served once the debt clears")
	assert.Equal(t, 1.0, bucket.capacity, "capacity is still exactly the configured burst after the debt is repaid")
	assert.LessOrEqual(t, bucket.tokens, 1.0, "tokens can never exceed the original burst capacity")
}

// TestTakeTokensNormalBatchesAreUnaffected is a regression guard: the fix for
// oversized batches must not change behavior for a request that fits within
// the configured burst.
func TestTakeTokensNormalBatchesAreUnaffected(t *testing.T) {
	s := New(Options{RateLimitPerMinute: 6_000, RateLimitBurst: 5})
	now := time.Now()

	assert.Equal(t, 0, s.takeTokens("client", 5, now), "a batch within the burst is served immediately")
	bucket := s.clients["client"]
	require.NotNil(t, bucket)
	assert.Equal(t, 0.0, bucket.tokens)

	retryAfter := s.takeTokens("client", 1, now)
	assert.Positive(t, retryAfter, "no tokens left: the next request must wait")
}
