package api

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSimulateBodyMatchesOpenAPI pins the POST /v1/simulate body to its
// schema. The handler rejects unknown fields, so a documented field the body
// lacks is a 400 for a caller following the spec, and an accepted field the
// spec lacks is invisible to one.
func TestSimulateBodyMatchesOpenAPI(t *testing.T) {
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	require.NoError(t, json.Unmarshal(openAPISpec, &doc))
	var documented []string
	for name := range doc.Components.Schemas["SimulateRequest"].Properties {
		documented = append(documented, name)
	}

	var accepted []string
	typ := reflect.TypeOf(simulateBody{})
	for i := range typ.NumField() {
		accepted = append(accepted, strings.Split(typ.Field(i).Tag.Get("json"), ",")[0])
	}
	sort.Strings(documented)
	sort.Strings(accepted)
	assert.Equal(t, accepted, documented)
}
