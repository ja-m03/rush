package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"rush/internal/booking"
	"rush/internal/build"
	"rush/internal/httpkit"
	"rush/internal/metrics"
	"rush/internal/payment"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Server is the worker's small HTTP side: health, and the inbox where the
// provider delivers its announcements.
type Server struct {
	Worker        *Worker
	Secret        string
	SchemaVersion int
	Instance      string
	Log           *slog.Logger
	Meter         *metrics.Worker
}

// Routes is the whole API. contracts/worker.openapi.yaml must describe exactly
// these.
func (s *Server) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /health/live":         s.live,
		"GET /health/ready":        s.ready,
		"GET /metrics":             func(w http.ResponseWriter, r *http.Request) { s.Meter.Handler()(w, r) },
		"POST /payments/callbacks": s.callback,
	}
}

// Handler puts the metrics together if nobody has, and has the worker and its
// bookings report to them. Call it before the worker runs.
func (s *Server) Handler() http.Handler {
	routes := s.Routes()
	if s.Meter == nil {
		s.Meter = metrics.NewWorker(slices.Collect(maps.Keys(routes)), map[string]*pgxpool.Pool{"worker": s.Worker.Booking.Pool})
	}
	s.Worker.Meter, s.Worker.Booking.Meter = s.Meter, s.Meter
	mux := http.NewServeMux()
	for pattern, handler := range routes {
		mux.HandleFunc(pattern, handler)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpkit.Fail(w, r, http.StatusNotFound, "NOT_FOUND", "No such resource.", false)
	})
	return httpkit.Wrap(s.Log, mux, s.Meter.Request)
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	httpkit.WriteJSON(w, http.StatusOK, map[string]any{"status": "live", "instance": s.Instance, "revision": build.Revision})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()
	var version int
	err := s.Worker.Booking.Pool.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM schema_migrations`).Scan(&version)
	status, word := http.StatusOK, "ready"
	if err != nil || version != s.SchemaVersion {
		status, word = http.StatusServiceUnavailable, "unavailable"
	}
	httpkit.WriteJSON(w, status, map[string]any{"status": word, "schemaVersion": version, "expectedSchemaVersion": s.SchemaVersion})
}

// callback acknowledges only what is safely stored. Anything else makes the
// provider deliver it again.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpkit.Fail(w, r, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "The request body is too large.", false)
		return
	}
	news, err := payment.ReadCallback(s.Secret, r.Header.Get(payment.SignatureHeader), body)
	if errors.Is(err, payment.ErrBadSignature) {
		httpkit.Fail(w, r, http.StatusUnauthorized, "BAD_SIGNATURE", "Only the payment provider may report payments.", false)
		return
	}
	if err != nil {
		httpkit.Fail(w, r, http.StatusUnprocessableEntity, "INVALID_CALLBACK", "This does not describe a payment operation.", false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	effect, err := s.Worker.Booking.Settle(ctx, news, "callback", 0)
	switch {
	case errors.Is(err, booking.ErrUnknownOperation):
		httpkit.Fail(w, r, http.StatusNotFound, "UNKNOWN_OPERATION", "Booking never asked for this operation.", false)
	case errors.Is(err, booking.ErrContradiction):
		s.Log.Error("callback contradicts what is known", "run", news.RunID, "operation", news.OperationKey, "error", err.Error())
		httpkit.Fail(w, r, http.StatusConflict, "CONTRADICTION", "This contradicts an earlier final answer. Nothing was changed.", false)
	case err != nil:
		httpkit.Broken(s.Log, w, r, err)
	default:
		s.Log.Info("callback taken in", "run", news.RunID, "operation", news.OperationKey, "status", news.Status, "effect", effect)
		s.Worker.Wake() // a capture or void may be waiting now
		httpkit.WriteJSON(w, http.StatusOK, map[string]string{"effect": effect})
	}
}
