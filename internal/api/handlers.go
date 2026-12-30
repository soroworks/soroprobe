package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stellar/go-stellar-sdk/strkey"

	"github.com/soroworks/soroprobe/internal/abi"
	"github.com/soroworks/soroprobe/internal/health"
	"github.com/soroworks/soroprobe/internal/probe"
)

// maxBodyBytes caps request bodies; these payloads are tiny.
const maxBodyBytes = 64 << 10

// handleLiveness reports that the process is up. It deliberately does not call
// out to the network, so that a liveness probe does not fail because an
// upstream RPC endpoint is briefly unavailable.
func (s *Server) handleLiveness(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handleReadiness reports whether this instance can answer queries: unlike
// /healthz, it calls the configured RPC endpoint, which must report healthy
// and serve the configured network. An orchestrator uses it to take an
// instance out of rotation while its upstream is down — the reason for the
// split is that a liveness probe must not restart the process for an RPC
// blip.
func (s *Server) handleReadiness(w http.ResponseWriter, r *http.Request) {
	// The answer describes live upstream state, so neither an intermediary
	// nor a browser may serve a stale copy. (The few-second reuse lives in
	// the server, below, and is what keeps probes off the RPC endpoint.)
	w.Header().Set("Cache-Control", "no-store")

	if err, ok := s.cachedReadiness(); ok {
		s.writeReadiness(w, err)
		return
	}

	// singleflight.Do collapses every request that arrives while the cache is
	// stale into the one RPC call already in flight, instead of each making
	// its own: a cache expiry under load must not multiply RPC traffic.
	errVal, _, _ := s.readySingleflight.Do("ready", func() (any, error) {
		err := s.prober.Ready(r.Context(), s.networkPassphrase)

		s.readyMu.Lock()
		s.readyErr, s.readyAt, s.readySet = err, time.Now(), true
		s.readyMu.Unlock()

		return err, nil
	})
	err, _ := errVal.(error)

	s.writeReadiness(w, err)
}

// cachedReadiness returns the last readiness result while it is fresh, so
// frequent probes do not multiply RPC traffic. Failures are cached too: an
// orchestrator probing every second must not turn an RPC outage into an
// outage of its own.
func (s *Server) cachedReadiness() (error, bool) {
	s.readyMu.Lock()
	defer s.readyMu.Unlock()
	if !s.readySet || time.Since(s.readyAt) >= s.readinessTTL {
		return nil, false
	}
	return s.readyErr, true
}

// writeReadiness renders a readiness result: 200 when the RPC endpoint is
// ready, 503 otherwise. The reason is a fixed, classified string rather than
// err.Error(): the underlying error can carry the RPC URL (with any API key
// embedded in it) or the two network passphrases being compared, and neither
// belongs in an unauthenticated HTTP response nor, since both are read from
// this same error value with no way to split one from the other, in a log
// line either. The classification itself is logged in its place.
func (s *Server) writeReadiness(w http.ResponseWriter, err error) {
	if err == nil {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		return
	}
	reason := readinessReason(err)
	s.log.Warn("readiness check failed", "reason", reason)
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{
		"status": "unready",
		"reason": reason,
	})
}

// readinessReason maps a Ready error to a fixed, safe-to-expose reason. It
// never returns the error's own text, which may carry an RPC URL or API key.
func readinessReason(err error) string {
	switch {
	case errors.Is(err, probe.ErrRPCUnhealthy):
		return "rpc unhealthy"
	case errors.Is(err, probe.ErrWrongNetwork):
		return "wrong network"
	case errors.Is(err, probe.ErrRPCUnreachable):
		return "rpc unreachable"
	default:
		return "not ready"
	}
}

