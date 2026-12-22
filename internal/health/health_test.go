package health_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/health"
)

func ptr(n uint32) *uint32 { return &n }

func TestEvaluateThresholds(t *testing.T) {
	t.Parallel()

	// Deliberately small thresholds keep the boundary arithmetic readable.
	thresholds := health.Thresholds{Warn: 1000, Critical: 100}
	const current = 5000

	tests := []struct {
		name      string
		liveUntil *uint32
		want      health.Status
		remaining int64
	}{
		{"far in the future is healthy", ptr(current + 100_000), health.StatusHealthy, 100_000},
		{"just above the warn threshold is healthy", ptr(current + 1001), health.StatusHealthy, 1001},
		{"exactly at the warn threshold warns", ptr(current + 1000), health.StatusWarning, 1000},
		{"inside the warn band warns", ptr(current + 500), health.StatusWarning, 500},
		{"just above the critical threshold warns", ptr(current + 101), health.StatusWarning, 101},
		{"exactly at the critical threshold is critical", ptr(current + 100), health.StatusCritical, 100},
		{"inside the critical band is critical", ptr(current + 10), health.StatusCritical, 10},
		{"expiring this ledger is critical, not expired", ptr(current), health.StatusCritical, 0},
		{"one ledger past is expired", ptr(current - 1), health.StatusExpired, -1},
		{"long past is expired", ptr(current - 4000), health.StatusExpired, -4000},
		{"no ttl reported is unknown", nil, health.StatusUnknown, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := health.Evaluate(tt.liveUntil, current, health.DurabilityPersistent, thresholds)
			assert.Equal(t, tt.want, got.Status)
			assert.Equal(t, tt.remaining, got.LedgersRemaining)
			assert.True(t, got.Present)
		})
	}
}

func TestEvaluateConvertsLedgersToTime(t *testing.T) {
	t.Parallel()

	// One day is 17,280 ledgers at the five second target close time.
	got := health.Evaluate(ptr(1_017_280), 1_000_000, health.DurabilityPersistent, health.DefaultThresholds)
	assert.Equal(t, 24*time.Hour, got.EstimatedTimeLeft)
	assert.Equal(t, int64(17_280), got.LedgersRemaining)
}

func TestEvaluateUsesMeasuredCloseTime(t *testing.T) {
	t.Parallel()

	got := health.EvaluateWithCloseTime(ptr(1_000_010), 1_000_000, health.DurabilityPersistent, health.DefaultThresholds, 4*time.Second)
	assert.Equal(t, 40*time.Second, got.EstimatedTimeLeft)
}

