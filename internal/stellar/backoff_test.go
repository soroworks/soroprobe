package stellar

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestBackoffDelayCapped guards against an unbounded or overflowing sleep
// when a large --retries is given (#560): the delay must never exceed
// maxBackoff, however large attempt or baseDelay is.
func TestBackoffDelayCapped(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		baseDelay time.Duration
		attempt   int
	}{
		{"small attempt stays under the cap", 100 * time.Millisecond, 1},
		{"large attempt would overflow without a cap", 100 * time.Millisecond, 62},
		{"large base delay with a modest attempt", time.Hour, 10},
		{"attempt at the shift boundary", 100 * time.Millisecond, 33},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := backoffDelay(c.baseDelay, c.attempt)
			assert.Greater(t, got, time.Duration(0), "delay must be positive")
			assert.LessOrEqual(t, got, maxBackoff, "delay must never exceed the cap")
		})
	}
}

// TestBackoffDelayGrowsExponentiallyBelowTheCap checks the cap doesn't
// distort ordinary small-attempt behavior.
func TestBackoffDelayGrowsExponentiallyBelowTheCap(t *testing.T) {
	t.Parallel()

	baseDelay := 10 * time.Millisecond
	first := backoffDelay(baseDelay, 1)
	second := backoffDelay(baseDelay, 2)

	// first is baseDelay*1 + jitter in [0, baseDelay); second is
	// baseDelay*2 + jitter in [0, baseDelay). Their ranges don't overlap.
	assert.Less(t, first, 2*baseDelay)
	assert.GreaterOrEqual(t, second, 2*baseDelay)
	assert.Less(t, second, 3*baseDelay)
}