// simulateBody is the POST /v1/simulate payload.
type simulateBody struct {
	ContractID string   `json:"contract_id"`
	Function   string   `json:"function"`
	Args       []string `json:"args"`
	// Baseline is a saved simulation report to compare the cost against.
	// It has the shape a --json report has.
	Baseline *probe.Baseline `json:"baseline,omitempty"`
	// MaxIncreasePercent is the largest tolerated percentage increase in any
	// cost figure. It only has an effect alongside a baseline.
	MaxIncreasePercent *float64 `json:"max_increase_percent,omitempty"`
	// Source is the existing account ("G...") to simulate as, as --source.
	Source string `json:"source,omitempty"`
	// Decimals formats integer return values as token amounts, as --decimals.
	Decimals *int `json:"decimals,omitempty"`
	// HeadroomPercent and Trace were documented in openapi.json but rejected
	// as unknown fields; they mirror --headroom and --trace.
	HeadroomPercent float64 `json:"headroom_percent,omitempty"`
	Trace           bool    `json:"trace,omitempty"`
}

// maxSimulateDecimals bounds decimals. The largest Soroban integer, a u256,
// has 78 digits, so more decimals than that only pads zeros, and the
// formatter pads one digit at a time: an unbounded value from the network
// would let a single request spend quadratic CPU.
const maxSimulateDecimals = 77

// validate rejects option values the prober would otherwise turn into an
// upstream (502) error or silently ignore.
func (b simulateBody) validate() error {
	if b.Source != "" {
		if strkey.IsValidEd25519SecretSeed(strings.TrimSpace(b.Source)) {
			return probe.ErrSecretKey
		}
		if !strkey.IsValidEd25519PublicKey(strings.TrimSpace(b.Source)) {
			return fmt.Errorf("source must be an account address (G...), got %q", b.Source)
		}
	}
	if b.Decimals != nil && (*b.Decimals < 0 || *b.Decimals > maxSimulateDecimals) {
		return fmt.Errorf("decimals must be between 0 and %d, got %d", maxSimulateDecimals, *b.Decimals)
	}
	if math.IsNaN(b.HeadroomPercent) || b.HeadroomPercent < 0 || b.HeadroomPercent > 100 {
		return fmt.Errorf("headroom_percent must be between 0 and 100, got %v", b.HeadroomPercent)
	}
	return nil
}

// maxAPIBatchChecks is lower than probe.MaxBatchChecks because the whole
// request shares one deadline (Options.Timeout, 60s by default) and checks
// run sequentially, each costing a few RPC round trips. Larger batches
// belong in the CLI, or split across requests.
const maxAPIBatchChecks = 20

// maxRPCEventsLimit matches the maximum pagination limit accepted by the
// upstream RPC getEvents endpoint.
const maxRPCEventsLimit = 200

// handleChecks serves POST /v1/checks: several checks in one request.
func (s *Server) handleChecks(w http.ResponseWriter, r *http.Request) {
	var body probe.BatchRequest
	if err := decodeJSONRequest(w, r, &body); err != nil {
		s.writeError(w, r, requestBodyStatus(err), fmt.Errorf("invalid request body: %w", err))
		return
	}
	if len(body.Checks) > maxAPIBatchChecks {
		s.writeError(w, r, http.StatusBadRequest, fmt.Errorf(
			"%d checks exceeds the per-request limit of %d; split the batch or use `soroprobe check --file`",
			len(body.Checks), maxAPIBatchChecks))
		return
	}

	result, err := s.prober.CheckBatch(r.Context(), body)
	if err != nil {
		s.writeError(w, r, statusForError(err), err)
		return
	}

	// As with a single check, an unhealthy contract — or one that could not
	// be checked — is reported in the body ("ok", "errored") with a 200.
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleSimulate(w http.ResponseWriter, r *http.Request) {
	var body simulateBody
	if err := decodeJSONRequest(w, r, &body); err != nil {
		s.writeError(w, r, requestBodyStatus(err), fmt.Errorf("invalid request body: %w", err))
		return
	}
	if body.ContractID == "" || body.Function == "" {
		s.writeError(w, r, http.StatusBadRequest, errors.New("contract_id and function are required"))
		return
	}
	if err := body.validate(); err != nil {
		s.writeError(w, r, http.StatusBadRequest, err)
		return
	}

	result, err := s.prober.Simulate(r.Context(), probe.SimulateRequest{
		ContractID:         body.ContractID,
		Function:           body.Function,
		Args:               body.Args,
		Baseline:           body.Baseline,
		MaxIncreasePercent: body.MaxIncreasePercent,
		Source:             body.Source,
		Decimals:           body.Decimals,
		HeadroomPercent:    body.HeadroomPercent,
		Trace:              body.Trace,
	})
	if err != nil {
		s.writeError(w, r, statusForError(err), err)
		return
	}

	// A simulation that the contract rejects is a valid, fully-formed answer,
	// so it is still 200. Callers read the "success" field.
	writeJSON(w, http.StatusOK, result)
}

func decodeJSONRequest(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("request body contains more than one JSON value")
		}
		return fmt.Errorf("invalid trailing data: %w", err)
	}
	return nil
}

