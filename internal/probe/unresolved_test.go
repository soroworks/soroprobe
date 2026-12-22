package probe

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestUnresolvedErrorUnwrap(t *testing.T) {
	t.Parallel()

	cause := errors.New("no storage entry")
	tests := []struct {
		name   string
		target error
		want   bool
	}{
		{name: "matching wrapped error", target: cause, want: true},
		{name: "different error", target: errors.New("unrelated"), want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := &unresolvedError{cause}
			assert.Equal(t, tt.want, errors.Is(err, tt.target))

			formatted := unresolved("could not read %s: %w", "Admin", cause)
			assert.Equal(t, tt.want, errors.Is(formatted, tt.target))
			assert.Equal(t, "could not read Admin: no storage entry", fmt.Sprint(formatted))
		})
	}
}
