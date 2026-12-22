package api_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/xdr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/probe"
	"github.com/soroworks/soroprobe/internal/stellar"
	"github.com/soroworks/soroprobe/internal/stellar/stellartest"
)

func checksByName(r probe.CheckResult) map[string]probe.Check {
	out := map[string]probe.Check{}
	for _, c := range r.Checks {
		out[c.Name] = c
	}
	return out
}

// storeInstructionLimit gives the fake a per-transaction instruction limit,
// which is enough for the headroom check to have something to compare with.
func storeInstructionLimit(t *testing.T, fake *stellartest.Fake, txInstructions int64) {
	t.Helper()
	id := xdr.ConfigSettingIdConfigSettingContractComputeV0
	fake.StoreEntry(t, stellar.SettingKey(id), xdr.LedgerEntryData{
		Type: xdr.LedgerEntryTypeConfigSetting,
		ConfigSetting: &xdr.ConfigSettingEntry{
			ConfigSettingId: id,
			ContractCompute: &xdr.ConfigSettingContractComputeV0{
				LedgerMaxInstructions: 500_000_000, TxMaxInstructions: xdr.Int64(txInstructions), TxMemoryLimit: 41_943_040,
			},
		},
	})
}

func TestCheckEndpointHeadroom(t *testing.T) {
	t.Parallel()

	fake := stellartest.NewFake(t)
	storeInstructionLimit(t, fake, 100_000_000)
	h := newServer(t, fake)

	var result probe.CheckResult
	rec := do(t, h, http.MethodGet, "/v1/check/"+stellartest.SACContract+"?fn=decimals&headroom=0.05", "", &result)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	headroom, ok := checksByName(result)["headroom"]
	require.True(t, ok, "no headroom check in %+v", result.Checks)
	// The decimals call uses about 0.1% of the 100M instruction limit: over a
	// 0.05% threshold, well within the 80% default.
	assert.Equal(t, probe.OutcomeWarn, headroom.Outcome, headroom.Detail)
	require.NotNil(t, result.Simulate)
	require.NotNil(t, result.Simulate.Usage)
	assert.InDelta(t, 0.05, result.Simulate.Usage.HeadroomPercent, 1e-9)

	// Without the parameter the default threshold applies and the call passes.
	result = probe.CheckResult{}
	rec = do(t, h, http.MethodGet, "/v1/check/"+stellartest.SACContract+"?fn=decimals", "", &result)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, probe.OutcomePass, checksByName(result)["headroom"].Outcome)
}

func TestCheckEndpointRentPayer(t *testing.T) {
	t.Parallel()

	payer := keypair.MustRandom().Address()
	id, err := xdr.AddressToAccountId(payer)
	require.NoError(t, err)
	fake := stellartest.NewFake(t)
	fake.StoreAccount(t, xdr.AccountEntry{AccountId: id, Balance: 1e9})
	h := newServer(t, fake)

	var result probe.CheckResult
	rec := do(t, h, http.MethodGet, "/v1/check/"+stellartest.WasmContract+"?rent_payer="+payer+"&extend_ledgers=1000", "", &result)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	c, ok := checksByName(result)["rent_payer"]
	require.True(t, ok, "no rent_payer check in %+v", result.Checks)
	assert.Contains(t, c.Detail, payer)

	result = probe.CheckResult{}
	do(t, h, http.MethodGet, "/v1/check/"+stellartest.WasmContract, "", &result)
	_, ok = checksByName(result)["rent_payer"]
	assert.False(t, ok, "rent_payer check ran without the parameter")
}

func TestCheckEndpointUpgradeability(t *testing.T) {
	t.Parallel()

	h := newServer(t, stellartest.NewFake(t))
	hasUpgradeability := func(target string) bool {
		var result probe.CheckResult
		rec := do(t, h, http.MethodGet, target, "", &result)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		for _, c := range result.Checks {
			if strings.HasPrefix(c.Name, "upgradeability") {
				return true
			}
		}
		return false
	}
	base := "/v1/check/" + stellartest.WasmContract
	assert.True(t, hasUpgradeability(base+"?upgradeability=true"))
	assert.True(t, hasUpgradeability(base+"?upgradeability=1"))
	assert.False(t, hasUpgradeability(base+"?upgradeability=false"))
	assert.False(t, hasUpgradeability(base))
}

func TestCheckEndpointRejectsBadOptionValues(t *testing.T) {
	t.Parallel()

	payer := keypair.MustRandom().Address()
	cases := []struct {
		query string
		want  string
	}{
		{"headroom=abc", "headroom"},
		{"headroom=0", "headroom"},
		{"headroom=-5", "headroom"},
		{"headroom=101", "headroom"},
		{"headroom=NaN", "headroom"},
		{"rent_payer=GNOTANACCOUNT", "rent_payer"},
		{"rent_payer=" + stellartest.WasmContract, "rent_payer"},
		{"extend_ledgers=1000", "needs rent_payer"},
		{"rent_payer=" + payer + "&extend_ledgers=0", "extend_ledgers"},
		{"rent_payer=" + payer + "&extend_ledgers=-1", "extend_ledgers"},
		{"rent_payer=" + payer + "&extend_ledgers=5e9", "extend_ledgers"},
		{"upgradeability=yes", "upgradeability"},
	}
	for _, tc := range cases {
		query, want := tc.query, tc.want
		var body struct {
			Error string `json:"error"`
		}
		// A fresh server per case keeps the per-client rate limit out of the way.
		h := newServer(t, stellartest.NewFake(t))
		rec := do(t, h, http.MethodGet, "/v1/check/"+stellartest.WasmContract+"?"+query, "", &body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
		assert.Contains(t, body.Error, want, query)
	}
	// The value is quoted back so the caller can see which one was wrong.
	var body struct {
		Error string `json:"error"`
	}
	do(t, newServer(t, stellartest.NewFake(t)), http.MethodGet, "/v1/check/"+stellartest.WasmContract+"?headroom="+url.QueryEscape("80%"), "", &body)
	assert.Contains(t, body.Error, `"80%"`)
}