func requestBodyStatus(err error) int {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func (s *Server) handleInspect(w http.ResponseWriter, r *http.Request) {
	durability, err := durabilityParam(r)
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, err)
		return
	}

	estimateExtend, err := estimateExtendParam(r)
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, err)
		return
	}

	result, err := s.prober.Inspect(r.Context(), probe.InspectRequest{
		ContractID:     chi.URLParam(r, "contract"),
		DataKeys:       r.URL.Query()["key"],
		DataDurability: durability,
		EstimateExtend: estimateExtend,
	})
	if err != nil {
		s.writeError(w, r, statusForError(err), err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// estimateExtendParam reads the number of ledgers to price an extension for.
// Zero means no estimate was asked for.
func estimateExtendParam(r *http.Request) (uint32, error) {
	raw := r.URL.Query().Get("estimate_extend")
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("estimate_extend must be a number of ledgers, got %q", raw)
	}
	return uint32(value), nil
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	durability, err := durabilityParam(r)
	if err != nil {
		s.writeError(w, r, http.StatusBadRequest, err)
		return
	}

	query := r.URL.Query()
	if standard := query.Get("standard"); standard != "" {
		if _, err := abi.LookupStandard(standard); err != nil {
			s.writeError(w, r, http.StatusBadRequest, err)
			return
		}
	}
	checkReq := probe.CheckRequest{
		ContractID:     chi.URLParam(r, "contract"),
		Function:       query.Get("fn"),
		Args:           query["arg"],
		Expect:         query.Get("expect"),
		DataKeys:       query["key"],
		DataDurability: durability,
		Standard:       query.Get("standard"),
	}

	if val := query.Get("max_instructions"); val != "" {
		v, err := strconv.ParseUint(val, 10, 32)
		if err != nil {
			s.writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid max_instructions: %w", err))
			return
		}
		u32v := uint32(v) //nolint:gosec // G115: bounded by ParseUint(,10,32)
		checkReq.MaxInstructions = &u32v
	}
	if val := query.Get("max_fee"); val != "" {
		v, err := strconv.ParseInt(val, 10, 64)
		if err != nil {
			s.writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid max_fee: %w", err))
			return
		}
		checkReq.MaxFeeStroops = &v
	}
	if val := query.Get("max_write_bytes"); val != "" {
		v, err := strconv.ParseUint(val, 10, 32)
		if err != nil {
			s.writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid max_write_bytes: %w", err))
			return
		}
		u32v := uint32(v) //nolint:gosec // G115: bounded by ParseUint(,10,32)
		checkReq.MaxWriteBytes = &u32v
	}
	if err := checkOptionParams(query, &checkReq); err != nil {
		s.writeError(w, r, http.StatusBadRequest, err)
		return
	}

	result, err := s.prober.Check(r.Context(), checkReq)
	if err != nil {
		s.writeError(w, r, statusForError(err), err)
		return
	}

	// A failing check is a successful request that reports bad news, so the
	// body is returned with 200 and callers read "ok". Returning 5xx here would
	// conflate an unhealthy contract with a broken service.
	writeJSON(w, http.StatusOK, result)
}

// checkOptionParams reads the check options that POST /v1/checks and the CLI
// already accept: headroom, rent_payer with extend_ledgers, and
// upgradeability. Malformed values are a 400 rather than silently ignored,
// because a typo in a query string would otherwise run a different check
// than the caller asked for and still answer 200.
func checkOptionParams(query url.Values, req *probe.CheckRequest) error {
	if raw := query.Get("headroom"); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		// A call cannot use more than all of a network limit, so anything
		// above 100 could never warn; zero and below mean "not set" to the
		// prober, which would quietly fall back to the default.
		if err != nil || math.IsNaN(v) || v <= 0 || v > 100 {
			return fmt.Errorf("headroom must be a percentage greater than 0 and at most 100, got %q", raw)
		}
		req.HeadroomPercent = v
	}
	if payer := query.Get("rent_payer"); payer != "" {
		if !strkey.IsValidEd25519PublicKey(payer) {
			return fmt.Errorf("rent_payer must be an account address (G...), got %q", payer)
		}
		req.RentPayer = payer
	}
	if raw := query.Get("extend_ledgers"); raw != "" {
		if req.RentPayer == "" {
			return errors.New("extend_ledgers prices the rent_payer extension, so it needs rent_payer")
		}
		v, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || v == 0 {
			return fmt.Errorf("extend_ledgers must be a positive number of ledgers, got %q", raw)
		}
		req.ExtendLedgers = uint32(v) //nolint:gosec // G115: bounded by ParseUint(,10,32)
	}
	if raw := query.Get("upgradeability"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("upgradeability must be true or false, got %q", raw)
		}
		req.Upgradeability = v
	}
	return nil
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	contractID := chi.URLParam(r, "contract")
	if contractID == "" {
		s.writeError(w, r, http.StatusBadRequest, errors.New("contract id is required"))
		return
	}

	opts := probe.EventsOptions{
		Topic:  r.URL.Query().Get("topic"),
		Cursor: r.URL.Query().Get("cursor"),
	}

	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		limit, err := strconv.ParseUint(limitStr, 10, 32)
		if err != nil || limit == 0 || limit > maxRPCEventsLimit {
			s.writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid limit %q", limitStr))
			return
		}
		opts.Limit = uint(limit)
	}

	if startStr := r.URL.Query().Get("start_ledger"); startStr != "" {
		start, err := strconv.ParseUint(startStr, 10, 32)
		if err != nil || start == 0 {
			s.writeError(w, r, http.StatusBadRequest, fmt.Errorf("invalid start_ledger %q", startStr))
			return
		}
		opts.StartLedger = uint32(start)
	}

	res, err := s.prober.Events(r.Context(), contractID, opts)
	if err != nil {
		s.writeError(w, r, statusForError(err), err)
		return
	}

	writeJSON(w, http.StatusOK, res)
}

