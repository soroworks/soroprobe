package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/soroworks/soroprobe/internal/abi"
	"github.com/soroworks/soroprobe/internal/api"
	"github.com/soroworks/soroprobe/internal/config"
	"github.com/soroworks/soroprobe/internal/health"
	"github.com/soroworks/soroprobe/internal/probe"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = ""

const argHelp = `Arguments use a "type:value" form. Supported types:

  bool:true          void                 null
  u32:5              i32:-5               u64:100        i64:-100
  u128:10000000      i128:-10000000       u256:...       i256:...
  timepoint:1700000000                    duration:3600
  sym:transfer       str:"hello world"    bytes:deadbeef
  addr:GABC...       addr:CDEF...
  'vec:["u32:1","u32:2"]'                 'map:[["sym:a","u32:1"]]'

Collections are JSON; each string element is itself an argument spec, and a
JSON number, true, false or null is a bare literal. Write map keys in
ascending order: Soroban rejects an unsorted map.

A token amount can be written as a decimal with the token's decimal count
after an "@": i128:10.5@7 is 10.5 tokens of a 7-decimal token, encoded as
105000000. The conversion is exact, and an amount with more fractional digits
than the token has decimals is rejected rather than rounded.

A bare value with no prefix is inferred: "true" and "false" become bool, "void"
and "null" become void, a valid G... or C... address becomes an address, a run
of digits becomes i128, and anything else becomes a symbol if it fits Soroban's
symbol rules or a string otherwise.

Prefer explicit prefixes. A contract expecting u32 will fail confusingly if it
is handed an inferred i128.`

