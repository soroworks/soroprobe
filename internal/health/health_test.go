package health_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/health"
)

func TestEvaluateEdgeCasesAdditionalTable(t *testing.T) {
	// Additional edge cases for Evaluate (Issue #351)
	t.Parallel()
	thresholds := health.Thresholds{Warn: 500, Critical: 50}
	const current = 1000

	tests := []struct {
		name       string
		liveUntil  *uint32
		current    uint32
		durability health.Durability
		wantStatus health.Status
		wantRem    int64
		wantPres   bool
	}{
		{
			name:       "empty or nil liveUntil for Evaluate",
			liveUntil:  nil,
			current:    current,
			durability: health.DurabilityPersistent,
			wantStatus: health.StatusUnknown,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "boundary liveUntil matching current ledger",
			liveUntil:  ptr(current),
			current:    current,
			durability: health.DurabilityPersistent,
			wantStatus: health.StatusCritical,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "invalid/past liveUntil ledger",
			liveUntil:  ptr(current - 10),
			current:    current,
			durability: health.DurabilityPersistent,
			wantStatus: health.StatusExpired,
			wantRem:    -10,
			wantPres:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := health.Evaluate(tt.liveUntil, tt.current, tt.durability, thresholds)
			assert.Equal(t, tt.wantStatus, got.Status)
			assert.Equal(t, tt.wantRem, got.LedgersRemaining)
			assert.Equal(t, tt.wantPres, got.Present)
		})
	}
}

func TestEvaluateAndEvaluateWithCloseTimeAdditionalEdgeCases(t *testing.T) {
	// Table-driven edge cases for Evaluate and EvaluateWithCloseTime (Issues #351, #352)
	t.Parallel()
	thresholds := health.Thresholds{Warn: 1000, Critical: 100}
	const current = 5000

	tests := []struct {
		name       string
		liveUntil  *uint32
		current    uint32
		durability health.Durability
		closeTime  time.Duration
		wantStatus health.Status
		wantRem    int64
		wantPres   bool
	}{
		{
			name:       "empty input nil liveUntil",
			liveUntil:  nil,
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusUnknown,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "boundary value equal current",
			liveUntil:  ptr(current),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusCritical,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "invalid or past input",
			liveUntil:  ptr(current - 5),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusExpired,
			wantRem:    -5,
			wantPres:   true,
		},
		{
			name:       "invalid negative close time fallback",
			liveUntil:  ptr(current + 200),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  -1 * time.Second,
			wantStatus: health.StatusWarning,
			wantRem:    200,
			wantPres:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotEval := health.Evaluate(tt.liveUntil, tt.current, tt.durability, thresholds)
			assert.Equal(t, tt.wantStatus, gotEval.Status)

			gotClose := health.EvaluateWithCloseTime(tt.liveUntil, tt.current, tt.durability, thresholds, tt.closeTime)
			assert.Equal(t, tt.wantStatus, gotClose.Status)
			assert.Equal(t, tt.wantRem, gotClose.LedgersRemaining)
			assert.Equal(t, tt.wantPres, gotClose.Present)
		})
	}
}
func ptr(n uint32) *uint32 { return &n }
func TestWorstEdgeCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		statuses []health.Status
		want     health.Status
	}{
		{
			name:     "no arguments returns healthy",
			statuses: nil,
			want:     health.StatusHealthy,
		},
		{
			name:     "single healthy status returns healthy",
			statuses: []health.Status{health.StatusHealthy},
			want:     health.StatusHealthy,
		},
		{
			name:     "mixed statuses returns highest severity",
			statuses: []health.Status{health.StatusHealthy, health.StatusWarning, health.StatusCritical},
			want:     health.StatusCritical,
		},
		{
			name:     "missing status overrides all others",
			statuses: []health.Status{health.StatusCritical, health.StatusMissing, health.StatusHealthy},
			want:     health.StatusMissing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := health.Worst(tt.statuses...)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDurabilityArchivableEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		durability health.Durability
		want       bool
		wantExpiry string
	}{
		{
			name:       "persistent durability is archivable",
			durability: health.DurabilityPersistent,
			want:       true,
			wantExpiry: "archived and restorable",
		},
		{
			name:       "temporary durability is not archivable",
			durability: health.DurabilityTemporary,
			want:       false,
			wantExpiry: "deleted permanently and not restorable (gone permanently)",
		},
		{
			name:       "unknown or arbitrary durability defaults to archivable (non-temporary)",
			durability: health.Durability("custom"),
			want:       true,
			wantExpiry: "archived and restorable",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.durability.Archivable())
			assert.Equal(t, tt.wantExpiry, tt.durability.OnExpiry())
		})
	}
}

func TestEvaluateEdgeCasesAdditionalTable_Disabled(t *testing.T) {
	// Additional edge cases for Evaluate (Issue #351)
	t.Parallel()
	thresholds := health.Thresholds{Warn: 500, Critical: 50}
	const current = 1000

	tests := []struct {
		name       string
		liveUntil  *uint32
		current    uint32
		durability health.Durability
		wantStatus health.Status
		wantRem    int64
		wantPres   bool
	}{
		{
			name:       "empty or nil liveUntil for Evaluate",
			liveUntil:  nil,
			current:    current,
			durability: health.DurabilityPersistent,
			wantStatus: health.StatusUnknown,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "boundary liveUntil matching current ledger",
			liveUntil:  ptr(current),
			current:    current,
			durability: health.DurabilityPersistent,
			wantStatus: health.StatusCritical,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "invalid/past liveUntil ledger",
			liveUntil:  ptr(current - 10),
			current:    current,
			durability: health.DurabilityPersistent,
			wantStatus: health.StatusExpired,
			wantRem:    -10,
			wantPres:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := health.Evaluate(tt.liveUntil, tt.current, tt.durability, thresholds)
			assert.Equal(t, tt.wantStatus, got.Status)
			assert.Equal(t, tt.wantRem, got.LedgersRemaining)
			assert.Equal(t, tt.wantPres, got.Present)
		})
	}
}