func TestThresholdOverrideJSONRoundTrip(t *testing.T) {
	t.Parallel()

	// Both pointer fields are set so their JSON tags and values are exercised
	// rather than omitted by omitempty.
	original := health.ThresholdOverride{
		Warn:     ptr(120_960),
		Critical: ptr(17_280),
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded health.ThresholdOverride
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	assert.Equal(t, original, decoded)
}

func TestThresholdOverridesJSONRoundTrip(t *testing.T) {
	t.Parallel()

	// Every per-kind override, and both thresholds inside each, is populated so
	// no field is dropped by omitempty.
	original := health.ThresholdOverrides{
		Instance: &health.ThresholdOverride{Warn: ptr(120_960), Critical: ptr(17_280)},
		Code:     &health.ThresholdOverride{Warn: ptr(60_480), Critical: ptr(8_640)},
		Data:     &health.ThresholdOverride{Warn: ptr(30_240), Critical: ptr(4_320)},
	}

	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded health.ThresholdOverrides
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	assert.Equal(t, original, decoded)
}

func TestResolveThresholdsPerKindFallsBackIndependently(t *testing.T) {
	t.Parallel()

	warn := uint32(500)
	global := health.Thresholds{Warn: 1000, Critical: 100}
	got := health.ResolveThresholds(health.EntryKindInstance, global, health.ThresholdOverrides{
		Instance: &health.ThresholdOverride{Warn: &warn},
	})
	assert.Equal(t, health.Thresholds{Warn: 500, Critical: 100}, got)
	assert.Equal(t, global, health.ResolveThresholds(health.EntryKindCode, global, health.ThresholdOverrides{}))
}

func TestResolveThresholdsEdgeCases(t *testing.T) {
	t.Parallel()

	global := health.Thresholds{Warn: 1000, Critical: 100}

	// Table-driven edge cases: empty input, invalid input, and boundary values.
	tests := []struct {
		name      string
		kind      health.EntryKind
		global    health.Thresholds
		overrides health.ThresholdOverrides
		want      health.Thresholds
	}{
		{
			name:      "empty input kind with zero global and empty overrides returns zero thresholds",
			kind:      health.EntryKind(""),
			global:    health.Thresholds{},
			overrides: health.ThresholdOverrides{},
			want:      health.Thresholds{Warn: 0, Critical: 0},
		},
		{
			name:   "invalid input kind ignores configured overrides and falls back to global",
			kind:   health.EntryKind("invalid_or_unknown_kind"),
			global: global,
			overrides: health.ThresholdOverrides{
				Instance: &health.ThresholdOverride{Warn: ptr(500), Critical: ptr(50)},
				Code:     &health.ThresholdOverride{Warn: ptr(400), Critical: ptr(40)},
				Data:     &health.ThresholdOverride{Warn: ptr(300), Critical: ptr(30)},
			},
			want: global,
		},
		{
			name:   "boundary values override global with exact zero and maximum uint32 thresholds",
			kind:   health.EntryKindData,
			global: global,
			overrides: health.ThresholdOverrides{
				Data: &health.ThresholdOverride{
					Warn:     ptr(^uint32(0)),
					Critical: ptr(0),
				},
			},
			want: health.Thresholds{Warn: ^uint32(0), Critical: 0},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := health.ResolveThresholds(tt.kind, tt.global, tt.overrides)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEvaluateExpiredHasNegativeTime(t *testing.T) {
	t.Parallel()

	got := health.Evaluate(ptr(900_000), 1_000_000, health.DurabilityPersistent, health.DefaultThresholds)
	assert.Equal(t, health.StatusExpired, got.Status)
	assert.Negative(t, got.LedgersRemaining)
	assert.Negative(t, got.EstimatedTimeLeft)
}

func TestDefaultThresholdsMatchDocumentedDurations(t *testing.T) {
	t.Parallel()

	// The README states these as roughly seven days and one day.
	assert.Equal(t, 7*24*time.Hour, time.Duration(health.DefaultThresholds.Warn)*health.LedgerCloseTime)
	assert.Equal(t, 24*time.Hour, time.Duration(health.DefaultThresholds.Critical)*health.LedgerCloseTime)
}

func TestAbsent(t *testing.T) {
	t.Parallel()

	got := health.Absent(1234)
	assert.False(t, got.Present)
	assert.Equal(t, health.StatusMissing, got.Status)
	assert.Equal(t, uint32(1234), got.CurrentLedger)
	assert.Nil(t, got.LiveUntilLedger)
	assert.Equal(t, "not found on ledger", got.Describe())
}

func TestDurabilityExpiryConsequences(t *testing.T) {
	t.Parallel()

	// This distinction is the single most important thing SoroProbe reports:
	// a temporary entry that lapses is gone for good.
	assert.True(t, health.DurabilityPersistent.Archivable())
	assert.Contains(t, health.DurabilityPersistent.OnExpiry(), "restorable")

	assert.False(t, health.DurabilityTemporary.Archivable())
	assert.Contains(t, health.DurabilityTemporary.OnExpiry(), "deleted permanently")
}

func TestDescribeMentionsExpiryConsequence(t *testing.T) {
	t.Parallel()

	temp := health.Evaluate(ptr(100), 200, health.DurabilityTemporary, health.DefaultThresholds)
	assert.Contains(t, temp.Describe(), "deleted permanently")

	persistent := health.Evaluate(ptr(100), 200, health.DurabilityPersistent, health.DefaultThresholds)
	assert.Contains(t, persistent.Describe(), "restorable")
}

func TestDescribeLiveEntry(t *testing.T) {
	t.Parallel()

	got := health.Evaluate(ptr(1_017_280), 1_000_000, health.DurabilityPersistent, health.DefaultThresholds)
	summary := got.Describe()
	assert.Contains(t, summary, "17280 more ledgers")
	assert.Contains(t, summary, "1.0 days")
	assert.Contains(t, summary, "1017280")
}

func TestStatusSeverityOrdering(t *testing.T) {
	t.Parallel()

	ordered := []health.Status{
		health.StatusHealthy,
		health.StatusUnknown,
		health.StatusWarning,
		health.StatusCritical,
		health.StatusExpired,
		health.StatusMissing,
	}
	for i := 1; i < len(ordered); i++ {
		assert.Greater(t, ordered[i].Severity(), ordered[i-1].Severity(),
			"%s should outrank %s", ordered[i], ordered[i-1])
	}
}

func TestStatusOK(t *testing.T) {
	t.Parallel()

	// Happy path and edge cases (invalid / unknown status values).
	tests := []struct {
		name   string
		status health.Status
		want   bool
	}{
		{"healthy is ok", health.StatusHealthy, true},
		{"unknown is ok", health.StatusUnknown, true},
		{"warning is not ok", health.StatusWarning, false},
		{"critical is not ok", health.StatusCritical, false},
		{"expired is not ok", health.StatusExpired, false},
		{"missing is not ok", health.StatusMissing, false},
		{"invalid status is not ok", health.Status("INVALID"), false},
		{"empty status is not ok", health.Status(""), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.status.OK())
		})
	}
}

func TestWorst(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   []health.Status
		want health.Status
	}{
		{"no statuses is healthy", nil, health.StatusHealthy},
		{"all healthy", []health.Status{health.StatusHealthy, health.StatusHealthy}, health.StatusHealthy},
		{"warning beats healthy", []health.Status{health.StatusHealthy, health.StatusWarning}, health.StatusWarning},
		{"critical beats warning", []health.Status{health.StatusWarning, health.StatusCritical}, health.StatusCritical},
		{"missing beats everything", []health.Status{health.StatusCritical, health.StatusMissing, health.StatusExpired}, health.StatusMissing},
		{"order does not matter", []health.Status{health.StatusExpired, health.StatusHealthy}, health.StatusExpired},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, health.Worst(tt.in...))
		})
	}
}

func TestTTLMarshalsAndUnmarshals(t *testing.T) {
	t.Parallel()

	liveUntil := uint32(4_050_000)
	// EstimatedTimeLeft is derived from LedgersRemaining and deliberately not
	// serialized, so it stays zero on both sides of the round trip.
	original := health.TTL{
		Present:          true,
		LiveUntilLedger:  &liveUntil,
		CurrentLedger:    4_000_000,
		LedgersRemaining: 50_000,
		Durability:       health.DurabilityTemporary,
		Status:           health.StatusWarning,
	}

	data, err := json.Marshal(original)
	require.NoError(t, err)

	var decoded health.TTL
	require.NoError(t, json.Unmarshal(data, &decoded))

	assert.Equal(t, original, decoded)
}