func newSimulateCmd(opts *options) *cobra.Command {
	var reportPath string
	var file string
	var baselinePath string
	var maxIncrease string
	var repeat int
	var maxSpread string
	var source string
	var headroom float64
	var decimals int
	var compareWith string
	var trace bool
	var envelope, envelopeFile string

	cmd := &cobra.Command{
		Use:   "simulate <contract-id> <function> [args...] | simulate --envelope <base64> | simulate --file <calls.json>",
		Short: "Simulate a contract invocation and report its result and cost",
		Long: `Build a contract invocation, simulate it against the network, and report
whether it would succeed, what it would return, and what it would cost.

Nothing is submitted and no signing takes place.

--envelope and --envelope-file simulate a prebuilt base64 XDR transaction
envelope as given, decoding the invocation and any sub-invocations with the
target contract's interface when available.

--file reads named calls from a JSON or YAML file ("-" for stdin). Each call
contains name, contract_id, function and optional args. Calls run sequentially
and individual errors do not stop later calls.

--baseline compares the cost against a saved report — a previous --json
output — and prints each figure with its change in absolute and percentage
terms. The baseline must be for the same contract and function; a report for
a different call is rejected rather than compared.

--max-increase sets the largest increase in any cost figure that is
tolerated, as a percentage ("10%"). When a figure grows by more than that,
the command exits 1.

--repeat runs the same simulation N times and reports the spread between the
runs, so a noisy estimate is told apart from a stable one. --max-spread sets
the largest spread, as a percentage of the minimum, that is tolerated before
the run is flagged as noisy and the command exits 1. When --baseline is also
given, the comparison uses the maximum of the repeated runs, so a flaky
estimate cannot make a cost check pass by luck.

--compare <contract2> simulates the same call on a second contract and prints
the footprint entries only one of them touches, entries that moved between
read-only and read-write, and the change in each resource. Entries of the
called contract itself line up as "self". With --json only the comparison is
printed, sorted and stable for CI. "soroprobe diff" compares two saved reports.

--trace prints the cross-contract call tree from the simulation's diagnostic
events: each call's contract, function, arguments (named from the contract's
interface where it can be read) and return value, with an error at the frame
that raised it.

--envelope (or --envelope-file, "-" for stdin) simulates a prebuilt base64
transaction envelope exactly as a wallet or dApp built it, instead of
building one. It must hold a single InvokeHostFunction operation.

` + argHelp,
		Args: func(cmd *cobra.Command, args []string) error {
			if repeat < 1 {
				return fmt.Errorf("--repeat must be at least 1, got %d", repeat)
			}
			if decimals < 0 {
				return fmt.Errorf("--decimals must be non-negative, got %d", decimals)
			}
			if err := validateHeadroom(headroom); err != nil {
				return err
			}
			if envelope != "" || envelopeFile != "" {
				if envelope != "" && envelopeFile != "" {
					return fmt.Errorf("give --envelope or --envelope-file, not both")
				}
				if len(args) > 0 || file != "" {
					return fmt.Errorf("an envelope already names its call, so give no contract, function or --file with it")
				}
				if baselinePath != "" || maxIncrease != "" || repeat > 1 || maxSpread != "" || compareWith != "" {
					return fmt.Errorf("--envelope cannot be combined with --baseline, --max-increase, --repeat, --max-spread or --compare")
				}
				for _, name := range []string{"source", "headroom", "decimals"} {
					if cmd.Flags().Changed(name) {
						return fmt.Errorf("--%s has no effect on an envelope simulation, so it cannot be combined with --envelope or --envelope-file", name)
					}
				}
				return nil
			}
			if file != "" {
				if len(args) > 0 {
					return fmt.Errorf("give a contract call or --file, not both")
				}
				if baselinePath != "" {
					return fmt.Errorf("--baseline compares one call, so it cannot be used with --file")
				}
				if maxIncrease != "" {
					return fmt.Errorf("--max-increase compares one call, so it cannot be used with --file")
				}
				if repeat > 1 {
					return fmt.Errorf("--repeat simulates one call, so it cannot be used with --file")
				}
				if maxSpread != "" {
					return fmt.Errorf("--max-spread judges repeated runs, so it cannot be used with --file")
				}
				return nil
			}
			return cobra.MinimumNArgs(2)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			report, err := openReport(reportPath)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, report.close()) }()

			if file != "" {
				return runSimulateFile(cmd, opts, file, report)
			}
			if envelope != "" || envelopeFile != "" {
				return runSimulateEnvelope(cmd, opts, envelope, envelopeFile, trace, report)
			}

			baseline, err := readBaseline(baselinePath)
			if err != nil {
				return err
			}
			threshold, err := parseMaxIncrease(maxIncrease, baseline != nil)
			if err != nil {
				return err
			}
			spread, err := parseMaxSpread(maxSpread, repeat)
			if err != nil {
				return err
			}

			p, cleanup, err := opts.prober()
			if err != nil {
				return err
			}
			defer cleanup()

			var decimalsPtr *int
			if cmd.Flags().Changed("decimals") {
				decimalsPtr = &decimals
			}

			result, err := p.Simulate(cmd.Context(), probe.SimulateRequest{
				ContractID:         args[0],
				Function:           args[1],
				Args:               args[2:],
				Baseline:           baseline,
				MaxIncreasePercent: threshold,
				Repeat:             repeat,
				MaxSpreadPercent:   spread,
				Source:             source,
				HeadroomPercent:    headroom,
				Decimals:           decimalsPtr,
				Trace:              trace,
			})
			if err != nil {
				return err
			}

			if compareWith != "" {
				other, err := p.Simulate(cmd.Context(), probe.SimulateRequest{
					ContractID: compareWith,
					Function:   args[1],
					Args:       args[2:],
				})
				if err != nil {
					return err
				}
				diff, err := probe.CompareSimulations(args[0], result, compareWith, other)
				if err != nil {
					return err
				}
				if opts.jsonOut {
					return writeJSON(cmd.OutOrStdout(), diff)
				}
				return renderDiff(cmd.OutOrStdout(), diff)
			}

			if err := report.write(result); err != nil {
				return err
			}

			if opts.jsonOut {
				err = writeJSON(cmd.OutOrStdout(), result)
			} else {
				err = renderSimulate(cmd.OutOrStdout(), result)
			}
			if err != nil {
				return err
			}

			// The report is written before the verdict, so a run that trips
			// the threshold still leaves its numbers behind.
			if result.Comparison != nil && result.Comparison.Exceeded {
				return &checkFailedError{msg: fmt.Sprintf(
					"the cost grew by more than %s", formatPercent(*result.Comparison.MaxIncreasePercent))}
			}
			// A noisy estimate is a failed measurement, not a failed call:
			// its own exit keeps it apart from a check failure.
			if result.Spread != nil && result.Spread.Noisy {
				return &checkFailedError{msg: fmt.Sprintf(
					"the cost varied by more than %s across %d runs",
					formatPercent(*result.Spread.MaxSpreadPercent), result.Spread.Runs)}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&reportPath, "report", "", "write the JSON result to this file while printing text as usual")
	cmd.Flags().StringVarP(&file, "file", "f", "", `run calls listed in a JSON or YAML file ("-" for stdin)`)
	cmd.Flags().StringVar(&baselinePath, "baseline", "", "compare the cost against a saved simulation report (a previous --json output)")
	cmd.Flags().StringVar(&maxIncrease, "max-increase", "", `fail when a cost figure grows by more than this percentage (e.g. "10%")`)
	cmd.Flags().IntVar(&repeat, "repeat", 1, "simulate the call this many times and report the spread between runs")
	cmd.Flags().StringVar(&maxSpread, "max-spread", "", `fail when the spread across repeated runs exceeds this percentage of the minimum (e.g. "5%")`)
	cmd.Flags().StringVar(&source, "source", "", "simulate as this existing account (G...); its sequence and authorizations are used. Never a secret key")
	cmd.Flags().Float64Var(&headroom, "headroom", probe.DefaultHeadroomPercent, "warn when a resource uses more than this percentage of the network limit")
	cmd.Flags().IntVar(&decimals, "decimals", 0, "format integer return values as a token amount with this decimal count")
	cmd.Flags().StringVar(&compareWith, "compare", "", "simulate the same call on this second contract and compare footprints and resources")
	cmd.Flags().BoolVar(&trace, "trace", false, "print the cross-contract call tree")
	cmd.Flags().StringVar(&envelope, "envelope", "", "simulate this prebuilt base64 transaction envelope as given")
	cmd.Flags().StringVar(&envelopeFile, "envelope-file", "", `read the envelope to simulate from a file ("-" for stdin)`)
	return cmd
}

