package main

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/soroworks/soroprobe/internal/abi"
	"github.com/soroworks/soroprobe/internal/config"
	"github.com/soroworks/soroprobe/internal/health"
	"github.com/soroworks/soroprobe/internal/probe"
	"github.com/soroworks/soroprobe/internal/stellar"
)

// Exit codes. `check` distinguishes an unhealthy contract from a tool failure
// so CI can tell "your contract has a problem" from "SoroProbe could not run".
const (
	exitOK      = 0
	exitFailed  = 1
	exitRuntime = 2
)

// proberFactory builds a Prober from resolved configuration, along with a
// cleanup func that releases the resources behind it. Tests replace it with a
// fixture-backed factory so commands run end to end without a network.
type proberFactory func(config.Config) (*probe.Prober, func(), error)

// options holds everything the persistent flags can set.
type options struct {
	cfg        config.Config
	configPath string
	profile    string
	jsonOut    bool
	// newProber builds the Prober commands run against. A nil factory means
	// the live one, so a zero-value options still behaves like production.
	newProber    proberFactory
	abiFromChain bool
	// builder rebuilds contracts for verify. Nil means git and docker.
	builder builder
}

func newRootCmd() (*cobra.Command, *options) {
	opts := &options{}

	cmd := &cobra.Command{
		Use:   "soroprobe",
		Short: "Health and simulation checker for Stellar/Soroban smart contracts",
		Long: `SoroProbe dry-runs Soroban contract calls and reports on contract state health.

It simulates invocations to show whether they would succeed, what they would
return, and what they would cost, and it reads contract state to flag entries
that are close to expiring.

SoroProbe is read-only. It never submits a transaction and never needs a secret
key: simulation only requires a source account public key to build a
well-formed transaction, and that account need not exist or hold a balance.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return opts.resolve(cmd)
		},
	}

	flags := cmd.PersistentFlags()
	flags.StringVar(&opts.configPath, "config", "", "path to a config file")
	flags.StringVar(&opts.profile, "profile", "", fmt.Sprintf("select a configuration profile from the config file (env %s)", config.EnvProfile))
	flags.String("rpc-url", "", fmt.Sprintf("Stellar RPC endpoint (env %s) (default %q)", config.EnvRPCURL, config.DefaultRPCURL))
	flags.String("network-passphrase", "", fmt.Sprintf("network passphrase (env %s)", config.EnvNetworkPassphrase))
	flags.String("source-account", "", fmt.Sprintf("public key used to build transactions for simulation (env %s)", config.EnvSourceAccount))
	flags.String("log-level", "", fmt.Sprintf("debug, info, warn or error (env %s) (default %q)", config.EnvLogLevel, config.DefaultLogLevel))
	flags.String("log-format", "", fmt.Sprintf("text or json (env %s) (default %q)", config.EnvLogFormat, config.DefaultLogFormat))
	flags.Duration("timeout", 0, fmt.Sprintf("per-request RPC timeout (env %s)", config.EnvTimeout))
	flags.Int("retries", config.DefaultMaxRetries, fmt.Sprintf("number of retries for transient RPC errors (env %s)", config.EnvRPCRetries))
	flags.String("warn", "", `remaining-TTL warning threshold as a duration (e.g. "7d", "36h")`)
	flags.String("critical", "", `remaining-TTL critical threshold as a duration (e.g. "1d", "12h")`)
	flags.Uint32("warn-ledgers", 0, "flag entries with fewer than this many ledgers of TTL left")
	flags.Uint32("critical-ledgers", 0, "treat entries with fewer than this many ledgers of TTL left as critical")
	flags.Uint32("instance-warn-ledgers", 0, "warning threshold for instance entries")
	flags.Uint32("instance-critical-ledgers", 0, "critical threshold for instance entries")
	flags.Uint32("code-warn-ledgers", 0, "warning threshold for code entries")
	flags.Uint32("code-critical-ledgers", 0, "critical threshold for code entries")
	flags.Uint32("data-warn-ledgers", 0, "warning threshold for data entries")
	flags.Uint32("data-critical-ledgers", 0, "critical threshold for data entries")
	flags.String("sorovault-url", "", fmt.Sprintf("SoroVault registry used to type simulate arguments from the contract's interface (env %s)", config.EnvSoroVaultURL))
	flags.String("abi-file", "", fmt.Sprintf("path to a local ABI JSON file used to type simulate arguments (env %s)", config.EnvABIFile))
	flags.BoolVar(&opts.abiFromChain, "abi-from-chain", false, "type simulate arguments from the contract interface stored on chain")
	flags.Int64("base-fee", 0, fmt.Sprintf("base inclusion fee per operation in stroops (env %s) (default %d)", config.EnvBaseFee, config.DefaultBaseFee))
	flags.BoolVar(&opts.jsonOut, "json", false, "emit JSON instead of human-readable output")

	cmd.AddCommand(
		newSimulateCmd(opts),
		newInspectCmd(opts),
		newCheckCmd(opts),
		newEventsCmd(opts),
		newNetworkCmd(opts),
		newCompatCmd(opts),
		newCompareCmd(opts),
		newBalanceCmd(opts),
		newLimitsCmd(opts),
		newDecodeCmd(),
		newEncodeCmd(opts),
		newEstimateDeployCmd(opts),
		newCalibrateCmd(opts),
		newWasmCmd(opts),
		newTxCmd(opts),
		newDiffCmd(opts),
		newSweepCmd(opts),
		newVerifyCmd(opts),
		newServeCmd(opts),
		newVersionCmd(),
	)
	return cmd, opts
}

// resolve loads config from file and environment, then applies any flags the
// user actually set, so that flags win over the environment.
func (o *options) resolve(cmd *cobra.Command) error {
	cfg, err := config.LoadWithProfile(o.configPath, o.profile)
	if err != nil {
		return err
	}
	if err := o.applyFlagOverrides(cmd, &cfg); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	o.cfg = cfg
	return nil
}

// applyFlagOverrides applies every persistent flag the user actually set to a
// resolved configuration.
//
// It is separate from resolve so that commands which build more than one
// configuration — `compare` builds one per network — can give each the same
// overrides without re-resolving the whole process configuration.
func (o *options) applyFlagOverrides(cmd *cobra.Command, cfg *config.Config) error {
	flags := cmd.Flags()
	if flags.Changed("rpc-url") {
		cfg.RPCURL, _ = flags.GetString("rpc-url")
	}
	if flags.Changed("network-passphrase") {
		cfg.NetworkPassphrase, _ = flags.GetString("network-passphrase")
	}
	if flags.Changed("source-account") {
		cfg.SourceAccount, _ = flags.GetString("source-account")
	}
	if flags.Changed("log-level") {
		cfg.LogLevel, _ = flags.GetString("log-level")
	}
	if flags.Changed("log-format") {
		cfg.LogFormat, _ = flags.GetString("log-format")
	}
	if flags.Changed("timeout") {
		cfg.Timeout, _ = flags.GetDuration("timeout")
	}
	if flags.Changed("retries") {
		cfg.Retries, _ = flags.GetInt("retries")
	}
	if flags.Changed("warn") && flags.Changed("warn-ledgers") {
		return errors.New("giving both --warn and --warn-ledgers is an error")
	}
	if flags.Changed("critical") && flags.Changed("critical-ledgers") {
		return errors.New("giving both --critical and --critical-ledgers is an error")
	}

	log := cfg.Logger(os.Stderr)

	if flags.Changed("warn") {
		str, _ := flags.GetString("warn")
		ledgers, err := config.ParseThresholdDuration(str)
		if err != nil {
			return fmt.Errorf("invalid --warn duration: %w", err)
		}
		cfg.WarnLedgers = ledgers
		log.Debug("converted warning threshold duration to ledgers", "duration", str, "ledgers", ledgers)
	} else if flags.Changed("warn-ledgers") {
		cfg.WarnLedgers, _ = flags.GetUint32("warn-ledgers")
	}

	if flags.Changed("critical") {
		str, _ := flags.GetString("critical")
		ledgers, err := config.ParseThresholdDuration(str)
		if err != nil {
			return fmt.Errorf("invalid --critical duration: %w", err)
		}
		cfg.CriticalLedgers = ledgers
		log.Debug("converted critical threshold duration to ledgers", "duration", str, "ledgers", ledgers)
	} else if flags.Changed("critical-ledgers") {
		cfg.CriticalLedgers, _ = flags.GetUint32("critical-ledgers")
	}
	for _, item := range []struct {
		flag  string
		kind  health.EntryKind
		field string
	}{
		{"instance-warn-ledgers", health.EntryKindInstance, "warn"},
		{"instance-critical-ledgers", health.EntryKindInstance, "critical"},
		{"code-warn-ledgers", health.EntryKindCode, "warn"},
		{"code-critical-ledgers", health.EntryKindCode, "critical"},
		{"data-warn-ledgers", health.EntryKindData, "warn"},
		{"data-critical-ledgers", health.EntryKindData, "critical"},
	} {
		if !flags.Changed(item.flag) {
			continue
		}
		value, _ := flags.GetUint32(item.flag)
		var override *health.ThresholdOverride
		switch item.kind {
		case health.EntryKindInstance:
			if cfg.ThresholdOverrides.Instance == nil {
				cfg.ThresholdOverrides.Instance = &health.ThresholdOverride{}
			}
			override = cfg.ThresholdOverrides.Instance
		case health.EntryKindCode:
			if cfg.ThresholdOverrides.Code == nil {
				cfg.ThresholdOverrides.Code = &health.ThresholdOverride{}
			}
			override = cfg.ThresholdOverrides.Code
		default:
			if cfg.ThresholdOverrides.Data == nil {
				cfg.ThresholdOverrides.Data = &health.ThresholdOverride{}
			}
			override = cfg.ThresholdOverrides.Data
		}
		if item.field == "warn" {
			override.Warn = &value
		} else {
			override.Critical = &value
		}
	}
	if flags.Changed("sorovault-url") {
		cfg.SoroVaultURL, _ = flags.GetString("sorovault-url")
	}
	if flags.Changed("abi-file") {
		cfg.ABIFile, _ = flags.GetString("abi-file")
	}
	// --abi-from-chain silently took priority over --sorovault-url and
	// --abi-file (see newLiveProber's if/else-if chain); reject the
	// combination up front instead, the same way --sorovault-url and
	// --abi-file already reject each other in Config.Validate.
	if flags.Changed("abi-from-chain") && o.abiFromChain {
		if flags.Changed("sorovault-url") {
			return errors.New("giving both --abi-from-chain and --sorovault-url is an error")
		}
		if flags.Changed("abi-file") {
			return errors.New("giving both --abi-from-chain and --abi-file is an error")
		}
	}
	// --api-token is declared on serve, but resolved here so that a token
	// too short to be safe is rejected by Validate before the server starts.
	if flags.Changed("api-token") {
		cfg.APIToken, _ = flags.GetString("api-token")
	}
	if flags.Changed("base-fee") {
		cfg.BaseFee, _ = flags.GetInt64("base-fee")
	}
	return nil
}

// prober builds a Prober from the resolved configuration. Tests inject a
// fixture-backed factory through options.newProber; the default is the live
// RPC-backed one.
func (o *options) prober() (*probe.Prober, func(), error) {
	return o.proberFor(o.cfg)
}

// proberFor builds a Prober from an explicit configuration. A multi-network
// command calls it once per network.
func (o *options) proberFor(cfg config.Config) (*probe.Prober, func(), error) {
	if o.newProber != nil {
		return o.newProber(cfg)
	}
	return newLiveProber(cfg, o.abiFromChain)
}

// newLiveProber builds a Prober over a live Stellar RPC client. abiFromChain
// types arguments from the interface stored on chain instead of SoroVault.
func newLiveProber(cfg config.Config, abiFromChain bool) (*probe.Prober, func(), error) {
	log := cfg.Logger(os.Stderr)

	client, err := stellar.New(stellar.Options{
		URL:     cfg.RPCURL,
		Timeout: cfg.Timeout,
		Logger:  log,
		Retries: cfg.Retries,
	})
	if err != nil {
		return nil, nil, err
	}

	var source abi.Source
	if abiFromChain {
		source = abi.NewChainSource(client)
	} else if cfg.SoroVaultURL != "" {
		vault, err := abi.NewSoroVault(cfg.SoroVaultURL, nil, cfg.Timeout)
		if err != nil {
			_ = client.Close()
			return nil, nil, err
		}
		source = vault
	} else if cfg.ABIFile != "" {
		fileSrc, err := abi.NewFileSource(cfg.ABIFile)
		if err != nil {
			_ = client.Close()
			return nil, nil, err
		}
		source = fileSrc
	}

	p, err := probe.New(probe.Options{
		Client:        client,
		SourceAccount: cfg.SourceAccount,
		Thresholds: health.Thresholds{
			Warn:     cfg.WarnLedgers,
			Critical: cfg.CriticalLedgers,
		},
		ThresholdOverrides: cfg.ThresholdOverrides,
		Logger:             log,
		ABI:                source,
		Network:            abi.NetworkName(cfg.NetworkPassphrase),
		BaseFee:            cfg.BaseFee,
		InspectCacheTTL:    cfg.InspectCacheTTL,
	})
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	// client.Close waits for in-flight requests, and a check that hit its
	// per-check timeout leaves its RPC call running until the transport's own
	// timeout (RPC_TIMEOUT, 30s by default) expires. Waiting that out would
	// undo the point of the limit, so close within a grace period and then
	// leave: the call is abandoned and its reply is never read.
	const closeGrace = 2 * time.Second
	return p, func() {
		done := make(chan struct{})
		go func() {
			_ = client.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(closeGrace):
		}
	}, nil
}
