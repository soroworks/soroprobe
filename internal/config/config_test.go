package config_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/config"
	"github.com/soroworks/soroprobe/internal/health"
)

// writeConfig writes a config file into a temp dir and returns its path.
func writeConfig(t *testing.T, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "soroprobe.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

// writeConfigFile writes a named config file into a temp dir and returns its path.
func writeConfigFile(t *testing.T, filename, body string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), filename)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	return path
}

func TestDefaultsTargetTestnet(t *testing.T) {
	cfg := config.Default()

	assert.Equal(t, config.DefaultRPCURL, cfg.RPCURL)
	assert.Equal(t, "Test SDF Network ; September 2015", cfg.NetworkPassphrase)
	assert.Equal(t, 30*time.Second, cfg.Timeout)
	// A fresh checkout must be runnable with no configuration at all.
	require.NoError(t, cfg.Validate())
}

func TestDefaultSourceAccountIsValid(t *testing.T) {
	// Simulation needs a well-formed source account but never a funded one, so
	// the default placeholder still has to be a real strkey public key.
	cfg := config.Default()
	assert.Len(t, cfg.SourceAccount, 56)
	assert.NoError(t, cfg.Validate())
}

func TestDefaultHTTPAddrIsLoopback(t *testing.T) {
	// SoroProbe is read-only, but an instance reachable from the network still
	// spends the operator's RPC quota on whoever finds it, so the default
	// serves the local machine only. Serving wider than that is deliberate:
	// --addr 0.0.0.0:8080.
	cfg := config.Default()
	assert.Equal(t, "127.0.0.1:8080", cfg.HTTPAddr)

	host, port, err := net.SplitHostPort(cfg.HTTPAddr)
	require.NoError(t, err)
	assert.Equal(t, "127.0.0.1", host)
	assert.Equal(t, "8080", port)
	assert.NoError(t, cfg.Validate())
}