// readBaseline reads a saved simulation report to compare a cost against.
//
// The file is a previous --json output, so it holds more fields than the
// baseline needs; the rest are ignored rather than rejected, because the
// report is a document SoroProbe wrote and not a form the user fills in.
func readBaseline(path string) (*probe.Baseline, error) {
	if path == "" {
		return nil, nil
	}

	raw, err := os.ReadFile(path) //nolint:gosec // --baseline is an operator-supplied path; reading it is the feature.
	if err != nil {
		return nil, fmt.Errorf("read baseline %s: %w", path, err)
	}

	var baseline probe.Baseline
	if err := json.Unmarshal(raw, &baseline); err != nil {
		return nil, fmt.Errorf("parse baseline %s: %w", path, err)
	}
	return &baseline, nil
}

// parseMaxIncrease parses the --max-increase threshold.
//
// The percentage sign is optional, so "10" and "10%" mean the same thing, and
// the threshold is only meaningful alongside a baseline.
func parseMaxIncrease(s string, hasBaseline bool) (*float64, error) {
	if s == "" {
		return nil, nil
	}
	if !hasBaseline {
		return nil, fmt.Errorf("--max-increase needs --baseline, which is what it compares against")
	}

	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return nil, fmt.Errorf("expected a percentage, got %q", s)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("expected a finite percentage, got %q", s)
	}
	if value < 0 {
		return nil, fmt.Errorf("a percentage cannot be negative, got %q", s)
	}
	return &value, nil
}

// formatPercent renders a percentage threshold.
func formatPercent(v float64) string {
	return fmt.Sprintf("%g%%", v)
}

// validateHeadroom rejects a headroom percentage that is negative or not
// finite. Either would otherwise silently fall back to the default, or make
// every comparison false, disabling the warning it configures.
func validateHeadroom(v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return fmt.Errorf("--headroom must be a finite percentage, got %v", v)
	}
	if v < 0 {
		return fmt.Errorf("--headroom cannot be negative, got %v", v)
	}
	return nil
}

// parseMaxSpread parses the --max-spread threshold.
//
// Like --max-increase the percentage sign is optional, but unlike it a spread
// threshold needs repeated runs: with one run there is no spread to judge.
// An empty string means "do not judge", leaving the spread reported but not
// flagged, which is what a bare --repeat asks for.
func parseMaxSpread(s string, repeat int) (*float64, error) {
	if s == "" {
		return nil, nil
	}
	if repeat < 2 {
		return nil, fmt.Errorf("--max-spread needs --repeat of at least 2, which is what it judges")
	}

	trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "%"))
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return nil, fmt.Errorf("expected a percentage, got %q", s)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return nil, fmt.Errorf("expected a finite percentage, got %q", s)
	}
	if value < 0 {
		return nil, fmt.Errorf("a percentage cannot be negative, got %q", s)
	}
	return &value, nil
}

func newInspectCmd(opts *options) *cobra.Command {
	var dataKeys []string
	var keyFile string
	var durability string
	var reportPath string
	var format string
	var estimateExtend uint32

	cmd := &cobra.Command{
		Use:   "inspect <contract-id>",
		Short: "Read a contract's state entries and report expiration health",
		Long: `Read a contract's instance and code entries, and report how close each is to
expiring.

Stellar RPC reads ledger entries by key and cannot enumerate a contract's data
entries, so data entries must be named explicitly with --key. Listing every
entry a contract owns requires an indexer, which SoroProbe deliberately does not
depend on.

--key-file reads the same specs from a file, one per line, for contracts with
too many entries for a command line. Keys from the file and from --key are
combined; an invalid line is reported with its line number before any request
is sent.

--estimate-extend prices keeping the contract's entries alive: it simulates
an extension of each reported entry and reports what it would cost. Nothing
is submitted, and an entry that cannot be extended — because it is missing or
has already expired — says so instead of quoting a price.

` + argHelp,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			outputFormat, err := selectOutputFormat(cmd, opts, format)
			if err != nil {
				return err
			}

			d, err := parseDurability(durability)
			if err != nil {
				return err
			}

			report, err := openReport(reportPath)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, report.close()) }()

			keys, err := mergeKeys(keyFile, dataKeys)
			if err != nil {
				return err
			}

			p, cleanup, err := opts.prober()
			if err != nil {
				return err
			}
			defer cleanup()

			result, err := p.Inspect(cmd.Context(), probe.InspectRequest{
				ContractID:     args[0],
				DataKeys:       keys,
				DataDurability: d,
				EstimateExtend: estimateExtend,
			})
			if err != nil {
				return err
			}

			if err := report.write(result); err != nil {
				return err
			}

			switch outputFormat {
			case "json":
				return writeJSON(cmd.OutOrStdout(), result)
			case "markdown":
				return renderMarkdownInspect(cmd.OutOrStdout(), result)
			default:
				return renderInspect(cmd.OutOrStdout(), result)
			}
		},
	}

	cmd.Flags().StringArrayVar(&dataKeys, "key", nil, "a contract data key to inspect, in type:value form (repeatable)")
	cmd.Flags().StringVar(&keyFile, "key-file", "", "a file listing data keys to inspect, one spec per line (blank lines and # comments ignored)")
	cmd.Flags().StringVar(&durability, "durability", "persistent", "durability for --key lookups: persistent or temporary")
	cmd.Flags().StringVar(&format, "format", "text", "output format: text, json or markdown")
	cmd.Flags().StringVar(&reportPath, "report", "", "write the JSON result to this file while printing text as usual")
	cmd.Flags().Uint32Var(&estimateExtend, "estimate-extend", 0,
		"also price extending each reported entry's TTL by this many ledgers")
	return cmd
}

func newCheckCmd(opts *options) *cobra.Command {
	var checkHeadroom float64
	var function string
	var callArgs []string
	var expect string
	var dataKeys []string
	var keyFile string
	var durability string
	var file string
	var checkTimeout time.Duration
	var concurrency int
	var reportPath string
	var format string
	var quiet bool
	var maxInstructions uint32
	var maxFee int64
	var maxWriteBytes uint32
	var standard string
	var adminFn, adminKey, rentPayer string
	var upgradeability bool
	var extendLedgers uint32
	var fromSoroForge, soroforgeToken, network string

	cmd := &cobra.Command{
		Use:   "check <contract-id> | check --file <checks.json>",
		Short: "Run a combined health check, exiting non-zero on failure",
		Long: `Run a combined health check against a contract: confirm it is deployed, that
its instance and code entries are live and not near expiration, and optionally
that a read-only call simulates successfully.

Exits 0 when every check passes, 1 when any check fails, and 2 when SoroProbe
itself could not run. A TTL warning does not fail the check; it is a signal to
extend the entry, not a reason to break a pipeline.

--fn is optional. SoroProbe cannot discover a contract's exported functions, and
guessing one would produce a misleading failure, so the simulation step is
reported as skipped unless a function is named.

--key and --key-file name data entries for the TTL check. --key-file reads one
spec per line from a file, ignoring blank lines and lines starting with #, and
combines them with --key. It applies to the single-contract form; --file
entries carry their own data_keys.

--standard verifies the contract's exported functions against a published
interface; "sep41" is the token standard. The interface is read from the
contract's Wasm on chain (or the configured SoroVault registry), each
deviation fails its own check named standard:sep41:<function>, and the
decimals, name and symbol functions are also simulated. Stellar Asset
Contracts are skipped. It applies to the single-contract form; --file entries
carry their own "standard".

--admin-fn names a zero-argument function that returns the admin address, and
--admin-key a storage key ("sym:Admin") that holds it. The admin's security
posture is then reported: for an account its signers and thresholds, warning
on a single key with master weight (marked MAINNET on the public network); for
a contract, that it is a contract and its Wasm hash.

--upgradeability reports, on a best-effort basis, whether the contract can be
changed: upgrade-like functions in its interface (matched by name), the admin
that would have to call them, and the ledger its code entry was last modified.

--rent-payer names the account that pays to extend entries. The check prices
extending every entry that is running low by --extend-ledgers (default 518400,
about 30 days) and compares it with the payer's spendable balance after
reserves, warning when it is thin and failing when it falls short. The
calculation is printed. These three apply to the single-contract form.

--file runs many checks at once, from a JSON or YAML file ("-" for stdin):

  {"checks": [
    {"name": "token", "contract_id": "C...", "function": "decimals"},
    {"name": "vault", "contract_id": "C...", "data_keys": ["sym:Admin"]}
  ]}

Each entry takes name, contract_id, function, args, data_keys, data_durability,
standard and timeout — the same body POST /v1/checks accepts. timeout bounds a single
check, as a Go duration string ("45s"); a check that outlives it is reported as
one that could not run, and the batch continues. --check-timeout supplies the
default for entries that name none. With --file, the exit code is 2 if any
check could not run, else 1 if any failed, else 0.

--from-soroforge reads the contracts a SoroForge registry tracks and checks each
one, instead of a hand-written check file that drifts out of date. It fetches
GET /v1/contracts (following pagination) with a read-only bearer token from
SOROFORGE_API_TOKEN or --soroforge-token, and compares the Wasm hash SoroForge
recorded with the live one: a mismatch fails the check named wasm_hash and
reports both hashes. --network selects the SoroForge network label (it defaults
to the label for the configured passphrase); the RPC endpoint must serve that
same network. An empty list, an authentication failure or a pagination error is
exit 2, because no check ran.

--report writes the JSON result to a file while the text report still goes to
the terminal, so a CI run can keep readable logs and a machine-readable
artifact. The file is written even when the check fails.

--quiet prints no report at all: success and check failure are told apart by
the exit code alone. Errors that make SoroProbe itself fail (exit 2) still
reach stderr, which is the point — redirecting stdout is what used to hide
them. --quiet cannot be combined with --json, --format json, --format markdown
or --report.

Inside GitHub Actions (GITHUB_ACTIONS=true) each failed or warned step also
prints an ::error:: or ::warning:: line, which surfaces on the run summary
instead of hiding in the log. --json, --format json, --format markdown and
--quiet suppress them.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if fromSoroForge != "" {
				if len(args) > 0 {
					return fmt.Errorf("give --from-soroforge or a contract ID, not both")
				}
				if file != "" {
					return fmt.Errorf("give --from-soroforge or --file, not both")
				}
				return nil
			}
			if network != "" {
				return fmt.Errorf("--network selects a SoroForge network; give it with --from-soroforge")
			}
			if file != "" {
				if len(args) > 0 {
					return fmt.Errorf("give a contract ID or --file, not both")
				}
				if keyFile != "" {
					return fmt.Errorf("give --key-file with a contract ID, not with --file")
				}
				return nil
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			if concurrency < 1 {
				return fmt.Errorf("--concurrency must be at least 1, got %d", concurrency)
			}
			if checkTimeout < 0 {
				return fmt.Errorf("--check-timeout must not be negative, got %s", checkTimeout)
			}
			if err := validateHeadroom(checkHeadroom); err != nil {
				return err
			}
			if err := checkQuietConflicts(quiet, opts.jsonOut, format, reportPath); err != nil {
				return err
			}
			if standard != "" {
				if file != "" {
					return fmt.Errorf("give --standard with a contract ID, not with --file; --file entries take a \"standard\" field")
				}
				// Validated before any request is sent, so a typo costs nothing.
				if _, err := abi.LookupStandard(standard); err != nil {
					return err
				}
			}
			if adminFn != "" && adminKey != "" {
				return fmt.Errorf("give --admin-fn or --admin-key, not both")
			}
			if file != "" && (adminFn != "" || adminKey != "" || upgradeability || rentPayer != "") {
				return fmt.Errorf("--admin-fn, --admin-key, --upgradeability and --rent-payer apply to a single contract, not --file")
			}
			if fromSoroForge != "" && (function != "" || len(callArgs) > 0 || expect != "" || standard != "" ||
				keyFile != "" || len(dataKeys) > 0 || cmd.Flags().Changed("durability") ||
				adminFn != "" || adminKey != "" || upgradeability || rentPayer != "") {
				return fmt.Errorf("--fn, --arg, --expect, --key, --key-file, --durability, --standard, --admin-fn, --admin-key, --upgradeability and --rent-payer apply to a single contract, not --from-soroforge")
			}
			outputFormat, err := selectOutputFormat(cmd, opts, format)
			if err != nil {
				return err
			}

			report, err := openReport(reportPath)
			if err != nil {
				return err
			}
			defer func() { err = errors.Join(err, report.close()) }()

			if fromSoroForge != "" {
				return runFromSoroForge(cmd, opts, fromSoroForge, soroforgeToken, network, checkTimeout, concurrency, report, quiet, outputFormat)
			}

			if file != "" {
				return runCheckFile(cmd, opts, file, checkTimeout, concurrency, report, quiet, outputFormat)
			}

			d, err := parseDurability(durability)
			if err != nil {
				return err
			}

			keys, err := mergeKeys(keyFile, dataKeys)
			if err != nil {
				return err
			}

			p, cleanup, err := opts.prober()
			if err != nil {
				return err
			}
			defer cleanup()

			checkReq := probe.CheckRequest{
				ContractID:      args[0],
				Function:        function,
				Args:            callArgs,
				Expect:          expect,
				DataKeys:        keys,
				DataDurability:  d,
				Standard:        standard,
				AdminFn:         adminFn,
				AdminKey:        adminKey,
				Upgradeability:  upgradeability,
				RentPayer:       rentPayer,
				ExtendLedgers:   extendLedgers,
				HeadroomPercent: checkHeadroom,
			}
			if cmd.Flags().Changed("max-instructions") {
				checkReq.MaxInstructions = &maxInstructions
			}
			if cmd.Flags().Changed("max-fee") {
				checkReq.MaxFeeStroops = &maxFee
			}
			if cmd.Flags().Changed("max-write-bytes") {
				checkReq.MaxWriteBytes = &maxWriteBytes
			}

			result, err := p.Check(cmd.Context(), checkReq)
			if err != nil {
				return err
			}

			// Write the report before deciding the exit code, so a failed
			// check still leaves its report behind for the CI artifact.
			if err := report.write(result); err != nil {
				return err
			}

			if err := emitSingleCheckOutput(cmd, result, quiet, outputFormat); err != nil {
				return err
			}

			if !result.OK {
				return &checkFailedError{msg: fmt.Sprintf("check failed for %s", args[0])}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&function, "fn", "", "read-only function to simulate as a liveness probe")
	cmd.Flags().Float64Var(&checkHeadroom, "headroom", probe.DefaultHeadroomPercent, "with --fn, warn when the call uses more than this percentage of a network limit")
	cmd.Flags().StringArrayVar(&callArgs, "arg", nil, "argument for --fn, in type:value form (repeatable)")
	cmd.Flags().StringVar(&standard, "standard", "",
		fmt.Sprintf("verify the contract's interface against a standard (%s)", strings.Join(abi.StandardNames(), ", ")))
	cmd.Flags().StringVar(&adminFn, "admin-fn", "", "zero-argument function returning the admin address; reports the admin's security posture")
	cmd.Flags().StringVar(&adminKey, "admin-key", "", `storage key holding the admin address, as type:value (e.g. "sym:Admin")`)
	cmd.Flags().BoolVar(&upgradeability, "upgradeability", false, "report whether the contract can be upgraded (best effort)")
	cmd.Flags().StringVar(&rentPayer, "rent-payer", "", "account that pays rent; checks it can afford to extend the entries running low")
	cmd.Flags().Uint32Var(&extendLedgers, "extend-ledgers", 0, fmt.Sprintf("ledgers to price the --rent-payer extension for (default %d)", probe.DefaultExtendLedgers))
	cmd.Flags().StringVar(&expect, "expect", "", "expected return value specification for --fn, in type:value form")
	cmd.Flags().StringArrayVar(&dataKeys, "key", nil, "a contract data key to include in the TTL check (repeatable)")
	cmd.Flags().StringVar(&keyFile, "key-file", "", "a file listing data keys for the TTL check, one spec per line (blank lines and # comments ignored)")
	cmd.Flags().StringVar(&durability, "durability", "persistent", "durability for --key lookups: persistent or temporary")
	cmd.Flags().StringVarP(&file, "file", "f", "", `run every check listed in this JSON or YAML file ("-" for stdin)`)
	cmd.Flags().StringVar(&fromSoroForge, "from-soroforge", "",
		"fetch the contracts a SoroForge API tracks and check each (URL, e.g. http://localhost:8080)")
	cmd.Flags().StringVar(&soroforgeToken, "soroforge-token", "",
		fmt.Sprintf("read-only SoroForge API token (env %s)", config.EnvSoroForgeToken))
	cmd.Flags().StringVar(&network, "network", "",
		"SoroForge network label to read with --from-soroforge (default: derived from the network passphrase)")
	cmd.Flags().DurationVar(&checkTimeout, "check-timeout", 0,
		`default time limit for each check in --file or --from-soroforge; a per-entry "timeout" wins (0 means no limit)`)
	cmd.Flags().StringVar(&format, "format", "text", "output format: text, json or markdown")
	cmd.Flags().IntVar(&concurrency, "concurrency", 1, "maximum number of --file or --from-soroforge checks to run at once")
	cmd.Flags().BoolVarP(&quiet, "quiet", "q", false,
		"print no report; the exit code is the whole answer (errors still reach stderr)")
	cmd.Flags().StringVar(&reportPath, "report", "", "write the JSON result to this file while printing text as usual")
	cmd.Flags().Uint32Var(&maxInstructions, "max-instructions", 0, "fail when simulation consumes more than this many CPU instructions")
	cmd.Flags().Int64Var(&maxFee, "max-fee", 0, "fail when simulation resource fee in stroops exceeds this budget")
	cmd.Flags().Uint32Var(&maxWriteBytes, "max-write-bytes", 0, "fail when simulation ledger write bytes exceeds this budget")
	return cmd
}

func selectOutputFormat(cmd *cobra.Command, opts *options, format string) (string, error) {
	if opts.jsonOut && !cmd.Flags().Changed("format") {
		return "json", nil
	}
	switch format {
	case "text", "json", "markdown":
		return format, nil
	default:
		return "", fmt.Errorf("unsupported output format %q (want text, json or markdown)", format)
	}
}

// runCheckFile runs a batch of checks read from path.
func runCheckFile(cmd *cobra.Command, opts *options, path string, checkTimeout time.Duration, concurrency int, report *reportFile, quiet bool, format string) error {
	req, err := readBatch(cmd.InOrStdin(), path)
	if err != nil {
		return err
	}
	applyDefaultTimeout(&req, checkTimeout)
	req.Concurrency = concurrency
	return runCheckBatch(cmd, opts, req, report, quiet, format)
}

// runCheckBatch runs an assembled batch and renders it exactly as --file does,
// so a batch from a file and one read from SoroForge cannot report differently.
func runCheckBatch(cmd *cobra.Command, opts *options, req probe.BatchRequest, report *reportFile, quiet bool, format string) error {
	p, cleanup, err := opts.prober()
	if err != nil {
		return err
	}
	defer cleanup()

	result, err := p.CheckBatch(cmd.Context(), req)
	if err != nil {
		return err
	}

	// Write the report before deciding the exit code, so a failed batch still
	// leaves its report behind for the CI artifact.
	if err := report.write(result); err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	if !quiet {
		switch format {
		case "json":
			err = writeJSON(out, result)
		case "markdown":
			err = renderMarkdownBatch(out, result)
		default:
			err = renderBatch(out, result)
		}
		if err != nil {
			return err
		}

		// Annotations go to stdout, the stream a step's log reads. They stay
		// off for JSON and Markdown, whose consumers parse or render the
		// document.
		if format == "text" {
			emitBatchAnnotations(out, result, inGitHubActions())
		}
	}

	switch {
	case result.Errored:
		// Returned as a plain error, so main exits with exitRuntime: the
		// batch is incomplete and its verdict cannot be trusted.
		return fmt.Errorf("one or more checks could not be run")
	case !result.OK:
		return &checkFailedError{msg: "one or more checks failed"}
	}
	return nil
}

// emitSingleCheckOutput writes the text or JSON report for a single contract,
// unless --quiet asked for none. Annotations are only emitted when a text
// report was printed: --json consumers parse the document, and --quiet asked
// for silence.
func emitSingleCheckOutput(cmd *cobra.Command, result *probe.CheckResult, quiet bool, format string) error {
	if quiet {
		return nil
	}
	out := cmd.OutOrStdout()
	switch format {
	case "json":
		return writeJSON(out, result)
	case "markdown":
		return renderMarkdownCheck(out, result)
	}
	if err := renderCheck(out, result); err != nil {
		return err
	}
	// Annotations go to stdout, the stream a step's log reads.
	emitCheckAnnotations(out, result, inGitHubActions())
	return nil
}

// checkQuietConflicts rejects flag combinations that contradict each other,
// rather than silently letting one win. Exit-2 errors are printed by main, so
// --quiet cannot swallow them. format is the --format flag's value, so
// --format json and --json are both caught: either one asks for a machine
// document that --quiet would suppress.
func checkQuietConflicts(quiet, jsonOut bool, format, reportPath string) error {
	if !quiet {
		return nil
	}
	switch {
	case jsonOut:
		return fmt.Errorf("--quiet prints no report, so it cannot be combined with --json")
	case format == "json" || format == "markdown":
		return fmt.Errorf("--quiet prints no report, so it cannot be combined with --format %s", format)
	case reportPath != "":
		return fmt.Errorf("--report writes a JSON file while printing text as usual, so it cannot be combined with --quiet")
	}
	return nil
}

// applyDefaultTimeout fills entries that name no timeout of their own with the
// --check-timeout default. A per-entry value always wins, so a batch can give
// one slow contract a longer budget than the rest.
func applyDefaultTimeout(req *probe.BatchRequest, d time.Duration) {
	if d <= 0 {
		return
	}
	for i := range req.Checks {
		if req.Checks[i].Timeout == "" {
			req.Checks[i].Timeout = d.String()
		}
	}
}

// readBatch parses a check file. Unknown fields are rejected, so a typo such
// as "fn" for "function" fails loudly instead of silently skipping a probe.
func readBatch(stdin io.Reader, path string) (probe.BatchRequest, error) {
	var req probe.BatchRequest
	if err := decodeBatchFile(stdin, path, &req); err != nil {
		return probe.BatchRequest{}, fmt.Errorf("read check file %s: %w", path, err)
	}
	return req, nil
}

// decodeBatchFile decodes the one JSON or YAML document a batch file holds,
// choosing the parser from the file extension, and then requires EOF. A second
// document or stray trailing bytes would otherwise be ignored in silence, so
// the operator would never learn that half of the file did nothing.
func decodeBatchFile(stdin io.Reader, path string, v any) error {
	r := stdin
	if path != "-" {
		f, err := os.Open(path) //nolint:gosec // --file is an operator-supplied path; reading it is the feature.
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		r = f
	}

	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".yaml" || ext == ".yml" {
		dec := yaml.NewDecoder(r)
		dec.KnownFields(true)
		if err := dec.Decode(v); err != nil {
			return err
		}
		var extra any
		switch err := dec.Decode(&extra); {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return fmt.Errorf("trailing data after the first document: %w", err)
		default:
			return errors.New("trailing data after the first document: a second YAML document follows")
		}
	}

	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	switch err := dec.Decode(new(json.RawMessage)); {
	case errors.Is(err, io.EOF):
		return nil
	case err != nil:
		return fmt.Errorf("trailing data after the first document: %w", err)
	default:
		return errors.New("trailing data after the first document: a second JSON value follows")
	}
}

func runSimulateFile(cmd *cobra.Command, opts *options, path string, report *reportFile) error {
	req, err := readSimulateBatch(cmd.InOrStdin(), path)
	if err != nil {
		return err
	}
	p, cleanup, err := opts.prober()
	if err != nil {
		return err
	}
	defer cleanup()

	result, err := p.SimulateBatch(cmd.Context(), req)
	if err != nil {
		return err
	}
	if err := report.write(result); err != nil {
		return err
	}
	if opts.jsonOut {
		err = writeJSON(cmd.OutOrStdout(), result)
	} else {
		err = renderSimulateBatch(cmd.OutOrStdout(), result)
	}
	if err != nil {
		return err
	}
	for _, item := range result.Items {
		if item.Error != "" {
			return fmt.Errorf("one or more simulation calls could not be run")
		}
	}
	return nil
}

// readSimulateBatch parses a simulation file. It accepts the same JSON and
// YAML forms as a check file, chosen by extension.
func readSimulateBatch(stdin io.Reader, path string) (probe.SimulateBatchRequest, error) {
	var req probe.SimulateBatchRequest
	if err := decodeBatchFile(stdin, path, &req); err != nil {
		return probe.SimulateBatchRequest{}, fmt.Errorf("read simulation file %s: %w", path, err)
	}
	return req, nil
}

// inGitHubActions reports whether GitHub Actions annotations should be
// emitted. Only the value "true", in any case, counts: an unset or empty
// variable means the step is not running in Actions, and GITHUB_ACTIONS=false
// is an explicit opt-out, so neither gets workflow commands.
func inGitHubActions() bool {
	return strings.EqualFold(os.Getenv(annotationEnv), "true")
}

func newServeCmd(opts *options) *cobra.Command {
	var addr string
	var tlsCert string
	var tlsKey string
	var inspectCacheTTL time.Duration
	var apiToken string

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the HTTP API",
		Long: `Serve the HTTP API, which mirrors the CLI for use from CI systems and other
services. The API is read-only, exactly like the CLI.

The API is unauthenticated by default, which is fine on a private network. Set
API_TOKEN (or --api-token) to require "Authorization: Bearer <token>" on every
/v1 route. /healthz, /readyz and /openapi.json stay open, so liveness and
readiness probes need no credential and the API description stays readable.
A token shorter than 16 characters is rejected at startup.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if addr != "" {
				opts.cfg.HTTPAddr = addr
			}
			if cmd.Flags().Changed("inspect-cache-ttl") {
				opts.cfg.InspectCacheTTL = inspectCacheTTL
			}
			if tlsCert != "" {
				opts.cfg.HTTPTLSCert = tlsCert
			}
			if tlsKey != "" {
				opts.cfg.HTTPTLSKey = tlsKey
			}
			if (opts.cfg.HTTPTLSCert == "") != (opts.cfg.HTTPTLSKey == "") {
				return fmt.Errorf("TLS certificate and key must be configured together")
			}

			p, cleanup, err := opts.prober()
			if err != nil {
				return err
			}
			defer cleanup()

			log := opts.cfg.Logger(os.Stderr)
			warnIfPlaintext(log, opts.cfg.HTTPAddr, opts.cfg.HTTPTLSCert != "", opts.cfg.APIToken != "")
			server := api.New(api.Options{
				Prober:             p,
				Addr:               opts.cfg.HTTPAddr,
				Logger:             log,
				CORSOrigins:        opts.cfg.CORSOrigins,
				NetworkPassphrase:  opts.cfg.NetworkPassphrase,
				RateLimitPerMinute: opts.cfg.HTTPRateLimitPerMinute,
				RateLimitBurst:     opts.cfg.HTTPRateLimitBurst,
				TrustForwardedFor:  opts.cfg.HTTPTrustForwardedFor,
				TLSCert:            opts.cfg.HTTPTLSCert,
				TLSKey:             opts.cfg.HTTPTLSKey,
				APIToken:           opts.cfg.APIToken,
			})
			return server.ListenAndServe(cmd.Context())
		},
	}

	cmd.Flags().StringVar(&addr, "addr", "", "listen address, overriding HTTP_ADDR")
	cmd.Flags().StringVar(&tlsCert, "tls-cert", "", "TLS certificate file, overriding HTTP_TLS_CERT")
	cmd.Flags().StringVar(&tlsKey, "tls-key", "", "TLS key file, overriding HTTP_TLS_KEY")
	cmd.Flags().DurationVar(&inspectCacheTTL, "inspect-cache-ttl", 0,
		"cache inspect results for this long; 0 disables (a few seconds suits dashboards, because TTLs change once per ledger)")
	cmd.Flags().StringVar(&apiToken, "api-token", "",
		fmt.Sprintf("require this bearer token on /v1 routes, overriding %s", config.EnvAPIToken))
	return cmd
}

