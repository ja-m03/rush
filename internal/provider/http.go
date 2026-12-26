package provider

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"rush/internal/build"
	"rush/internal/httpkit"
	"rush/internal/metrics"
	"rush/internal/payment"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	operationTimeout = 8 * time.Second
	// stall is how long an ignored request is kept waiting. Clients give up
	// sooner. The limit keeps a patient one from occupying the server.
	stall = 3 * time.Second
)

var (
	runPattern           = regexp.MustCompile(`^run_[a-z0-9]{16}$`)
	keyPattern           = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)
	buyerPattern         = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	paymentPattern       = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
	currencyPattern      = regexp.MustCompile(`^[A-Z]{3}$`)
	tracePattern         = regexp.MustCompile(`^req_[a-z0-9]{16}$`)
	authorizationPattern = regexp.MustCompile(`^auth_[a-z0-9]{16}$`)
)

// maxAmount is 1,000,000.00 in a currency with cents.
const maxAmount = 100_000_000

type Server struct {
	Service       *Service
	SchemaVersion int
	Instance      string
	Log           *slog.Logger
	Meter         *metrics.Provider
}

func (s *Server) Handler() http.Handler {
	routes := s.Routes()
	if s.Meter == nil {
		s.Meter = metrics.NewProvider(slices.Collect(maps.Keys(routes)), map[string]*pgxpool.Pool{"provider": s.Service.Pool})
	}
	mux := http.NewServeMux()
	for pattern, handler := range routes {
		mux.HandleFunc(pattern, handler)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpkit.Fail(w, r, http.StatusNotFound, "NOT_FOUND", "No such resource.", false)
	})
	return httpkit.Wrap(s.Log, mux, s.Meter.Request)
}

// Routes is the whole API. contracts/provider.openapi.yaml must describe
// exactly these.
func (s *Server) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /health/live":                             s.live,
		"GET /health/ready":                            s.ready,
		"GET /metrics":                                 func(w http.ResponseWriter, r *http.Request) { s.Meter.Handler()(w, r) },
		"PUT /v1/runs/{run}/operations/{key}":          s.perform,
		"GET /v1/runs/{run}/operations/{key}":          s.lookup,
		"PUT /test/runs/{run}/buyers/{buyer}/scenario": s.scenario,
	}
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	httpkit.WriteJSON(w, http.StatusOK, map[string]any{"status": "live", "instance": s.Instance, "revision": build.Revision})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()
	var version int
	err := s.Service.Pool.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&version)
	status, word := http.StatusOK, "ready"
	if err != nil || version != s.SchemaVersion {
		status, word = http.StatusServiceUnavailable, "unavailable"
	}
	httpkit.WriteJSON(w, status, map[string]any{"status": word, "schemaVersion": version, "expectedSchemaVersion": s.SchemaVersion})
}

func operation(w http.ResponseWriter, r *http.Request) (runID, key string, ok bool) {
	runID, key = r.PathValue("run"), r.PathValue("key")
	if !runPattern.MatchString(runID) || !keyPattern.MatchString(key) {
		httpkit.Fail(w, r, http.StatusUnprocessableEntity, "INVALID_OPERATION", "Name a run and an operation key of 8 to 128 letters, digits or . _ : -", false)
		return "", "", false
	}
	return runID, key, true
}

// valid checks that a request carries exactly the fields its kind needs.
func valid(q payment.Request) bool {
	switch q.Kind {
	case payment.Authorize:
		return q.AuthorizationID == "" && paymentPattern.MatchString(q.PaymentID) && buyerPattern.MatchString(q.BuyerID) &&
			q.AmountMinor > 0 && q.AmountMinor <= maxAmount && currencyPattern.MatchString(q.Currency)
	case payment.Capture, payment.Void:
		return authorizationPattern.MatchString(q.AuthorizationID) && q == payment.Request{Kind: q.Kind, AuthorizationID: q.AuthorizationID}
	}
	return false
}