func TestDefaultEdgeCases(t *testing.T) {
	// Boundary and invalid-input cases applied on top of Default(), which has
	// to sit exactly on the edge of what Validate accepts for them to mean
	// anything.
	tests := []struct {
		name    string
		mutate  func(*config.Config)
		wantErr string // empty means the config must stay valid
	}{
		{
			name:   "empty optional fields are valid",
			mutate: func(c *config.Config) { c.APIToken, c.SoroVaultURL, c.HTTPTLSCert, c.HTTPTLSKey = "", "", "", "" },
		},
		{
			name:   "api token exactly at the minimum length",
			mutate: func(c *config.Config) { c.APIToken = strings.Repeat("a", config.MinAPITokenLength) },
		},
		{
			name:    "api token one character below the minimum",
			mutate:  func(c *config.Config) { c.APIToken = strings.Repeat("a", config.MinAPITokenLength-1) },
			wantErr: "api token",
		},
		{
			name:    "empty rpc url",
			mutate:  func(c *config.Config) { c.RPCURL = "" },
			wantErr: "rpc url is required",
		},
		{
			name:    "zero timeout",
			mutate:  func(c *config.Config) { c.Timeout = 0 },
			wantErr: "timeout must be positive",
		},
		{
			name:    "critical threshold one above warn",
			mutate:  func(c *config.Config) { c.CriticalLedgers = c.WarnLedgers + 1 },
			wantErr: "must not exceed warning threshold",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Default()
			tt.mutate(&cfg)

			err := cfg.Validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestDefaultLeavesOptionalSettingsUnset(t *testing.T) {
	// Secrets and opt-in features must be off by default: an empty value is
	// the "disabled" signal, so a stray non-zero default would enable them.
	cfg := config.Default()

	assert.Empty(t, cfg.APIToken)
	assert.Empty(t, cfg.SoroVaultURL)
	assert.Empty(t, cfg.HTTPTLSCert)
	assert.Empty(t, cfg.HTTPTLSKey)
	assert.Nil(t, cfg.CORSOrigins)
	assert.False(t, cfg.HTTPTrustForwardedFor)
	assert.Zero(t, cfg.InspectCacheTTL)
	assert.Equal(t, config.Config{}.ThresholdOverrides, cfg.ThresholdOverrides)
}

func TestDefaultReturnsIndependentValues(t *testing.T) {
	// Mutating one result must not leak into the next call.
	first := config.Default()
	first.RPCURL = "https://mutated.example.com"
	first.CORSOrigins = append(first.CORSOrigins, "https://evil.example.com")

	second := config.Default()
	assert.Equal(t, config.DefaultRPCURL, second.RPCURL)
	assert.Nil(t, second.CORSOrigins)
}

func TestLoadWithNoFileOrEnvGivesDefaults(t *testing.T) {
	// An absent ./soroprobe.json is not an error; an explicitly named one is.
	t.Chdir(t.TempDir())

	cfg, err := config.Load("")
	require.NoError(t, err)
	assert.Equal(t, config.Default(), cfg)
}

func TestLoadMissingExplicitFileIsAnError(t *testing.T) {
	_, err := config.Load(filepath.Join(t.TempDir(), "nope.json"))
	require.Error(t, err)
}

func TestLoadFromFile(t *testing.T) {
	path := writeConfig(t, `{
		"rpc_url": "https://rpc.example.com",
		"network_passphrase": "Custom Network",
		"http_addr": ":9999",
		"log_level": "debug",
		"log_format": "json",
		"timeout": "5s",
		"warn_ledgers": 100,
		"critical_ledgers": 10,
		"sorovault_url": "http://vault.internal:8080"
	}`)

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.Equal(t, "https://rpc.example.com", cfg.RPCURL)
	assert.Equal(t, "Custom Network", cfg.NetworkPassphrase)
	assert.Equal(t, ":9999", cfg.HTTPAddr)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, "json", cfg.LogFormat)
	assert.Equal(t, 5*time.Second, cfg.Timeout)
	assert.EqualValues(t, 100, cfg.WarnLedgers)
	assert.EqualValues(t, 10, cfg.CriticalLedgers)
	assert.Equal(t, "http://vault.internal:8080", cfg.SoroVaultURL)
	// Unset keys keep their defaults.
	assert.Equal(t, config.DefaultSourceAccount, cfg.SourceAccount)
}

func TestLoadFromFileSetsCORSOrigins(t *testing.T) {
	path := writeConfig(t, `{"cors_origins": ["https://dashboard.example", "https://admin.example"]}`)

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.Equal(t, []string{"https://dashboard.example", "https://admin.example"}, cfg.CORSOrigins)
}

func TestLoadCORSOriginsEnvOverridesFile(t *testing.T) {
	path := writeConfig(t, `{"cors_origins": ["https://dashboard.example"]}`)
	t.Setenv(config.EnvCORSOrigins, "https://override.example")

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.Equal(t, []string{"https://override.example"}, cfg.CORSOrigins)
}

func TestLoadPerKindThresholdOverrides(t *testing.T) {
	path := writeConfig(t, `{"thresholds":{"instance":{"warn":500,"critical":50},"code":{"warn":900}}}`)
	t.Setenv(config.EnvDataCriticalLedgers, "25")

	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.NotNil(t, cfg.ThresholdOverrides.Instance)
	assert.EqualValues(t, 500, *cfg.ThresholdOverrides.Instance.Warn)
	assert.EqualValues(t, 50, *cfg.ThresholdOverrides.Instance.Critical)
	require.NotNil(t, cfg.ThresholdOverrides.Code)
	assert.EqualValues(t, 900, *cfg.ThresholdOverrides.Code.Warn)
	assert.Nil(t, cfg.ThresholdOverrides.Code.Critical, "an omitted value falls back to the global threshold")
	require.NotNil(t, cfg.ThresholdOverrides.Data)
	assert.EqualValues(t, 25, *cfg.ThresholdOverrides.Data.Critical)
}

func TestLoadFromYAMLFile(t *testing.T) {
	for _, filename := range []string{"soroprobe.yaml", "soroprobe.yml"} {
		t.Run(filename, func(t *testing.T) {
			path := writeConfigFile(t, filename, `
# Configuration for SoroProbe
rpc_url: "https://rpc.example.com"
network_passphrase: "Custom Network"
http_addr: ":9999"
log_level: "debug"
timeout: "5s"
warn_ledgers: 100
critical_ledgers: 10
sorovault_url: "http://vault.internal:8080"
`)

			cfg, err := config.Load(path)
			require.NoError(t, err)

			assert.Equal(t, "https://rpc.example.com", cfg.RPCURL)
			assert.Equal(t, "Custom Network", cfg.NetworkPassphrase)
			assert.Equal(t, ":9999", cfg.HTTPAddr)
			assert.Equal(t, "debug", cfg.LogLevel)
			assert.Equal(t, 5*time.Second, cfg.Timeout)
			assert.EqualValues(t, 100, cfg.WarnLedgers)
			assert.EqualValues(t, 10, cfg.CriticalLedgers)
			assert.Equal(t, "http://vault.internal:8080", cfg.SoroVaultURL)
			// Unset keys keep their defaults.
			assert.Equal(t, config.DefaultSourceAccount, cfg.SourceAccount)
		})
	}
}

func TestDefaultLookupOrder(t *testing.T) {
	t.Run("json before yaml and yml", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		require.NoError(t, os.WriteFile(filepath.Join(dir, "soroprobe.json"), []byte(`{"rpc_url":"https://json.example.com"}`), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "soroprobe.yaml"), []byte(`rpc_url: "https://yaml.example.com"`), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "soroprobe.yml"), []byte(`rpc_url: "https://yml.example.com"`), 0o600))

		cfg, err := config.Load("")
		require.NoError(t, err)
		assert.Equal(t, "https://json.example.com", cfg.RPCURL)
	})

	t.Run("yaml before yml when json absent", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		require.NoError(t, os.WriteFile(filepath.Join(dir, "soroprobe.yaml"), []byte(`rpc_url: "https://yaml.example.com"`), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "soroprobe.yml"), []byte(`rpc_url: "https://yml.example.com"`), 0o600))

		cfg, err := config.Load("")
		require.NoError(t, err)
		assert.Equal(t, "https://yaml.example.com", cfg.RPCURL)
	})

	t.Run("yml when json and yaml absent", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)

		require.NoError(t, os.WriteFile(filepath.Join(dir, "soroprobe.yml"), []byte(`rpc_url: "https://yml.example.com"`), 0o600))

		cfg, err := config.Load("")
		require.NoError(t, err)
		assert.Equal(t, "https://yml.example.com", cfg.RPCURL)
	})
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	t.Run("unknown key in json", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", `{"rpc_url":"https://rpc.example.com","unknown_key":"val"}`)
		_, err := config.Load(path)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown field")
	})

	t.Run("unknown key in yaml", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.yaml", "rpc_url: \"https://rpc.example.com\"\nunknown_key: val\n")
		_, err := config.Load(path)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})

	t.Run("unknown key in yml", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.yml", "rpc_url: \"https://rpc.example.com\"\nunknown_key: val\n")
		_, err := config.Load(path)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found")
	})
}

