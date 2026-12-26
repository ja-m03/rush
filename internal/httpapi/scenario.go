package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"rush/internal/manifest"
	"rush/internal/race"
	"rush/internal/trace"
	"rush/internal/verify"

	"github.com/jackc/pgx/v5"
)

// result pairs a recording with the separate check of it.
type result struct {
	Trace  json.RawMessage `json:"trace"`
	Report json.RawMessage `json:"report"`
}

// runScenario races real HTTP clients against this same service over loopback,
// then asks the read-only role what happened. Scenarios come from a fixed list
// and one runs at a time.
func (s *Server) runScenario(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Name != "duel" && body.Name != "waiting-room" {
		fail(w, r, http.StatusUnprocessableEntity, "UNKNOWN_SCENARIO", "Choose: duel, waiting-room.", false)
		return
	}
	if !s.scenario.TryLock() {
		w.Header().Set("Retry-After", "1")
		fail(w, r, http.StatusConflict, "SCENARIO_RUNNING", "Another scenario is still running.", true)
		return
	}
	defer s.scenario.Unlock()
	m, err := manifest.Load(body.Name)
	if err != nil {
		s.broken(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var out result
	if m.Queue != nil {
		var t trace.Room
		if t, err = race.Crowd(ctx, s.SelfURL, m); err == nil {
			out, err = s.judge(ctx, t.RunID, t, func() (verify.Report, error) { return verify.Run(ctx, s.Verifier, s.Payments, t.RunID) })
		}
	} else {
		var t trace.Trace
		if t, err = race.Run(ctx, s.SelfURL, m); err == nil {
			out, err = s.judge(ctx, t.RunID, t, func() (verify.Report, error) { return verify.Protected(ctx, s.Verifier, s.Payments, t) })
		}
	}
	if err != nil {
		s.broken(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) judge(ctx context.Context, runID string, recording any, check func() (verify.Report, error)) (out result, err error) {
	report, err := check()
	if err != nil {
		return out, err
	}
	s.Log.Info("run verified", "run", runID, "verdict", report.Verdict)
	if out.Trace, err = json.Marshal(recording); err != nil {
		return out, err
	}
	if out.Report, err = json.Marshal(report); err != nil {
		return out, err
	}
	_, err = s.Pool.Exec(ctx, `INSERT INTO run_reports (run_id, trace, report) VALUES ($1, $2, $3)`, runID, out.Trace, out.Report)
	return out, err
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	var out result
	err := s.Pool.QueryRow(r.Context(), `SELECT trace, report FROM run_reports WHERE run_id = $1`, runID).Scan(&out.Trace, &out.Report)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, http.StatusNotFound, "NOT_VERIFIED", "This run has no verification yet.", false)
		return
	}
	if err != nil {
		s.broken(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
