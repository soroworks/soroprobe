package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/probe"
	"github.com/soroworks/soroprobe/internal/stellar/stellartest"
)

func TestCheckQuietRejectsContradictoryFlags(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		jsonOut    bool
		format     string
		reportPath string
		wantErr    string
	}{
		{"quiet with the default text format is fine", false, "text", "", ""},
		{"quiet with json is contradictory", true, "text", "", "--json"},
		{"quiet with --format json is contradictory", false, "json", "", "--format json"},
		{"quiet with --format markdown is contradictory", false, "markdown", "", "--format markdown"},
		{"quiet with report is contradictory", false, "text", "out.json", "--report"},
		{"--json is rejected even when --format names text", true, "text", "", "--json"},
		{"--json is rejected alongside --format markdown", true, "markdown", "", "--json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := checkQuietConflicts(true, tt.jsonOut, tt.format, tt.reportPath)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestCheckQuietConflictsIgnoresNonQuietRuns(t *testing.T) {
	t.Parallel()

	assert.NoError(t, checkQuietConflicts(false, true, "text", "out.json"))
	assert.NoError(t, checkQuietConflicts(false, false, "json", ""))
	assert.NoError(t, checkQuietConflicts(false, false, "markdown", ""))
}

func TestQuietSuppressesTheSingleCheckReport(t *testing.T) {
	t.Parallel()

	result := &probe.CheckResult{ContractID: "CDLZ", OK: false, Checks: []probe.Check{
		{Name: "code_ttl", Outcome: probe.OutcomeFail, Detail: "expired"},
	}}

	cmd, _ := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)

	require.NoError(t, emitSingleCheckOutput(cmd, result, true, "text"))
	assert.Empty(t, out.String(), "--quiet must print no report at all")
}

func TestSingleCheckOutputPrintsWhenNotQuiet(t *testing.T) {
	t.Parallel()

	result := &probe.CheckResult{ContractID: "CDLZ", OK: true, Checks: []probe.Check{
		{Name: "deployed", Outcome: probe.OutcomePass, Detail: "found"},
	}}

	cmd, _ := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)

	require.NoError(t, emitSingleCheckOutput(cmd, result, false, "text"))
	assert.Contains(t, out.String(), "CDLZ")
}

func TestQuietCanBeSetOnTheCheckCommand(t *testing.T) {
	cmd, _ := newRootCmd()
	sub, rest, err := cmd.Find([]string{"check"})
	require.NoError(t, err)
	require.NoError(t, sub.ParseFlags(rest))

	flag := sub.Flags().Lookup("quiet")
	require.NotNil(t, flag, "check must accept --quiet")
	assert.Equal(t, "q", flag.Shorthand)

	// The contradictory pairs must fail before any network call.
	for _, args := range [][]string{
		{"check", "CDLZ", "--quiet", "--json"},
		{"check", "CDLZ", "--quiet", "--report", "out.json"},
		{"check", "--file", "-", "--quiet", "--json"},
		{"check", "CDLZ", "--quiet", "--format", "json"},
		{"check", "CDLZ", "--quiet", "--format", "markdown"},
		{"check", "--file", "-", "--quiet", "--format", "json"},
		{"check", "--from-soroforge", "http://localhost:1", "--quiet", "--format", "markdown"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			err := runWith(t, args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "--quiet")
		})
	}
}

func TestQuietWithTheTextFormatStillRuns(t *testing.T) {
	fake := stellartest.NewFake(t)

	out, err := runWithFake(t, fake, "check", stellartest.SACContract, "--quiet", "--format", "text")
	require.NoError(t, err)
	assert.Empty(t, out, "--quiet still suppresses the text report")
}