func TestProfilePrecedenceAndResolution(t *testing.T) {
	configContent := `{
		"rpc_url": "https://top.example.com",
		"network_passphrase": "Top Network",
		"http_addr": ":8081",
		"log_level": "info",
		"timeout": "10s",
		"warn_ledgers": 100,
		"critical_ledgers": 10,
		"profiles": {
			"mainnet": {
				"rpc_url": "https://mainnet.example.com",
				"network_passphrase": "Public Global Stellar Network ; September 2015",
				"warn_ledgers": 200,
				"critical_ledgers": 20
			},
			"testnet": {
				"rpc_url": "https://testnet.example.com"
			}
		}
	}`

	t.Run("profile overrides top-level file keys and defaults", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", configContent)
		cfg, err := config.LoadWithProfile(path, "mainnet")
		require.NoError(t, err)

		// Profile overrides
		assert.Equal(t, "https://mainnet.example.com", cfg.RPCURL)
		assert.Equal(t, "Public Global Stellar Network ; September 2015", cfg.NetworkPassphrase)
		assert.EqualValues(t, 200, cfg.WarnLedgers)
		assert.EqualValues(t, 20, cfg.CriticalLedgers)

		// Top-level file keys inherited when not overridden by profile
		assert.Equal(t, ":8081", cfg.HTTPAddr)
		assert.Equal(t, "info", cfg.LogLevel)
		assert.Equal(t, 10*time.Second, cfg.Timeout)

		// Defaults inherited when absent from both top-level and profile
		assert.Equal(t, config.DefaultSourceAccount, cfg.SourceAccount)
	})

	t.Run("env overrides profile", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", configContent)
		t.Setenv(config.EnvRPCURL, "https://env.example.com")
		t.Setenv(config.EnvWarnLedgers, "300")

		cfg, err := config.LoadWithProfile(path, "mainnet")
		require.NoError(t, err)

		// Environment wins over profile
		assert.Equal(t, "https://env.example.com", cfg.RPCURL)
		assert.EqualValues(t, 300, cfg.WarnLedgers)

		// Profile keys not set in env remain
		assert.Equal(t, "Public Global Stellar Network ; September 2015", cfg.NetworkPassphrase)
		assert.EqualValues(t, 20, cfg.CriticalLedgers)
	})

	t.Run("profile selected via SOROPROBE_PROFILE", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", configContent)
		t.Setenv(config.EnvProfile, "mainnet")

		cfg, err := config.Load(path)
		require.NoError(t, err)
		assert.Equal(t, "https://mainnet.example.com", cfg.RPCURL)
		assert.Equal(t, "Public Global Stellar Network ; September 2015", cfg.NetworkPassphrase)
	})

	t.Run("YAML profile support", func(t *testing.T) {
		yamlContent := `
rpc_url: https://top-yaml.example.com
warn_ledgers: 100
critical_ledgers: 10
profiles:
  custom:
    rpc_url: https://custom-yaml.example.com
    warn_ledgers: 500
`
		path := writeConfigFile(t, "soroprobe.yaml", yamlContent)
		cfg, err := config.LoadWithProfile(path, "custom")
		require.NoError(t, err)
		assert.Equal(t, "https://custom-yaml.example.com", cfg.RPCURL)
		assert.EqualValues(t, 500, cfg.WarnLedgers)
		assert.EqualValues(t, 10, cfg.CriticalLedgers)
	})

	t.Run("unknown profile lists defined profiles", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", configContent)
		_, err := config.LoadWithProfile(path, "unknown")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown profile "unknown"`)
		assert.Contains(t, err.Error(), "mainnet, testnet")
	})

	t.Run("unknown profile when no profiles defined", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", `{"rpc_url":"https://example.com"}`)
		_, err := config.LoadWithProfile(path, "missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown profile "missing"`)
		assert.Contains(t, err.Error(), "no profiles defined")
	})
}