// isLoopbackAddr reports whether a listen address only accepts connections
// from the local machine. An empty or unspecified host (":8080",
// "0.0.0.0:8080", "[::]:8080") listens on every interface, and a hostname
// other than "localhost" is treated as reachable: resolving it here could
// disagree with what the listener binds, and a false "loopback" would hide
// the warning that matters.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// warnIfPlaintext logs a warning when serve would accept plain HTTP from
// beyond the local machine. Without TLS, every request and response crosses
// the network unencrypted, and with API_TOKEN set the bearer token does too,
// so anyone on the path can read it and replay it. This is a warning rather
// than a refusal: a TLS-terminating proxy or a private network in front of
// SoroProbe (the Docker image binds :8080 for exactly that) is a legitimate
// setup the process cannot see.
func warnIfPlaintext(log *slog.Logger, addr string, tlsConfigured, tokenConfigured bool) {
	if tlsConfigured || isLoopbackAddr(addr) {
		return
	}
	msg := "serving plaintext HTTP on a non-loopback address; requests and responses are unencrypted on the network"
	if tokenConfigured {
		msg = "serving plaintext HTTP on a non-loopback address; the API_TOKEN bearer token is sent in the clear and can be captured and replayed"
	}
	log.Warn(msg, "addr", addr,
		"fix", "set --tls-cert and --tls-key (HTTP_TLS_CERT, HTTP_TLS_KEY), terminate TLS in a proxy in front, or bind 127.0.0.1")
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the SoroProbe version",
		Args:  cobra.NoArgs,
		// Version needs no network, so skip config resolution.
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), resolveVersion())
			return err
		},
	}
}

