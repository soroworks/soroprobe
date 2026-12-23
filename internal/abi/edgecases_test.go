package abi_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/abi"
)

func TestSignatureEdgeCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		fn   abi.Function
		want string
	}{
		{"no inputs or outputs", abi.Function{Name: "ping"}, "fn ping()"},
		{"empty name", abi.Function{}, "fn ()"},
		{"only first output is shown", abi.Function{Name: "pair", Outputs: []abi.Type{scalar("u32", "u32"), scalar("bool", "bool")}}, "fn pair() -> u32"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.fn.Signature())
		})
	}
}

func TestCompatEdgeCases(t *testing.T) {
	t.Parallel()
	empty := &abi.Interface{}
	one := &abi.Interface{Functions: []abi.Function{{Name: "ping"}}}

	tests := []struct {
		name         string
		old, new     *abi.Interface
		wantSubjects []string
		wantBreaking bool
	}{
		{"both empty", empty, empty, nil, false},
		{"function added to empty interface", empty, one, []string{"fn ping"}, false},
		{"all functions removed", one, empty, []string{"fn ping"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			changes := abi.Compat(tt.old, tt.new)
			var subjects []string
			for _, c := range changes {
				subjects = append(subjects, c.Subject)
				assert.Equal(t, tt.wantBreaking, c.Breaking)
			}
			assert.Equal(t, tt.wantSubjects, subjects)
		})
	}
}

func TestParamJSONRoundTrip(t *testing.T) {
	t.Parallel()
	want := abi.Param{
		Name: "values",
		Type: abi.Type{Kind: "vec", Display: "Vec<u32>", Element: &abi.Type{Kind: "u32", Display: "u32"}},
	}

	data, err := json.Marshal(want)
	require.NoError(t, err)

	var got abi.Param
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, want, got)
}