func TestProfileThresholdOverridesMergeInsteadOfReplace(t *testing.T) {
	// A profile that sets only "data" must not erase the file's "instance"
	// and "code" overrides: applyValues used to assign the whole
	// ThresholdOverrides struct, so the profile's partial value replaced the
	// file's complete one instead of layering on top of it.
	configContent := `{
		"thresholds": {
			"instance": {"warn": 1000, "critical": 100},
			"code": {"warn": 2000, "critical": 200}
		},
		"profiles": {
			"strict": {
				"thresholds": {
					"data": {"warn": 3000, "critical": 300}
				}
			},
			"relaxed": {
				"thresholds": {
					"instance": {"warn": 9000}
				}
			}
		}
	}`

	t.Run("profile setting only data keeps the file's instance and code", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", configContent)
		cfg, err := config.LoadWithProfile(path, "strict")
		require.NoError(t, err)

		require.NotNil(t, cfg.ThresholdOverrides.Instance)
		assert.EqualValues(t, 1000, *cfg.ThresholdOverrides.Instance.Warn)
		assert.EqualValues(t, 100, *cfg.ThresholdOverrides.Instance.Critical)

		require.NotNil(t, cfg.ThresholdOverrides.Code)
		assert.EqualValues(t, 2000, *cfg.ThresholdOverrides.Code.Warn)
		assert.EqualValues(t, 200, *cfg.ThresholdOverrides.Code.Critical)

		require.NotNil(t, cfg.ThresholdOverrides.Data)
		assert.EqualValues(t, 3000, *cfg.ThresholdOverrides.Data.Warn)
		assert.EqualValues(t, 300, *cfg.ThresholdOverrides.Data.Critical)
	})

	t.Run("profile setting only instance.warn keeps the file's instance.critical", func(t *testing.T) {
		path := writeConfigFile(t, "soroprobe.json", configContent)
		cfg, err := config.LoadWithProfile(path, "relaxed")
		require.NoError(t, err)

		require.NotNil(t, cfg.ThresholdOverrides.Instance)
		assert.EqualValues(t, 9000, *cfg.ThresholdOverrides.Instance.Warn)
		assert.EqualValues(t, 100, *cfg.ThresholdOverrides.Instance.Critical,
			"the profile only set warn; critical must still come from the file")

		require.NotNil(t, cfg.ThresholdOverrides.Code)
		assert.EqualValues(t, 2000, *cfg.ThresholdOverrides.Code.Warn)
	})
}

