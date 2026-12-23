package config_test

import (
	"fmt"

	"github.com/soroworks/soroprobe/internal/config"
)

// ExampleParseLogLevel shows how ParseLogLevel names map to slog levels,
// including the empty-name default and the error for an unknown level.
func ExampleParseLogLevel() {
	for _, name := range []string{"", "debug", "WARN", "trace"} {
		level, err := config.ParseLogLevel(name)
		if err != nil {
			fmt.Println("error:", err)
			continue
		}
		fmt.Printf("%q -> %s\n", name, level)
	}
	// Output:
	// "" -> INFO
	// "debug" -> DEBUG
	// "WARN" -> WARN
	// error: unknown log level "trace" (want debug, info, warn or error)
}
