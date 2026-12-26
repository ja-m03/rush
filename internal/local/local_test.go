package local

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTargetIsAlwaysThisMachine(t *testing.T) {
	for raw, ok := range map[string]bool{
		"http://127.0.0.1:8090": true, "http://localhost:8090/": true, "http://[::1]:8090": true,
		"https://127.0.0.1": false, "http://example.com": false, "http://10.0.0.4": false, "http://127.0.0.1.example.com": false, "http://0.0.0.0:8090": false, "http://127.0.0.1@example.com": false,
		"http://a@127.0.0.1": false, "http://127.0.0.1/x": false, "127.0.0.1:8090": false, "": false,
	} {
		if _, err := Target(raw); (err == nil) != ok {
			t.Errorf("Target(%q) = %v, want ok=%v", raw, err, ok)
		}
	}
}

// Even with the check of the address left out, nothing gets off this machine:
// not directly, not through a redirect and not through a proxy.
func TestClientCannotLeaveThisMachine(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://192.0.2.7:3128")
	c := Client(1, 5*time.Second)
	defer c.CloseIdleConnections()
	for _, away := range []string{"http://192.0.2.1/", "http://10.0.0.1:8090/", "http://[2001:db8::1]/"} {
		began := time.Now()
		_, err := c.Get(away)
		if err == nil || !strings.Contains(err.Error(), "only talks to this machine") || time.Since(began) > time.Second {
			t.Errorf("%s: %v after %s", away, err, time.Since(began))
		}
	}
	if _, err := Dial(t.Context(), "tcp", "192.0.2.1:80"); err == nil || !strings.Contains(err.Error(), "only talks to this machine") {
		t.Errorf("Dial: %v", err)
	}
	away := httptest.NewServer(http.RedirectHandler("http://192.0.2.1/", http.StatusFound))
	defer away.Close()
	if _, err := c.Get(away.URL); err == nil || !strings.Contains(err.Error(), "must not redirect") {
		t.Errorf("redirect: %v", err)
	}
}