func TestLoadWithProfileEdgeCases(t *testing.T) {
	// Table-driven edge cases: empty input, invalid input, and boundary values.
	tests := []struct {
		name        string
		setup       func(t *testing.T) (path string, profile string)
		wantErr     string
		validateCfg func(t *testing.T, cfg config.Config)
	}{
		{
			name: "empty path with profile requested and no config file present",
			setup: func(t *testing.T) (string, string) {
				t.Helper()
				t.Chdir(t.TempDir())
				return "", "staging"
			},
			wantErr: `profile "staging" requested but no config file found`,
		},
		{
			name: "invalid input with unparseable timeout duration in profile",
			setup: func(t *testing.T) (string, string) {
				t.Helper()
				content := `{
					"profiles": {
						"bad_timeout": {
							"timeout": "not-a-valid-duration"
						}
					}
				}`
				return writeConfigFile(t, "soroprobe.json", content), "bad_timeout"
			},
			wantErr: "timeout: time: invalid duration",
		},
		{
			name: "boundary values in profile zero out ledgers and timeout",
			setup: func(t *testing.T) (string, string) {
				t.Helper()
				content := `{
					"warn_ledgers": 100,
					"critical_ledgers": 10,
					"timeout": "15s",
					"profiles": {
						"zero_boundary": {
							"warn_ledgers": 0,
							"critical_ledgers": 0,
							"timeout": "0s"
						}
					}
				}`
				return writeConfigFile(t, "soroprobe.json", content), "zero_boundary"
			},
			validateCfg: func(t *testing.T, cfg config.Config) {
				t.Helper()
				assert.EqualValues(t, 0, cfg.WarnLedgers)
				assert.EqualValues(t, 0, cfg.CriticalLedgers)
				assert.Zero(t, cfg.Timeout)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path, profile := tt.setup(t)
			cfg, err := config.LoadWithProfile(path, profile)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			} else {
				require.NoError(t, err)
				if tt.validateCfg != nil {
					tt.validateCfg(t, cfg)
				}
			}
		})
	}
}

func TestLogFileCannotSetTheAPIToken(t *testing.T) {
	// The token is a secret, so the config file cannot carry one: an
	// "api_token" key is ignored rather than honored, and the operator is
	// pointed at the environment instead.
	path := writeConfig(t, `{"api_token": "file-issued-token-abcdef"}`)

	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Empty(t, cfg.APIToken)
}

func TestLoadFileFoundViaEnvVar(t *testing.T) {
	path := writeConfig(t, `{"rpc_url":"https://from-env-file.example.com"}`)
	t.Setenv(config.EnvConfigFile, path)

	cfg, err := config.Load("")
	require.NoError(t, err)
	assert.Equal(t, "https://from-env-file.example.com", cfg.RPCURL)
}

func TestEnvOverridesFile(t *testing.T) {
	path := writeConfig(t, `{"rpc_url":"https://from-file.example.com","log_level":"debug"}`)
	t.Setenv(config.EnvRPCURL, "https://from-env.example.com")

	cfg, err := config.Load(path)
	require.NoError(t, err)

	assert.Equal(t, "https://from-env.example.com", cfg.RPCURL, "env must win over the file")
	assert.Equal(t, "debug", cfg.LogLevel, "keys not set in env keep the file value")
}

func TestEnvVarsAreRead(t *testing.T) {
	t.Setenv(config.EnvRPCURL, "https://rpc.example.com")
	t.Setenv(config.EnvNetworkPassphrase, "Public Global Stellar Network ; September 2015")
	t.Setenv(config.EnvSourceAccount, "GAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAWHF")
	t.Setenv(config.EnvHTTPAddr, ":7000")
	t.Setenv(config.EnvCORSOrigins, "https://dashboard.example, https://admin.example")
	t.Setenv(config.EnvLogLevel, "warn")
	t.Setenv(config.EnvLogFormat, "json")
	t.Setenv(config.EnvAPIToken, "0123456789abcdef")
	t.Setenv(config.EnvTimeout, "90s")
	t.Setenv(config.EnvWarnLedgers, "500")
	t.Setenv(config.EnvCriticalLedgers, "50")
	t.Setenv(config.EnvABIFile, "/path/to/abi.json")
	t.Chdir(t.TempDir())

	cfg, err := config.Load("")
	require.NoError(t, err)

	assert.Equal(t, "https://rpc.example.com", cfg.RPCURL)
	assert.Equal(t, ":7000", cfg.HTTPAddr)
	assert.Equal(t, []string{"https://dashboard.example", "https://admin.example"}, cfg.CORSOrigins)
	assert.Equal(t, "warn", cfg.LogLevel)
	assert.Equal(t, "json", cfg.LogFormat)
	assert.Equal(t, "0123456789abcdef", cfg.APIToken)
	assert.Equal(t, 90*time.Second, cfg.Timeout)
	assert.EqualValues(t, 500, cfg.WarnLedgers)
	assert.EqualValues(t, 50, cfg.CriticalLedgers)
	assert.Equal(t, "/path/to/abi.json", cfg.ABIFile)
	require.NoError(t, cfg.Validate())
}