// resolveVersion prefers a build-time version, falling back to the module
// version stamped into the binary by the Go toolchain.
func resolveVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "devel"
}

func parseDurability(s string) (health.Durability, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "persistent":
		return health.DurabilityPersistent, nil
	case "temporary", "temp":
		return health.DurabilityTemporary, nil
	default:
		return "", fmt.Errorf("unknown durability %q (want persistent or temporary)", s)
	}
}

// runSimulateEnvelope simulates a prebuilt envelope as given.
func runSimulateEnvelope(cmd *cobra.Command, opts *options, envelope, envelopeFile string, trace bool, report *reportFile) error {
	if envelopeFile != "" {
		var raw []byte
		var err error
		if envelopeFile == "-" {
			raw, err = io.ReadAll(cmd.InOrStdin())
		} else {
			raw, err = os.ReadFile(envelopeFile) //nolint:gosec // the operator names the envelope file; reading it is the feature.
		}
		if err != nil {
			return fmt.Errorf("read envelope: %w", err)
		}
		envelope = string(raw)
	}
	p, cleanup, err := opts.prober()
	if err != nil {
		return err
	}
	defer cleanup()

	result, err := p.SimulateEnvelope(cmd.Context(), probe.EnvelopeRequest{EnvelopeXDR: envelope, Trace: trace})
	if err != nil {
		return err
	}
	if err := report.write(result); err != nil {
		return err
	}
	if opts.jsonOut {
		return writeJSON(cmd.OutOrStdout(), result)
	}
	return renderSimulate(cmd.OutOrStdout(), result)
}
