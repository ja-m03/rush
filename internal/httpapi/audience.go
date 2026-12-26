package httpapi

import (
	"context"
	"net/http"
	"time"

	"rush/internal/audience"
	"rush/internal/manifest"
	"rush/internal/verify"
)

// pagePreset is the only crowd the page can send. Larger ones run from the
// command line, in a program of their own.
const pagePreset = "smoke"

// crowdView is how the one simulated audience this process may have is doing.
// States: idle, preparing, running, draining, checking, done or failed.
type crowdView struct {
	notice
	audience.Status
}

// sendAudience starts the crowd and answers at once. Its clients go through
// HTTP like everybody else.
func (s *Server) sendAudience(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Preset string `json:"preset"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Preset != pagePreset {
		fail(w, r, http.StatusUnprocessableEntity, "UNKNOWN_PRESET", "Only "+pagePreset+" can be sent from here. Larger crowds: rush audience.", false)
		return
	}
	if s.PaymentControl == "" {
		fail(w, r, http.StatusServiceUnavailable, "NO_TEST_PROVIDER", "This service was started without the synthetic payment provider's test controls.", false)
		return
	}
	m, err := manifest.Load(body.Preset)
	if err != nil {
		s.broken(w, r, err)
		return
	}
	if !s.scenario.TryLock() {
		w.Header().Set("Retry-After", "1")
		fail(w, r, http.StatusConflict, "SCENARIO_RUNNING", "Another scenario is still running.", true)
		return
	}
	stop := s.crowd.begin(crowdView{notice{State: "preparing"}, audience.Status{Planned: len(m.Buyers)}})
	go s.host(m, stop)
	writeJSON(w, http.StatusAccepted, s.crowd.read())
}

func (s *Server) host(m manifest.Manifest, stop <-chan struct{}) {
	defer s.scenario.Unlock()
	ctx, cancel := context.WithTimeout(s.Life, m.MaxRun()+time.Minute)
	defer cancel()
	err := func() error {
		j, err := audience.Run(ctx, audience.Options{Service: s.SelfURL, Provider: s.PaymentControl, Manifest: m, Stop: stop,
			Progress: func(p audience.Status) { s.crowd.set(func(v *crowdView) { v.State, v.Status = p.Phase, p }) }})
		if err != nil {
			return err
		}
		s.crowd.set(func(v *crowdView) { v.State = "checking" })
		_, err = s.judge(ctx, j.RunID, j, func() (verify.Report, error) { return verify.Audience(ctx, s.Verifier, s.Payments, j) })
		return err
	}()
	s.crowd.end(func(v *crowdView) {
		v.State = "done"
		if err != nil {
			s.Log.Error("audience failed", "run", v.RunID, "error", err.Error())
			v.State, v.Message = "failed", err.Error()
		}
	})
}

// stopAudience is the kill switch. The run ends with a report that says what
// was missing.
func (s *Server) stopAudience(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusAccepted, s.crowd.halt())
}