func TestEmptyEnvVarClearsStringSetting(t *testing.T) {
	// An exported-but-empty string variable clears a value from the file.
	t.Setenv(config.EnvRPCURL, "")
	t.Chdir(t.TempDir())

	cfg, err := config.Load("")
	require.NoError(t, err)
	assert.Empty(t, cfg.RPCURL)
}

func TestLoadRejectsMalformedInput(t *testing.T) {
	t.Run("bad json", func(t *testing.T) {
		_, err := config.Load(writeConfig(t, `{not json`))
		require.Error(t, err)
	})

	t.Run("bad duration in file", func(t *testing.T) {
		_, err := config.Load(writeConfig(t, `{"timeout":"soon"}`))
		require.Error(t, err)
	})

	t.Run("bad duration in env", func(t *testing.T) {
		t.Setenv(config.EnvTimeout, "soon")
		t.Chdir(t.TempDir())
		_, err := config.Load("")
		require.Error(t, err)
	})

	t.Run("non-numeric ledger threshold", func(t *testing.T) {
		t.Setenv(config.EnvWarnLedgers, "lots")
		t.Chdir(t.TempDir())
		_, err := config.Load("")
		require.Error(t, err)
	})
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*config.Config)
		wantErr string
	}{
		{"empty rpc url", func(c *config.Config) { c.RPCURL = "" }, "rpc url is required"},
		{"rpc url without scheme", func(c *config.Config) { c.RPCURL = "rpc.example.com" }, "http://"},
		{"empty passphrase", func(c *config.Config) { c.NetworkPassphrase = "" }, "passphrase is required"},
		{"source account not a key", func(c *config.Config) { c.SourceAccount = "nope" }, "not a valid ed25519 public key"},
		{
			// A secret key would work as a string but must be refused: SoroProbe
			// never needs one and accepting it invites users to paste one in.
			"secret key rejected as source account",
			func(c *config.Config) {
				c.SourceAccount = "SAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
			},
			"not a valid ed25519 public key",
		},
		{"contract address rejected as source account", func(c *config.Config) {
			c.SourceAccount = "CDLZFC3SYJYDZT7K67VZ75HPJVIEUVNIXF47ZG2FB2RMQQVU2HHGCYSC"
		}, "not a valid ed25519 public key"},
		{"zero timeout", func(c *config.Config) { c.Timeout = 0 }, "timeout must be positive"},
		{"negative timeout", func(c *config.Config) { c.Timeout = -time.Second }, "timeout must be positive"},
		{"critical above warn", func(c *config.Config) { c.WarnLedgers = 10; c.CriticalLedgers = 100 }, "must not exceed"},
		{"per-kind critical above warn", func(c *config.Config) {
			warn, critical := uint32(10), uint32(100)
			c.ThresholdOverrides.Code = &health.ThresholdOverride{Warn: &warn, Critical: &critical}
		}, "code critical threshold"},
		{"unknown log level", func(c *config.Config) { c.LogLevel = "chatty" }, "unknown log level"},
		{"unknown log format", func(c *config.Config) { c.LogFormat = "xml" }, "unknown log format"},
		{
			// A token short enough to guess is no better than none, so the
			// server must refuse to start with one.
			"short api token",
			func(c *config.Config) { c.APIToken = "0123456789abcdef"[:config.MinAPITokenLength-1] },
			"use at least",
		},
		{"sorovault url without scheme", func(c *config.Config) { c.SoroVaultURL = "localhost:8080" }, "sorovault url"},
		{"both sorovault and abi-file", func(c *config.Config) {
			c.SoroVaultURL = "http://localhost:8080"
			c.ABIFile = "abi.json"
		}, "giving both --abi-file and --sorovault-url is an error"},
		{"cors origin without scheme", func(c *config.Config) {
			c.CORSOrigins = []string{"example.com"}
		}, "must start with http:// or https://"},
		{"cors origin with trailing slash", func(c *config.Config) {
			c.CORSOrigins = []string{"https://example.com/"}
		}, "must be scheme://host"},
		{"cors origin with a path", func(c *config.Config) {
			c.CORSOrigins = []string{"https://example.com/app"}
		}, "must be scheme://host"},
		{"cors origin with a query string", func(c *config.Config) {
			c.CORSOrigins = []string{"https://example.com?x=1"}
		}, "must be scheme://host"},
		{"cors origin with credentials", func(c *config.Config) {
			c.CORSOrigins = []string{"https://user:pass@example.com"}
		}, "must be scheme://host"},
		{"cors origin not a URL at all", func(c *config.Config) {
			c.CORSOrigins = []string{"   "}
		}, "must start with http:// or https://"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Default()
			tt.mutate(&cfg)

			err := cfg.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestValidateAcceptsALongEnoughAPIToken(t *testing.T) {
	cfg := config.Default()
	cfg.APIToken = strings.Repeat("a", config.MinAPITokenLength)
	assert.NoError(t, cfg.Validate())

	cfg.APIToken = ""
	assert.NoError(t, cfg.Validate(), "no token configured keeps the API open, which is valid")
}

func TestValidateAcceptsWellFormedCORSOrigins(t *testing.T) {
	cfg := config.Default()
	cfg.CORSOrigins = []string{"https://dashboard.example", "http://localhost:3000"}
	assert.NoError(t, cfg.Validate())
}

func TestValidateAllowsEqualThresholds(t *testing.T) {
	cfg := config.Default()
	cfg.WarnLedgers = 100
	cfg.CriticalLedgers = 100
	assert.NoError(t, cfg.Validate())
}

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		in   string
		want slog.Level
	}{
		{"debug", slog.LevelDebug},
		{"DEBUG", slog.LevelDebug},
		{" info ", slog.LevelInfo},
		{"", slog.LevelInfo},
		{"warn", slog.LevelWarn},
		{"warning", slog.LevelWarn},
		{"error", slog.LevelError},
	}

	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := config.ParseLogLevel(tt.in)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	_, err := config.ParseLogLevel("chatty")
	assert.Error(t, err)
}

