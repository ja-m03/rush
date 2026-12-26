// Package harness ends a payment worker for real, for one experiment on the
// page. It is a program of its own, so the booking service cannot start or end
// anything. It controls exactly one process, the worker it has started itself,
// and takes no command, path, address or process number from anybody.
package harness

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"sync"
	"time"

	"rush/internal/build"
	"rush/internal/httpkit"
)

// SecretHeader proves that a request comes from the booking service.
const SecretHeader = "X-Rush-Harness"

// Longest is how long a worker may live here. An experiment takes seconds, so
// whatever is still there after this was forgotten.
const Longest = time.Minute

var (
	errThere  = errors.New("a worker is already running")
	errNobody = errors.New("no worker is running")
)

type Harness struct {
	// Worker makes the one command this harness can run. Its standard input
	// closing must make it stop.
	Worker           func() *exec.Cmd
	Secret, Instance string
	Log              *slog.Logger
	Longest          time.Duration

	mu    sync.Mutex
	child *child
}

// Spare is the command for a worker that only takes the payments of sales made
// for this experiment. Everything but its settings in env is fixed.
func Spare(worker string, env []string) *exec.Cmd {
	cmd := exec.Command(worker)
	// Later settings win. A short lease saves waiting, and no callback comes to
	// this one, so any free port will do.
	cmd.Env = append(env, "RUSH_WORKER_CREW=spare", "RUSH_WORKER_ADDR=127.0.0.1:0", "RUSH_WORKER_LEASE_MS=3000",
		"RUSH_WORKER_RETRY_CAP_MS=250", "RUSH_STOP_FILE=-", "RUSH_HARNESS_SECRET=")
	unseen(cmd)
	return cmd
}

type child struct {
	cmd   *exec.Cmd
	input io.Closer
	gone  chan struct{}
	limit *time.Timer
}

func (h *Harness) start() (pid int, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.child != nil {
		return 0, errThere
	}
	cmd := h.Worker()
	input, err := cmd.StdinPipe()
	if err != nil {
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	c := &child{cmd: cmd, input: input, gone: make(chan struct{})}
	h.child = c
	go func() {
		err := cmd.Wait()
		h.mu.Lock()
		if h.child == c {
			h.child = nil
		}
		h.mu.Unlock()
		c.limit.Stop()
		close(c.gone)
		h.Log.Info("the worker has ended", "pid", cmd.Process.Pid, "how", cmd.ProcessState.String(), "error", err)
	}()
	c.limit = time.AfterFunc(h.Longest, func() {
		h.Log.Warn("a forgotten worker is ended", "pid", cmd.Process.Pid)
		cmd.Process.Kill()
	})
	h.Log.Info("a worker for one experiment has started", "pid", cmd.Process.Pid)
	return cmd.Process.Pid, nil
}

// end returns after the process is gone. A kill gives it no chance to do
// anything, a stop lets it finish and becomes a kill only if it hangs.
func (h *Harness) end(kill bool) (pid int, err error) {
	h.mu.Lock()
	c := h.child
	h.mu.Unlock()
	if c == nil {
		return 0, errNobody
	}
	if kill {
		if err := c.cmd.Process.Kill(); err != nil {
			return 0, err
		}
	} else {
		c.input.Close()
		select {
		case <-c.gone:
		case <-time.After(8 * time.Second):
			c.cmd.Process.Kill()
		}
	}
	<-c.gone
	return c.cmd.Process.Pid, nil
}

// Close ends the worker if there is one.
func (h *Harness) Close() { h.end(false) }

// Routes is the whole API. contracts/harness.openapi.yaml must describe exactly
// these.
func (h *Harness) Routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		"GET /health/live":     h.health("live"),
		"GET /health/ready":    h.health("ready"),
		"POST /worker":         h.known(func(context.Context) (int, error) { return h.start() }),
		"POST /worker/kill":    h.known(func(context.Context) (int, error) { return h.end(true) }),
		"POST /worker/release": h.known(func(context.Context) (int, error) { return h.end(false) }),
	}
}

func (h *Harness) Handler() http.Handler {
	mux := http.NewServeMux()
	for pattern, handler := range h.Routes() {
		mux.HandleFunc(pattern, handler)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		httpkit.Fail(w, r, http.StatusNotFound, "NOT_FOUND", "No such resource.", false)
	})
	return httpkit.Wrap(h.Log, mux)
}

func (h *Harness) health(status string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		httpkit.WriteJSON(w, http.StatusOK, map[string]any{"status": status, "instance": h.Instance, "revision": build.Revision})
	}
}

func (h *Harness) known(do func(context.Context) (int, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get(SecretHeader)), []byte(h.Secret)) != 1 {
			httpkit.Fail(w, r, http.StatusUnauthorized, "BOOKING_SERVICE_ONLY", "Only the local booking service may use this.", false)
			return
		}
		pid, err := do(r.Context())
		switch {
		case errors.Is(err, errThere):
			httpkit.Fail(w, r, http.StatusConflict, "WORKER_RUNNING", "The worker of the last experiment is still running.", true)
		case errors.Is(err, errNobody):
			httpkit.Fail(w, r, http.StatusConflict, "NO_WORKER", "There is no worker to end.", false)
		case err != nil:
			httpkit.Broken(h.Log, w, r, err)
		default:
			httpkit.WriteJSON(w, http.StatusOK, map[string]int{"pid": pid})
		}
	}
}