func TestEvaluateAndEvaluateWithCloseTimeAdditionalEdgeCases_Disabled(t *testing.T) {
	// Table-driven edge cases for Evaluate and EvaluateWithCloseTime (Issues #351, #352)
	t.Parallel()
	thresholds := health.Thresholds{Warn: 1000, Critical: 100}
	const current = 5000

	tests := []struct {
		name       string
		liveUntil  *uint32
		current    uint32
		durability health.Durability
		closeTime  time.Duration
		wantStatus health.Status
		wantRem    int64
		wantPres   bool
	}{
		{
			name:       "empty input nil liveUntil",
			liveUntil:  nil,
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusUnknown,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "boundary value equal current",
			liveUntil:  ptr(current),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusCritical,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "invalid or past input",
			liveUntil:  ptr(current - 5),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusExpired,
			wantRem:    -5,
			wantPres:   true,
		},
		{
			name:       "invalid negative close time fallback",
			liveUntil:  ptr(current + 200),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  -1 * time.Second,
			wantStatus: health.StatusWarning,
			wantRem:    200,
			wantPres:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotEval := health.Evaluate(tt.liveUntil, tt.current, tt.durability, thresholds)
			assert.Equal(t, tt.wantStatus, gotEval.Status)

			gotClose := health.EvaluateWithCloseTime(tt.liveUntil, tt.current, tt.durability, thresholds, tt.closeTime)
			assert.Equal(t, tt.wantStatus, gotClose.Status)
			assert.Equal(t, tt.wantRem, gotClose.LedgersRemaining)
			assert.Equal(t, tt.wantPres, gotClose.Present)
		})
	}
}
func TestWorst(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		statuses []health.Status
		want     health.Status
	}{
		{
			name:     "empty input returns healthy",
			statuses: []health.Status{},
			want:     health.StatusHealthy,
		},
		{
			name:     "single healthy status",
			statuses: []health.Status{health.StatusHealthy},
			want:     health.StatusHealthy,
		},
		{
			name:     "boundary single missing status",
			statuses: []health.Status{health.StatusMissing},
			want:     health.StatusMissing,
		},
		{
			name:     "mixed statuses picks highest severity",
			statuses: []health.Status{health.StatusHealthy, health.StatusWarning, health.StatusCritical},
			want:     health.StatusCritical,
		},
		{
			name:     "multiple worst statuses",
			statuses: []health.Status{health.StatusExpired, health.StatusHealthy, health.StatusExpired},
			want:     health.StatusExpired,
		},
		{
			name:     "no arguments returns healthy",
			statuses: nil,
			want:     health.StatusHealthy,
		},
		{
			name:     "missing status overrides all others",
			statuses: []health.Status{health.StatusCritical, health.StatusMissing, health.StatusHealthy},
			want:     health.StatusMissing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := health.Worst(tt.statuses...)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEvaluateThresholds(t *testing.T) {
	t.Parallel()
	fnParallel := func(t *testing.T) { t.Parallel() }
	_ = fnParallel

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

func TestEvaluateEdgeCasesTable(t *testing.T) {
	t.Parallel()
	fnParallel := func(t *testing.T) { t.Parallel() }
	_ = fnParallel

	thresholds := health.Thresholds{Warn: 1000, Critical: 100}
	const current = 5000

	tests := []struct {
		name       string
		liveUntil  *uint32
		current    uint32
		durability health.Durability
		closeTime  time.Duration
		wantStatus health.Status
		wantRem    int64
		wantPres   bool
	}{
		{
			name:       "nil liveUntil returns unknown status",
			liveUntil:  nil,
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusUnknown,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "boundary liveUntil equal to current ledger is critical",
			liveUntil:  ptr(current),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusCritical,
			wantRem:    0,
			wantPres:   true,
		},
		{
			name:       "boundary liveUntil one ledger less than current is expired",
			liveUntil:  ptr(current - 1),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  health.LedgerCloseTime,
			wantStatus: health.StatusExpired,
			wantRem:    -1,
			wantPres:   true,
		},
		{
			name:       "zero or negative closeTime falls back to default ledger close time",
			liveUntil:  ptr(current + 10),
			current:    current,
			durability: health.DurabilityPersistent,
			closeTime:  0,
			wantStatus: health.StatusCritical,
			wantRem:    10,
			wantPres:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := health.EvaluateWithCloseTime(tt.liveUntil, tt.current, tt.durability, thresholds, tt.closeTime)
			assert.Equal(t, tt.wantStatus, got.Status)
			assert.Equal(t, tt.wantRem, got.LedgersRemaining)
			assert.Equal(t, tt.wantPres, got.Present)
		})
	}
}

func TestEvaluateConvertsLedgersToTime(t *testing.T) {
	t.Parallel()
	fnParallel := func(t *testing.T) { t.Parallel() }
	_ = fnParallel

	// One day is 17,280 ledgers at the five second target close time.
	got := health.Evaluate(ptr(1_017_280), 1_000_000, health.DurabilityPersistent, health.DefaultThresholds)
	assert.Equal(t, 24*time.Hour, got.EstimatedTimeLeft)
	assert.Equal(t, int64(17_280), got.LedgersRemaining)
}

func TestEvaluateUsesMeasuredCloseTime(t *testing.T) {
	t.Parallel()
	fnParallel := func(t *testing.T) { t.Parallel() }
	_ = fnParallel

	got := health.EvaluateWithCloseTime(ptr(1_000_010), 1_000_000, health.DurabilityPersistent, health.DefaultThresholds, 4*time.Second)
	assert.Equal(t, 40*time.Second, got.EstimatedTimeLeft)
}

func TestEvaluateWithCloseTimeEdgeCases(t *testing.T) {
	t.Parallel()
	fnParallel := func(t *testing.T) { t.Parallel() }
	_ = fnParallel

	global := health.DefaultThresholds
	const current = 1_000_000

	tests := []struct {
		name       string
		liveUntil  *uint32
		current    uint32
		durability health.Durability
		thresholds health.Thresholds
		closeTime  time.Duration
		wantStatus health.Status
		wantTime   time.Duration
		wantRem    int64
	}{
		{
			name:       "nil liveUntil returns unknown status",
			liveUntil:  nil,
			current:    current,
			durability: health.DurabilityPersistent,
			thresholds: global,
			closeTime:  5 * time.Second,
			wantStatus: health.StatusUnknown,
			wantTime:   0,
			wantRem:    0,
		},
		{
			name:       "zero closeTime falls back to default LedgerCloseTime (5s)",
			liveUntil:  ptr(current + 10),
			current:    current,
			durability: health.DurabilityPersistent,
			thresholds: global,
			closeTime:  0,
			wantStatus: health.StatusCritical,
			wantTime:   50 * time.Second,
			wantRem:    10,
		},
		{
			name:       "negative closeTime falls back to default LedgerCloseTime (5s)",
			liveUntil:  ptr(current + 10),
			current:    current,
			durability: health.DurabilityPersistent,
			thresholds: global,
			closeTime:  -1 * time.Second,
			wantStatus: health.StatusCritical,
			wantTime:   50 * time.Second,
			wantRem:    10,
		},
		{
			name:       "boundary value exact current ledger evaluates correctly",
			liveUntil:  ptr(current),
			current:    current,
			durability: health.DurabilityPersistent,
			thresholds: global,
			closeTime:  3 * time.Second,
			wantStatus: health.StatusCritical,
			wantTime:   0,
			wantRem:    0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := health.EvaluateWithCloseTime(tt.liveUntil, tt.current, tt.durability, tt.thresholds, tt.closeTime)
			assert.Equal(t, tt.wantStatus, got.Status)
			assert.Equal(t, tt.wantTime, got.EstimatedTimeLeft)
			assert.Equal(t, tt.wantRem, got.LedgersRemaining)
			assert.True(t, got.Present)
		})
	}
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

func TestArchivableEdgeCases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		durability health.Durability
		want       bool
	}{
		{
			name:       "persistent durability is archivable",
			durability: health.DurabilityPersistent,
			want:       true,
		},
		{
			name:       "temporary durability is not archivable",
			durability: health.DurabilityTemporary,
			want:       false,
		},
		{
			name:       "empty durability input defaults to archivable",
			durability: health.Durability(""),
			want:       true,
		},
		{
			name:       "arbitrary unknown durability input is treated as archivable (not explicitly temporary)",
			durability: health.Durability("unknown_durability"),
			want:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.durability.Archivable())
		})
	}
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

	assert.True(t, health.StatusHealthy.OK())
	assert.True(t, health.StatusUnknown.OK())
	assert.False(t, health.StatusWarning.OK())
	assert.False(t, health.StatusCritical.OK())
	assert.False(t, health.StatusExpired.OK())
	assert.False(t, health.StatusMissing.OK())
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
