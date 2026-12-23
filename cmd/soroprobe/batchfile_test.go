package main

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/soroworks/soroprobe/internal/stellar/stellartest"
)

const (
	checkJSON = `{"checks": [{"name": "token", "contract_id": "CDLZ", "function": "decimals"}]}`
	checkYAML = "checks:\n  - name: token\n    contract_id: CDLZ\n    function: decimals\n"

	simulateJSON = `{"calls": [{"name": "token", "contract_id": "CDLZ", "function": "decimals", "args": ["u32:1"]}]}`
	simulateYAML = "calls:\n  - name: token\n    contract_id: CDLZ\n    function: decimals\n    args: [u32:1]\n"
)

func TestReadSimulateBatchAcceptsJSONAndYAML(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		file string
		path string
		body string
	}{
		{"json on stdin", "", "-", simulateJSON},
		{"json file", "calls.json", "", simulateJSON},
		{"yaml file", "calls.yaml", "", simulateYAML},
		{"yml file", "calls.yml", "", simulateYAML},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := tt.path
			if tt.file != "" {
				path = writeTempFile(t, tt.file, tt.body)
			}

			req, err := readSimulateBatch(strings.NewReader(tt.body), path)
			require.NoError(t, err)
			require.Len(t, req.Calls, 1)
			assert.Equal(t, "token", req.Calls[0].Name)
			assert.Equal(t, "CDLZ", req.Calls[0].ContractID)
			assert.Equal(t, "decimals", req.Calls[0].Function)
			assert.Equal(t, []string{"u32:1"}, req.Calls[0].Args)
		})
	}
}

func TestReadSimulateBatchPicksTheParserFromTheExtension(t *testing.T) {
	t.Parallel()

	// A YAML body is only YAML when the extension says so. Guessing at the
	// content would hide a mistyped filename instead of reporting it.
	for _, name := range []string{"calls.txt", "calls.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			path := writeTempFile(t, name, simulateYAML)
			_, err := readSimulateBatch(strings.NewReader(""), path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "read simulation file")
		})
	}

	// An extension-less stdin stream stays JSON, as it always was.
	_, err := readSimulateBatch(strings.NewReader(simulateYAML), "-")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read simulation file")
}

func TestReadSimulateBatchRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		body   string
		wantIn string
	}{
		{"json", `{"calls": [{"contract_id": "CDLZ", "fn": "decimals"}]}`, `unknown field "fn"`},
		{"yaml", "calls:\n  - contract_id: CDLZ\n    fn: decimals\n", "field fn not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := writeTempFile(t, "calls."+tt.name, tt.body)
			_, err := readSimulateBatch(strings.NewReader(""), path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "read simulation file")
			assert.Contains(t, err.Error(), tt.wantIn)
		})
	}
}

func TestReadSimulateBatchRejectsMalformedInput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		file string
		body string
	}{
		{"truncated json", "calls.json", `{"calls": [`},
		{"empty json", "calls.json", ""},
		{"empty yaml", "calls.yaml", ""},
		{"broken yaml", "calls.yaml", "calls: [\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			path := writeTempFile(t, tt.file, tt.body)
			_, err := readSimulateBatch(strings.NewReader(""), path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "read simulation file")
		})
	}
}

