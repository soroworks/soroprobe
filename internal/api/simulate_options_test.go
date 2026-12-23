package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/xdr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/probe"
	"github.com/soroworks/soroprobe/internal/stellar/stellartest"
)

func TestSimulateEndpointForwardsSource(t *testing.T) {
	t.Parallel()

	kp := keypair.MustRandom()
	var id xdr.AccountId
	require.NoError(t, id.SetAddress(kp.Address()))
	fake := stellartest.NewFake(t)
	fake.StoreAccount(t, xdr.AccountEntry{AccountId: id, Balance: 1e9, SeqNum: 4242, Thresholds: xdr.Thresholds{1, 0, 0, 0}})
	h := newServer(t, fake)

	var result probe.SimulateResult
	rec := do(t, h, http.MethodPost, "/v1/simulate",
		`{"contract_id":"`+stellartest.SACContract+`","function":"decimals","source":"`+kp.Address()+`"}`, &result)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, kp.Address(), result.Source)

	require.Len(t, fake.SimulateRequests, 1)
	var env xdr.TransactionEnvelope
	require.NoError(t, xdr.SafeUnmarshalBase64(fake.SimulateRequests[0].Transaction, &env))
	assert.Equal(t, kp.Address(), env.SourceAccount().ToAccountId().Address(), "the call is simulated as the given account")
	assert.Equal(t, int64(4243), env.SeqNum())
}

func TestSimulateEndpointForwardsDecimals(t *testing.T) {
	t.Parallel()

	h := newServer(t, stellartest.NewFake(t))
	var result probe.SimulateResult
	rec := do(t, h, http.MethodPost, "/v1/simulate",
		`{"contract_id":"`+stellartest.SACContract+`","function":"decimals","decimals":2}`, &result)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.NotNil(t, result.ReturnValueFormatted)
	assert.Equal(t, "0.07", *result.ReturnValueFormatted)

	// Without it nothing is formatted.
	result = probe.SimulateResult{}
	do(t, h, http.MethodPost, "/v1/simulate", `{"contract_id":"`+stellartest.SACContract+`","function":"decimals"}`, &result)
	assert.Nil(t, result.ReturnValueFormatted)
}

func TestSimulateEndpointAcceptsDocumentedHeadroomAndTrace(t *testing.T) {
	t.Parallel()

	// openapi.json documented both fields, but the handler rejected them as
	// unknown; they must be accepted.
	h := newServer(t, stellartest.NewFake(t))
	rec := do(t, h, http.MethodPost, "/v1/simulate",
		`{"contract_id":"`+stellartest.SACContract+`","function":"decimals","headroom_percent":50,"trace":true}`, nil)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestSimulateEndpointRejectsBadOptions(t *testing.T) {
	t.Parallel()

	missing := keypair.MustRandom().Address()
	cases := map[string]string{
		`"source":"GNOTANACCOUNT"`:                       `source must be an account address (G...), got "GNOTANACCOUNT"`,
		`"source":"` + stellartest.SACContract + `"`:     "source must be an account address",
		`"source":"` + keypair.MustRandom().Seed() + `"`: "secret key",
		`"source":"` + missing + `"`:                     "does not exist on this network",
		`"decimals":-1`:                                  "decimals must be between 0 and 77, got -1",
		`"decimals":1000000`:                             "decimals must be between 0 and 77, got 1000000",
		`"headroom_percent":150`:                         "headroom_percent must be between 0 and 100",
		`"headroom_percent":-1`:                          "headroom_percent must be between 0 and 100",
	}
	for field, want := range cases {
		var body struct {
			Error string `json:"error"`
		}
		rec := do(t, newServer(t, stellartest.NewFake(t)), http.MethodPost, "/v1/simulate",
			fmt.Sprintf(`{"contract_id":%q,"function":"decimals",%s}`, stellartest.SACContract, field), &body)
		assert.Equal(t, http.StatusBadRequest, rec.Code, field)
		assert.Contains(t, body.Error, want, field)
	}
}
