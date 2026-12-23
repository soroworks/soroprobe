package probe

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHeadroomStepSkipsWithEmptyResourceList guards against a panic: a
// SimulateResult with a non-nil Usage but no Warning and no Resources (for
// example one decoded from a saved `simulate --json` report, where the
// network limits contained none of the measured settings) used to make
// headroomStep index u.Resources[0] on an empty slice.
func TestHeadroomStepSkipsWithEmptyResourceList(t *testing.T) {
	step := &headroomStep{}
	sim := &SimulateResult{
		Success: true,
		Usage:   &UsageReport{Resources: nil},
	}

	checks, err := step.Run(context.Background(), CheckRequest{}, nil, sim)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, "headroom", checks[0].Name)
	assert.Equal(t, OutcomeSkip, checks[0].Outcome)
}
