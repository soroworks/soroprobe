package probe_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/health"
	"github.com/soroworks/soroprobe/internal/probe"
	"github.com/soroworks/soroprobe/internal/stellar/stellartest"
)

func TestSimulateBatch(t *testing.T) {
	t.Parallel()

	fake := stellartest.NewFake(t)
	p := newProber(t, fake, health.DefaultThresholds)

	result, err := p.SimulateBatch(context.Background(), probe.SimulateBatchRequest{
		Calls: []probe.NamedSimulation{
			{
				Name: "native",
				SimulateRequest: probe.SimulateRequest{
					ContractID: stellartest.SACContract,
					Function:   "decimals",
				},
			},
			{
				SimulateRequest: probe.SimulateRequest{
					ContractID: stellartest.WasmContract,
					Function:   "decimals",
				},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, result.Items, 2)

	assert.Equal(t, "native", result.Items[0].Name)
	require.NotNil(t, result.Items[0].Result)
	assert.True(t, result.Items[0].Result.Success)

	assert.Equal(t, stellartest.WasmContract, result.Items[1].Name, "an unnamed call defaults to its contract ID")
	require.NotNil(t, result.Items[1].Result)
	assert.True(t, result.Items[1].Result.Success)
	assert.Len(t, fake.SimulateRequests, 2)
}

func TestSimulateBatchRejectsEmptyRequest(t *testing.T) {
	t.Parallel()

	p := newProber(t, stellartest.NewFake(t), health.DefaultThresholds)
	result, err := p.SimulateBatch(context.Background(), probe.SimulateBatchRequest{})
	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "at least one call")
}