func BenchmarkParseLogLevel(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = config.ParseLogLevel("debug")
	}
}

func TestLoadInspectCacheTTL(t *testing.T) {
	path := writeConfig(t, `{"inspect_cache_ttl":"5s"}`)

	cfg, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, cfg.InspectCacheTTL)
	assert.NoError(t, cfg.Validate())
}

func TestEnvInspectCacheTTL(t *testing.T) {
	t.Setenv(config.EnvInspectCacheTTL, "3s")
	t.Chdir(t.TempDir())

	cfg, err := config.Load("")
	require.NoError(t, err)
	assert.Equal(t, 3*time.Second, cfg.InspectCacheTTL)
	assert.NoError(t, cfg.Validate())
}

func TestLoadRejectsMalformedInspectCacheTTL(t *testing.T) {
	_, err := config.Load(writeConfig(t, `{"inspect_cache_ttl":"soon"}`))
	require.Error(t, err)
}

func TestValidateRejectsNegativeInspectCacheTTL(t *testing.T) {
	cfg := config.Default()
	cfg.InspectCacheTTL = -time.Second

	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "inspect cache ttl")
}

func TestParseLogFormat(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"text", "text"},
		{"TEXT", "text"},
		{"json", "json"},
		{" JSON ", "json"},
		{"", "text"},
	}

	for _, tt := range tests {
		t.Run("["+tt.in+"]", func(t *testing.T) {
			got, err := config.ParseLogFormat(tt.in)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}

	// An unknown format is rejected, and the error names the accepted values
	// so the operator does not have to go looking for them.
	_, err := config.ParseLogFormat("yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "text")
	assert.Contains(t, err.Error(), "json")
}

func BenchmarkParseLogFormat(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = config.ParseLogFormat("json")
	}
}

func TestLoggerJSONEmitsParseableLines(t *testing.T) {
	// The point of JSON mode is that a CI log aggregator can filter on
	// fields — contract, status — instead of regex-parsing the text handler's
	// output, so every line has to decode as a JSON object on its own.
	cfg := config.Default()
	cfg.LogFormat = "json"

	var buf bytes.Buffer
	log := cfg.Logger(&buf)
	log.Info("simulated", "contract", "CDLZ", "status", "success")
	log.Error("rpc unreachable", "url", "https://rpc.example.com")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 2, "one object per line, no wrapping")

	var first, second map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &first), "line was: %s", lines[0])
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &second), "line was: %s", lines[1])

	assert.Equal(t, "simulated", first["msg"])
	assert.Equal(t, "CDLZ", first["contract"])
	assert.Equal(t, "success", first["status"])
	assert.Equal(t, "INFO", first["level"])
	assert.NotEmpty(t, first["time"])

	assert.Equal(t, "rpc unreachable", second["msg"])
	assert.Equal(t, "ERROR", second["level"])
}