// TestBatchFilesRejectTrailingData runs the same trailing-content matrix
// through both --file readers, since they share the decoder.
func TestBatchFilesRejectTrailingData(t *testing.T) {
	t.Parallel()

	readers := []struct {
		name   string
		prefix string
		read   func(io.Reader, string) error
		json   string
		yaml   string
	}{
		{
			name:   "check --file",
			prefix: "read check file",
			read:   func(r io.Reader, path string) error { _, err := readBatch(r, path); return err },
			json:   checkJSON,
			yaml:   checkYAML,
		},
		{
			name:   "simulate --file",
			prefix: "read simulation file",
			read:   func(r io.Reader, path string) error { _, err := readSimulateBatch(r, path); return err },
			json:   simulateJSON,
			yaml:   simulateYAML,
		},
	}

	tests := []struct {
		name     string
		file     string
		body     func(jsonDoc, yamlDoc string) string
		wantErr  bool
		trailing bool
	}{
		{
			name: "a single json document is accepted",
			file: "batch.json",
			body: func(j, _ string) string { return j },
		},
		{
			name: "json trailing whitespace is accepted",
			file: "batch.json",
			body: func(j, _ string) string { return j + "\n\n\t  \n" },
		},
		{
			name:    "a second json document is rejected",
			file:    "batch.json",
			body:    func(j, _ string) string { return j + j },
			wantErr: true, trailing: true,
		},
		{
			name:    "a trailing json value is rejected",
			file:    "batch.json",
			body:    func(j, _ string) string { return j + " 42" },
			wantErr: true, trailing: true,
		},
		{
			name:    "a stray closing brace is rejected",
			file:    "batch.json",
			body:    func(j, _ string) string { return j + "}" },
			wantErr: true, trailing: true,
		},
		{
			name:    "trailing garbage is rejected",
			file:    "batch.json",
			body:    func(j, _ string) string { return j + " nope" },
			wantErr: true, trailing: true,
		},
		{
			name:    "malformed json is rejected",
			file:    "batch.json",
			body:    func(_, _ string) string { return `{"checks": [}` },
			wantErr: true,
		},
		{
			name: "a single yaml document is accepted",
			file: "batch.yaml",
			body: func(_, y string) string { return y },
		},
		{
			name: "yaml trailing whitespace and comments are accepted",
			file: "batch.yaml",
			body: func(_, y string) string { return y + "\n\n# trailing comment\n" },
		},
		{
			name:    "a second yaml document is rejected",
			file:    "batch.yaml",
			body:    func(_, y string) string { return y + "---\n" + y },
			wantErr: true, trailing: true,
		},
		{
			// YAML rejects the stray brace while still parsing the first
			// document, so the message is a syntax error rather than a
			// trailing-data report. Either way the file is refused.
			name:    "a stray closing brace in yaml is rejected",
			file:    "batch.yaml",
			body:    func(_, y string) string { return y + "}\n" },
			wantErr: true,
		},
		{
			name:    "malformed yaml is rejected",
			file:    "batch.yaml",
			body:    func(_, _ string) string { return "checks: [\n" },
			wantErr: true,
		},
	}

	for _, r := range readers {
		for _, tt := range tests {
			t.Run(r.name+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				path := writeTempFile(t, tt.file, tt.body(r.json, r.yaml))
				err := r.read(strings.NewReader(""), path)
				if !tt.wantErr {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				assert.Contains(t, err.Error(), r.prefix)
				if tt.trailing {
					assert.Contains(t, err.Error(), "trailing data")
				}
			})
		}
	}
}

func TestBatchFilesRejectTrailingDataOnStdin(t *testing.T) {
	t.Parallel()

	_, err := readBatch(strings.NewReader(checkJSON+checkJSON), "-")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trailing data")

	_, err = readSimulateBatch(strings.NewReader(simulateJSON+" 42"), "-")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trailing data")
}

func TestReadBaselineRejectsTrailingData(t *testing.T) {
	t.Parallel()

	valid := `{"contract_id": "CDLZ", "function": "decimals", "cost": {}}`
	path := writeTempFile(t, "baseline.json", valid)
	baseline, err := readBaseline(path)
	require.NoError(t, err)
	assert.Equal(t, "CDLZ", baseline.ContractID)
	assert.Equal(t, "decimals", baseline.Function)

	for _, body := range []string{valid + valid, valid + "}", valid + " 42"} {
		path = writeTempFile(t, "baseline.json", body)
		_, err = readBaseline(path)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parse baseline")
	}
}

func TestSimulateFileRunsYAMLCalls(t *testing.T) {
	fake := stellartest.NewFake(t)
	path := writeTempFile(t, "calls.yaml",
		"calls:\n  - name: token\n    contract_id: "+stellartest.SACContract+"\n    function: decimals\n")

	out, err := runWithFake(t, fake, "simulate", "--file", path)
	require.NoError(t, err)
	assert.Contains(t, out, "token")
	assert.Contains(t, out, "NAME")
}

func TestCheckFileRunsYAMLChecks(t *testing.T) {
	fake := stellartest.NewFake(t)
	path := writeTempFile(t, "checks.yaml",
		"checks:\n  - name: token\n    contract_id: "+stellartest.SACContract+"\n    function: decimals\n")

	out, err := runWithFake(t, fake, "check", "--file", path)
	require.NoError(t, err)
	assert.Contains(t, out, "token")
}

func TestCheckFileRejectsTrailingData(t *testing.T) {
	fake := stellartest.NewFake(t)
	path := writeTempFile(t, "checks.json",
		`{"checks": [{"contract_id": "`+stellartest.SACContract+`", "function": "decimals"}]}{"checks": []}`)

	_, err := runWithFake(t, fake, "check", "--file", path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trailing data")
}
