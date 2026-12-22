package scval_test

import (
	"fmt"

	"github.com/soroworks/soroprobe/internal/scval"
)

// ExampleNewRegistry builds the default registry and round-trips a value
// through Encode and Decode.
func ExampleNewRegistry() {
	reg := scval.NewRegistry()
	val, err := reg.Encode("u32:42")
	if err != nil {
		panic(err)
	}
	decoded, err := reg.Decode(val)
	if err != nil {
		panic(err)
	}
	fmt.Println(decoded)
	// Output: 42
}