func TestLoggerDefaultsToText(t *testing.T) {
	cfg := config.Default()

	var buf bytes.Buffer
	log := cfg.Logger(&buf)
	log.Info("inspected", "contract", "CDLZ")

	// The text handler's key=value shape, not a JSON object.
	assert.Contains(t, buf.String(), "msg=inspected")
	assert.Contains(t, buf.String(), "contract=CDLZ")
	assert.NotContains(t, buf.String(), `"msg"`)
}

func TestLoggerHonoursLogLevel(t *testing.T) {
	cfg := config.Default()
	cfg.LogFormat = "json"
	cfg.LogLevel = "error"

	var buf bytes.Buffer
	log := cfg.Logger(&buf)
	log.Info("suppressed")
	log.Error("kept")

	assert.NotContains(t, buf.String(), "suppressed")
	assert.Contains(t, buf.String(), "kept")
}

func TestConfigMarshalsAndUnmarshals(t *testing.T) {
	t.Parallel()

	// Every serialized field carries a distinct non-zero value, so a wrong tag
	// or type cannot hide behind a zero. CORSOrigins, APIToken and
	// SoroForgeToken are json:"-" by design — they are secrets or
	// environment-only settings — so they stay unset and take no part in the
	// comparison.
	warn := uint32(700)
	critical := uint32(70)
	original := config.Config{
		RPCURL:                 "https://rpc.example.org",
		NetworkPassphrase:      "Example Network ; 2026",
		SourceAccount:          config.DefaultSourceAccount,
		HTTPAddr:               "127.0.0.1:9090",
		HTTPRateLimitPerMinute: 120,
		HTTPRateLimitBurst:     20,
		HTTPTrustForwardedFor:  true,
		HTTPTLSCert:            "/etc/soroprobe/cert.pem",
		HTTPTLSKey:             "/etc/soroprobe/key.pem",
		LogLevel:               "debug",
		LogFormat:              "json",
		Timeout:                45 * time.Second,
		WarnLedgers:            1_000,
		CriticalLedgers:        100,
		ThresholdOverrides: health.ThresholdOverrides{
			Instance: &health.ThresholdOverride{Warn: &warn},
			Code:     &health.ThresholdOverride{Critical: &critical},
			Data:     &health.ThresholdOverride{Warn: &warn, Critical: &critical},
		},
		SoroVaultURL:    "http://sorovault.example.org",
		InspectCacheTTL: 4 * time.Second,
		BaseFee:         200,
	}

	data, err := json.Marshal(original)
	require.NoError(t, err)

	var decoded config.Config
	require.NoError(t, json.Unmarshal(data, &decoded))

	assert.Equal(t, original, decoded)
}

func TestLoadEdgeCases(t *testing.T) {
	t.Run("empty file gives defaults", func(t *testing.T) {
		cfg, err := config.Load(writeConfig(t, ""))
		require.NoError(t, err)
		assert.Equal(t, config.Default(), cfg)
	})

	t.Run("whitespace-only file gives defaults", func(t *testing.T) {
		cfg, err := config.Load(writeConfig(t, "   \n\t  "))
		require.NoError(t, err)
		assert.Equal(t, config.Default(), cfg)
	})

	t.Run("empty JSON object gives defaults", func(t *testing.T) {
		cfg, err := config.Load(writeConfig(t, `{}`))
		require.NoError(t, err)
		assert.Equal(t, config.Default(), cfg)
	})

	t.Run("truncated JSON is rejected", func(t *testing.T) {
		_, err := config.Load(writeConfig(t, `{"rpc_url": "https://rpc.example.com"`))
		require.Error(t, err)
	})

	t.Run("wrong field type is rejected", func(t *testing.T) {
		_, err := config.Load(writeConfig(t, `{"timeout": 5}`))
		require.Error(t, err)
	})
}
