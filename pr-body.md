## Summary

This PR adds the edge-case test coverage, unit test coverage and godoc examples requested across four issues.

- **#269** — Added `TestHandlerEdgeCases`, a table-driven test for `Server.Handler` in `internal/api/api_test.go`. It covers empty request bodies for `/v1/simulate` and `/v1/checks`, empty `contract_id`/`function` values, and an `/v1/inspect/` request with no contract ID. It asserts the 400 and 404 responses and the JSON error body.
- **#318** — Added `TestUnresolvedErrorUnwrap` in `internal/probe/unresolved_test.go`. It checks that `(*unresolvedError).Unwrap` returns the wrapped error, for both a matching and a non-matching target via `errors.Is`, and that wrapping with `unresolved(...)` keeps the formatted message.
- **#320** — Added `ExampleNetworkName` in `internal/abi/sorovault_test.go` with an `// Output:` comment. It shows the `testnet` and `public` labels and the pass-through behavior for an unrecognized passphrase.
- **322** (refers to issue #322) — Added `ExampleNewSoroVault` in `internal/abi/sorovault_test.go` with an `// Output:` comment. It shows a valid base URL returning a usable source and a malformed URL returning the expected error.

## Changed files

- `internal/api/api_test.go` — add `TestHandlerEdgeCases` table-driven test.
- `internal/probe/unresolved_test.go` — new test file for `unresolvedError.Unwrap`.
- `internal/abi/sorovault_test.go` — add `ExampleNetworkName` and `ExampleNewSoroVault`.

## Validation

- `gofmt` produced no changes on the touched packages.
- `go vet ./internal/api ./internal/abi ./internal/probe` passed.
- `go test` passed for the new tests and examples, and the affected packages pass without network access.

## Closes

Closes #269
Closes #318
Closes #320
Closes #322
