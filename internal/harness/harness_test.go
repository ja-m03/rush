package harness

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"rush/internal/contracttest"
)

// This test program is also the process that gets killed: started with this
// setting it waits until its input closes, like the worker does.
func TestMain(m *testing.M) {
	if os.Getenv("HARNESS_TEST_CHILD") == "1" {
		io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestContractMatchesRoutes(t *testing.T) {
	contracttest.Matches(t, "../../contracts/harness.openapi.yaml", (&Harness{}).Routes())
}

func start(t *testing.T, longest time.Duration) (*Harness, func(method, path, secret string) (int, string)) {
	t.Helper()
	h := &Harness{Secret: "only-for-this-test", Log: slog.New(slog.DiscardHandler), Longest: longest, Worker: func() *exec.Cmd {
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "HARNESS_TEST_CHILD=1")
		return cmd
	}}
	server := httptest.NewServer(h.Handler())
	t.Cleanup(func() { server.Close(); h.Close() })
	return h, func(method, path, secret string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+path, strings.NewReader(`{"pid":1,"command":"anything"}`))
		req.Header.Set(SecretHeader, secret)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(raw)
	}
}

func TestHarnessControlsOneProcessOfItsOwn(t *testing.T) {
	h, ask := start(t, time.Minute)
	const secret = "only-for-this-test"
	for _, path := range []string{"/worker", "/worker/kill", "/worker/release"} {
		for _, wrong := range []string{"", "guessed"} {
			if status, body := ask("POST", path, wrong); status != 401 {
				t.Errorf("%s with secret %q: %d %s", path, wrong, status, body)
			}
		}
	}
	if h.child != nil {
		t.Fatal("somebody without the secret started a worker")
	}
	if status, _ := ask("POST", "/worker/kill", secret); status != 409 {
		t.Errorf("nothing to kill: %d", status)
	}
	for _, way := range []struct {
		path string
		code int
	}{{"/worker/kill", 1}, {"/worker/release", 0}} {
		if status, body := ask("POST", "/worker", secret); status != 200 {
			t.Fatalf("%d %s", status, body)
		}
		c := h.child
		if status, _ := ask("POST", "/worker", secret); status != 409 {
			t.Errorf("a second worker: %d", status)
		}
		if status, body := ask("POST", way.path, secret); status != 200 {
			t.Fatalf("%s: %d %s", way.path, status, body)
		}
		// The answer comes after the process is gone, not before.
		if state := c.cmd.ProcessState; state == nil || (state.ExitCode() == 0) != (way.code == 0) {
			t.Errorf("%s: %v", way.path, state)
		}
	}
}

func TestForgottenWorkerIsEnded(t *testing.T) {
	h, ask := start(t, 200*time.Millisecond)
	if status, body := ask("POST", "/worker", h.Secret); status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	h.mu.Lock()
	c := h.child
	h.mu.Unlock()
	select {
	case <-c.gone:
	case <-time.After(10 * time.Second):
		t.Fatal("it is still there")
	}
	if status, _ := ask("POST", "/worker", h.Secret); status != 200 {
		t.Errorf("no new one can start afterwards: %d", status)
	}
}

func TestSpareWorkerHasFixedSettings(t *testing.T) {
	cmd := Spare("worker", []string{"RUSH_WORKER_CREW=house", "RUSH_HARNESS_SECRET=x", "RUSH_DATABASE_URL=kept"})
	if len(cmd.Args) != 1 || !slices.Contains(cmd.Env, "RUSH_DATABASE_URL=kept") {
		t.Errorf("%v %v", cmd.Args, cmd.Env)
	}
	last := func(name string) (v string) {
		for _, e := range cmd.Env {
			if k, x, _ := strings.Cut(e, "="); k == name {
				v = x
			}
		}
		return v
	}
	if last("RUSH_WORKER_CREW") != "spare" || last("RUSH_HARNESS_SECRET") != "" || last("RUSH_WORKER_ADDR") != "127.0.0.1:0" {
		t.Errorf("%v", cmd.Env)
	}
}
