// Package httpapi exposes the booking service over HTTP.
package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"rush/internal/admission"
	"rush/internal/booking"
	"rush/internal/build"
	"rush/internal/events"
	"rush/internal/httpkit"
	"rush/internal/id"
	"rush/internal/metrics"
	"rush/internal/pulse"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Options struct {
	Pool      *pgxpool.Pool
	Booking   *booking.Service
	Admission *admission.Service
	Pulse     *pulse.Keeper   // the last minutes for the operations view, made from Pool unless set
	Events    *events.Hub     // spectators, with connections of their own
	Crowd     int             // requests that may wait at each door of the waiting room, 256 unless set
	Verifier  verify.Beginner // connected as the read-only role
	Payments  verify.Beginner // the same role on the provider's database
	Web       fs.FS           // exported site, nil when it was not built
	SelfURL   string          // where the scenario's clients connect
	// PaymentControl is where the synthetic provider takes its test instructions.
	// Only the local crowd uses it. Empty means that button is off.
	PaymentControl string
	// Harness is the program that may end a payment worker, and HarnessSecret
	// proves to it who asks. Empty means that this experiment is off.
	Harness, HarnessSecret string
	Life                   context.Context // ends when the process stops, ends a crowd with it
	SchemaVersion          int
	Instance               string
	Log                    *slog.Logger
}

type Server struct {
	Options
	// Meter is what GET /metrics shows. Whoever starts the background work
	// connects it to that, before it starts.
	Meter        *metrics.API
	service      string // names this process, so a page notices a restart
	handler      http.Handler
	controlToken string
	scenario     sync.Mutex
	sockets      sync.WaitGroup
	crowd        board[crowdView, *crowdView]
	drills       board[drillView, *drillView]
	rest         rest
	// Joining and asking have separate doors, so a rush of new people does not
	// keep those in line from hearing that it is their turn.
	joining, asking intake
}

func New(o Options) *Server {
	if o.Life == nil {
		o.Life = context.Background()
	}
	if o.Pulse == nil {
		o.Pulse = &pulse.Keeper{Pool: o.Pool, Sales: o.Pool, Log: o.Log}
	}
	s := &Server{Options: o, service: id.New("svc"), controlToken: id.Secret(), joining: newIntake(o.Crowd), asking: newIntake(o.Crowd)}
	s.crowd.open(crowdView{})
	s.drills.open(drillView{Missing: o.missing()})
	routes := s.Routes()
	s.Meter = metrics.NewAPI(metrics.Sources{Routes: slices.Collect(maps.Keys(routes)), Codes: slices.Collect(maps.Keys(messages)),
		Pools: map[string]*pgxpool.Pool{"sales": o.Pool, "reading": o.Pulse.Pool}, Reading: o.Pulse.Fresh, Spectators: o.Events.Counts})
	mux := http.NewServeMux()
	for pattern, handler := range routes {
		mux.HandleFunc(pattern, handler)
	}
	mux.HandleFunc("/", s.site)
	s.handler = httpkit.Wrap(o.Log, mux, s.Meter.Request, o.Pulse.Request)
	return s
}

// Routes is the whole API. contracts/openapi.yaml must describe exactly these.
func (s *Server) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /health/live":                          s.live,
		"GET /health/ready":                         s.ready,
		"POST /local/session":                       s.openControl,
		"POST /local/scenarios":                     s.controlled(s.runScenario),
		"GET /local/audience":                       s.crowd.show,
		"POST /local/audience":                      s.controlled(s.sendAudience),
		"DELETE /local/audience":                    s.controlled(s.stopAudience),
		"GET /local/audience/stream":                s.crowd.spectate(s),
		"GET /local/drills":                         s.drills.show,
		"POST /local/drills":                        s.controlled(s.startDrill),
		"DELETE /local/drills":                      s.controlled(s.stopDrill),
		"GET /local/drills/catalog":                 s.listDrills,
		"GET /local/drills/stream":                  s.drills.spectate(s),
		"GET /local/operations":                     s.getOperations,
		"GET /local/stream":                         s.getStreamStats,
		"GET /local/traces/{trace}":                 s.getTrace,
		"GET /metrics":                              func(w http.ResponseWriter, r *http.Request) { s.Meter.Handler()(w, r) },
		"POST /v1/runs":                             s.controlled(s.createRun),
		"GET /v1/runs/{run}":                        s.getRun,
		"GET /v1/runs/{run}/report":                 s.getReport,
		"GET /v1/runs/{run}/snapshot":               s.getSnapshot,
		"GET /v1/runs/{run}/stream":                 s.getStream,
		"GET /v1/runs/{run}/admissions":             s.getRoom,
		"POST /v1/runs/{run}/admissions":            s.join,
		"GET /v1/runs/{run}/admissions/me":          s.getMyTicket,
		"DELETE /v1/runs/{run}/admissions/me":       s.leaveLine,
		"POST /v1/runs/{run}/holds":                 s.hold,
		"POST /v1/runs/{run}/holds/{hold}/cancel":   s.cancel,
		"POST /v1/runs/{run}/holds/{hold}/checkout": s.checkout,
		"GET /v1/runs/{run}/checkouts/{checkout}":   s.getCheckout,
		"GET /v1/runs/{run}/orders/mine":            s.getMyOrder,
		"GET /v1/runs/{run}/seats/{seat}":           s.getSeat,
		"GET /v1/runs/{run}/seats/{seat}/history":   s.getHistory,
	}
}

func (s *Server) live(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "live", "instance": s.Instance, "revision": build.Revision,
	})
}

// ready reports whether bookings can be served right now. It needs a reachable
// database at the schema version this binary was built against.
func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
	defer cancel()
	started := time.Now()
	postgres := map[string]any{"status": "ok"}
	status := http.StatusOK
	var version int
	var server string
	err := s.Pool.QueryRow(ctx, `SELECT coalesce(max(version), 0), current_setting('server_version') FROM schema_migrations`).Scan(&version, &server)
	switch {
	case err != nil:
		s.Log.Warn("readiness failed", "error", err.Error())
		postgres["status"], status = "unavailable", http.StatusServiceUnavailable
	case version != s.SchemaVersion:
		postgres["status"], status = "schema_mismatch", http.StatusServiceUnavailable
	}
	postgres["schemaVersion"], postgres["expectedSchemaVersion"] = version, s.SchemaVersion
	postgres["checkMs"] = time.Since(started).Milliseconds()
	// Without the cache positions take a little longer, so this never makes the
	// service unready.
	condition, rebuilds := s.Admission.Line.Condition()
	overall := "ready"
	if status != http.StatusOK {
		overall = "unavailable"
	}
	writeJSON(w, status, map[string]any{
		"status":     overall,
		"postgresql": server,
		"dependencies": map[string]any{
			"postgres": postgres,
			"cache":    map[string]any{"status": condition, "rebuilds": rebuilds},
		},
	})
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	fail(w, r, http.StatusNotFound, "NOT_FOUND", "No such resource.", false)
}

// These live in httpkit because the payment provider shares them.
var (
	fail      = httpkit.Fail
	writeJSON = httpkit.WriteJSON
	decode    = httpkit.Decode
	requestID = httpkit.RequestID
)

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }
