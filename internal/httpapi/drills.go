package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"rush/internal/drill"
	"rush/internal/verify"
)

// pause is how soon after one drill the next one may start. With one at a time
// it keeps a held-down button from filling the database.
const pause = time.Second

// drillView is how the drill is going. States: idle, preparing, running,
// draining, checking, done or failed.
type drillView struct {
	notice
	Name  string `json:"name,omitempty"`
	RunID string `json:"runId,omitempty"`
	Doing string `json:"doing,omitempty"` // one sentence about right now
	// Missing says for each drill that cannot run here what is not there.
	Missing map[string]string `json:"missing"`
}

type rest struct {
	mu    sync.Mutex
	until time.Time
}

func (o Options) missing() map[string]string {
	out := map[string]string{}
	for _, d := range drill.Catalog {
		provider, harness := d.Needs()
		switch {
		case harness && o.Harness == "":
			out[d.Name] = "The program that may end a worker is not running here. It comes with: rush up"
		case provider && o.PaymentControl == "":
			out[d.Name] = "This service was started without the synthetic payment provider's test controls."
		}
	}
	return out
}

// startDrill accepts a name from the list and nothing else. It answers at once.
func (s *Server) startDrill(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	if _, known := drill.Find(body.Name); !known {
		fail(w, r, http.StatusUnprocessableEntity, "UNKNOWN_DRILL", "Choose a name from GET /local/drills/catalog.", false)
		return
	}
	missing := s.missing()
	if why := missing[body.Name]; why != "" {
		fail(w, r, http.StatusServiceUnavailable, "NOT_AVAILABLE_HERE", why, false)
		return
	}
	if !s.scenario.TryLock() {
		w.Header().Set("Retry-After", "1")
		fail(w, r, http.StatusConflict, "SCENARIO_RUNNING", "Another experiment is still running.", true)
		return
	}
	s.rest.mu.Lock()
	wait := time.Until(s.rest.until)
	s.rest.mu.Unlock()
	if wait > 0 {
		s.scenario.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
		fail(w, r, http.StatusTooManyRequests, "TOO_SOON", "The last experiment has only just ended. Try again in a second.", true)
		return
	}
	stop := s.drills.begin(drillView{notice: notice{State: "preparing"}, Name: body.Name, Missing: missing})
	go s.perform(body.Name, stop)
	writeJSON(w, http.StatusAccepted, s.drills.read())
}

func (s *Server) perform(name string, stop <-chan struct{}) {
	defer s.scenario.Unlock()
	err := func() error {
		d, err := drill.Run(s.Life, drill.Options{Service: s.SelfURL, Provider: s.PaymentControl, Harness: s.Harness, Secret: s.HarnessSecret,
			Bookings: s.Verifier, Payments: s.Payments, Say: func(phase, run, doing string) {
				s.drills.set(func(v *drillView) { v.State, v.RunID, v.Doing = phase, run, doing })
			}}, name, stop)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(s.Life, 10*time.Second)
		defer cancel()
		_, err = s.judge(ctx, d.RunID, d, func() (verify.Report, error) { return verify.Run(ctx, s.Verifier, s.Payments, d.RunID) })
		return err
	}()
	s.rest.mu.Lock()
	s.rest.until = time.Now().Add(pause)
	s.rest.mu.Unlock()
	s.drills.end(func(v *drillView) {
		v.State, v.Doing = "done", ""
		if err != nil {
			s.Log.Error("drill failed", "drill", name, "run", v.RunID, "error", err.Error())
			v.State, v.Message = "failed", err.Error()
		}
	})
}

// stopDrill ends it early. What has begun is finished or given back first.
func (s *Server) stopDrill(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusAccepted, s.drills.halt())
}

func (s *Server) listDrills(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"schema": 1, "drills": drill.Catalog})
}