func (s *Server) perform(w http.ResponseWriter, r *http.Request) {
	runID, key, ok := operation(w, r)
	if !ok {
		return
	}
	var req payment.Request
	if !httpkit.Decode(w, r, &req) {
		return
	}
	if !valid(req) {
		httpkit.Fail(w, r, http.StatusUnprocessableEntity, "INVALID_REQUEST",
			"An authorize needs paymentId, buyerId, amountMinor and currency. A capture or void needs only authorizationId.", false)
		return
	}
	// A caller that hangs up does not cancel the work. That is what makes a
	// lost reply different from a request that was never processed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), operationTimeout)
	defer cancel()
	out, err := s.Service.Perform(ctx, runID, key, req)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	s.Meter.Operation(string(req.Kind), out.handling)
	trace := r.Header.Get(payment.TraceHeader)
	if !tracePattern.MatchString(trace) {
		trace = ""
	}
	s.Log.Info("operation", "trace", trace, "request", httpkit.RequestID(r), "run", runID, "operation", key, "kind", req.Kind,
		"handling", out.handling, "status", out.Status, "authorization", out.AuthorizationID, "effect", out.EffectID, "replayed", out.Replayed)
	switch out.handling {
	case dropped:
		select {
		case <-r.Context().Done():
		case <-time.After(stall):
		}
		panic(http.ErrAbortHandler)
	case replyLost:
		panic(http.ErrAbortHandler)
	case noService:
		httpkit.Fail(w, r, http.StatusServiceUnavailable, "PROVIDER_UNAVAILABLE", "The provider cannot do this right now. Nothing was recorded.", true)
		return
	}
	if out.Replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	reply(w, out.Result)
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) {
	runID, key, ok := operation(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), operationTimeout)
	defer cancel()
	out, err := s.Service.Lookup(ctx, runID, key)
	if err != nil {
		s.refuse(w, r, err)
		return
	}
	reply(w, out)
}

func reply(w http.ResponseWriter, out payment.Result) {
	status := http.StatusOK
	if out.Status == payment.Pending {
		status = http.StatusAccepted
		w.Header().Set("Retry-After", "1")
	}
	httpkit.WriteJSON(w, status, out)
}

// scenario is the test harness. It accepts a name from a fixed list, nothing else.
func (s *Server) scenario(w http.ResponseWriter, r *http.Request) {
	runID, buyerID := r.PathValue("run"), r.PathValue("buyer")
	var body struct {
		Name string `json:"name"`
	}
	if !httpkit.Decode(w, r, &body) {
		return
	}
	if !runPattern.MatchString(runID) || !buyerPattern.MatchString(buyerID) || !slices.Contains(Scenarios, body.Name) {
		httpkit.Fail(w, r, http.StatusUnprocessableEntity, "UNKNOWN_SCENARIO", "Choose one of: "+strings.Join(Scenarios, ", ")+".", false)
		return
	}
	if err := s.Service.SetScenario(r.Context(), runID, buyerID, body.Name); err != nil {
		s.refuse(w, r, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, map[string]any{"runId": runID, "buyerId": buyerID, "name": body.Name})
}

func (s *Server) refuse(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotRecorded):
		httpkit.Fail(w, r, http.StatusNotFound, payment.CodeNotRecorded, "Nothing is recorded under this key yet. That is not a decline: a request may still be on its way.", true)
	case errors.Is(err, ErrUnknownAuthorization):
		httpkit.Fail(w, r, http.StatusNotFound, "AUTHORIZATION_NOT_FOUND", "This run has no such authorization, or its answer is still pending.", false)
	case errors.Is(err, ErrKeyReused):
		httpkit.Fail(w, r, http.StatusConflict, "OPERATION_KEY_REUSED", "This key already belongs to a different request. Nothing was changed.", false)
	case errors.Is(err, ErrPaymentTaken):
		httpkit.Fail(w, r, http.StatusConflict, "PAYMENT_ALREADY_SUBMITTED", "This payment was already sent under another key. Nothing was changed.", false)
	case errors.Is(err, ErrScenarioFixed):
		httpkit.Fail(w, r, http.StatusConflict, "SCENARIO_FIXED", "This buyer's scenario can no longer change.", false)
	default:
		httpkit.Broken(s.Log, w, r, err)
	}
}
