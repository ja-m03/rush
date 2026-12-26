package config

import (
	"testing"
	"time"
)

func TestLoopbackOnlyByDefault(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:8090": true, "[::1]:8090": true, "localhost:1": true,
		"0.0.0.0:8090": false, ":8090": false, "192.168.1.4:8090": false, "nonsense": false,
	} {
		if err := checkLoopback("X", addr, false); (err == nil) != ok {
			t.Errorf("checkLoopback(%q) = %v, want ok=%v", addr, err, ok)
		}
	}
	if err := checkLoopback("X", "0.0.0.0:8090", true); err != nil {
		t.Errorf("explicit opt-out rejected: %v", err)
	}
}

// The provider has fault controls, so nothing may put it on the network.
func TestProviderStaysOnLoopback(t *testing.T) {
	t.Setenv("RUSH_PROVIDER_DATABASE_URL", "postgres://x")
	t.Setenv("RUSH_ALLOW_NON_LOOPBACK", "1")
	t.Setenv("RUSH_PROVIDER_ADDR", "0.0.0.0:8092")
	if _, err := LoadProvider(); err == nil {
		t.Error("the provider accepted a public address")
	}
}

// Callbacks decide who has paid, so they need a real secret, and payment
// traffic never leaves this machine.
func TestPaymentTrafficStaysLocalAndSigned(t *testing.T) {
	t.Setenv("RUSH_DATABASE_URL", "postgres://x")
	t.Setenv("RUSH_PROVIDER_DATABASE_URL", "postgres://x")
	const local, secret = "http://127.0.0.1:9/x", "sixteen-letters!"
	for name, c := range map[string]struct {
		url, secret string
		ok          bool
	}{
		"local and signed": {local, secret, true}, "no secret": {local, "", false}, "short secret": {local, "short", false},
		"another host": {"http://example.com:80/x", secret, false}, "every address": {"http://0.0.0.0:9", secret, false},
		"credentials in it": {"http://a:b@127.0.0.1:9", secret, false}, "no port": {"http://127.0.0.1", secret, false},
	} {
		t.Setenv("RUSH_CALLBACK_SECRET", c.secret)
		t.Setenv("RUSH_CALLBACK_URL", c.url)
		t.Setenv("RUSH_PROVIDER_URL", c.url)
		if _, err := LoadProvider(); (err == nil) != c.ok {
			t.Errorf("provider, %s: %v", name, err)
		}
		if _, err := LoadWorker(); (err == nil) != c.ok {
			t.Errorf("worker, %s: %v", name, err)
		}
	}
	t.Setenv("RUSH_CALLBACK_SECRET", secret)
	t.Setenv("RUSH_PROVIDER_URL", local)
	for _, bad := range []string{"0", "2999", "60001", "soon"} {
		t.Setenv("RUSH_WORKER_LEASE_MS", bad)
		if _, err := LoadWorker(); err == nil {
			t.Errorf("the worker accepted a lease of %s ms", bad)
		}
	}
	t.Setenv("RUSH_WORKER_LEASE_MS", "")
	if c, err := LoadWorker(); err != nil || c.Lease != 15*time.Second || c.RetryCap != 15*time.Second {
		t.Errorf("defaults: %+v %v", c, err)
	}
	t.Setenv("RUSH_WORKER_ADDR", "0.0.0.0:8094")
	t.Setenv("RUSH_ALLOW_NON_LOOPBACK", "1")
	if _, err := LoadWorker(); err == nil {
		t.Error("the worker accepted a public address")
	}
}