func durabilityParam(r *http.Request) (health.Durability, error) {
	switch strings.ToLower(r.URL.Query().Get("durability")) {
	case "", "persistent":
		return health.DurabilityPersistent, nil
	case "temporary", "temp":
		return health.DurabilityTemporary, nil
	default:
		return "", fmt.Errorf("unknown durability %q (want persistent or temporary)", r.URL.Query().Get("durability"))
	}
}

// statusForError maps a probe error onto an HTTP status. Bad input from the
// caller is a 400; anything else is treated as an upstream failure.
func statusForError(err error) int {
	msg := err.Error()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	case errors.Is(err, abi.ErrNoSuchFunction),
		errors.Is(err, probe.ErrInvalidBatch),
		errors.Is(err, abi.ErrArgumentCount),
		errors.Is(err, probe.ErrBaselineMismatch),
		errors.Is(err, probe.ErrEventsOptionsConflict),
		errors.Is(err, probe.ErrStartLedgerOutOfRetention),
		// The caller named a source account the network does not have.
		errors.Is(err, probe.ErrAccountNotFound):
		return http.StatusBadRequest
	case strings.Contains(msg, "invalid contract id"),
		strings.Contains(msg, "argument "),
		strings.Contains(msg, "arg "),
		strings.Contains(msg, "function name is required"):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}
