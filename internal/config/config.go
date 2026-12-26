// Package config reads settings from the environment and refuses unsafe ones.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"time"
)

// API configures the booking service. It deliberately has no field for the
// unsafe baseline database: the protected service cannot be pointed at it.
type API struct {
	Addr              string
	DatabaseURL       string
	VerifyDatabaseURL string
	// PaymentsDatabaseURL lets the verifier read the provider's own records.
	PaymentsDatabaseURL string
	MaxConns            int32
	Instance            string
	StopFile            string
	WebDir              string
	// RedisURL is optional. It only speeds up "how many are ahead of me".
	RedisURL string
	// PaymentControlURL is the synthetic provider, for the local crowd only. It
	// has fault controls, so nothing but loopback is accepted, without exception.
	PaymentControlURL string
	// HarnessURL is the program that may end a payment worker, for one experiment
	// on the page. Empty means that experiment is off. Loopback, without exception.
	HarnessURL, HarnessSecret string
}

func LoadAPI() (API, error) {
	c := API{
		Addr:                value("RUSH_API_ADDR", "127.0.0.1:8090"),
		DatabaseURL:         os.Getenv("RUSH_DATABASE_URL"),
		VerifyDatabaseURL:   os.Getenv("RUSH_VERIFY_DATABASE_URL"),
		PaymentsDatabaseURL: os.Getenv("RUSH_PROVIDER_VERIFY_DATABASE_URL"),
		Instance:            value("RUSH_INSTANCE", "unnamed"),
		StopFile:            os.Getenv("RUSH_STOP_FILE"),
		WebDir:              os.Getenv("RUSH_WEB_DIR"),
		RedisURL:            os.Getenv("RUSH_REDIS_URL"),
		PaymentControlURL:   os.Getenv("RUSH_PAYMENT_CONTROL_URL"),
		HarnessURL:          os.Getenv("RUSH_HARNESS_URL"),
		HarnessSecret:       os.Getenv("RUSH_HARNESS_SECRET"),
	}
	if c.DatabaseURL == "" {
		return c, errors.New("RUSH_DATABASE_URL is required")
	}
	if c.VerifyDatabaseURL == "" {
		return c, errors.New("RUSH_VERIFY_DATABASE_URL is required")
	}
	if c.PaymentsDatabaseURL == "" {
		return c, errors.New("RUSH_PROVIDER_VERIFY_DATABASE_URL is required")
	}
	conns, err := strconv.Atoi(value("RUSH_DB_MAX_CONNS", "16"))
	// The two doors of the waiting room take up to 8, the rest is for sales.
	if err != nil || conns < 12 || conns > 64 {
		return c, errors.New("RUSH_DB_MAX_CONNS must be between 12 and 64")
	}
	c.MaxConns = int32(conns)
	elsewhere := os.Getenv("RUSH_ALLOW_NON_LOOPBACK") == "1"
	if c.RedisURL != "" {
		u, err := url.Parse(c.RedisURL)
		if err != nil || u.Scheme != "redis" {
			return c, errors.New("RUSH_REDIS_URL must look like redis://127.0.0.1:6379/0")
		}
		if err := checkLoopback("RUSH_REDIS_URL", u.Host, elsewhere); err != nil {
			return c, err
		}
	}
	if c.PaymentControlURL != "" {
		if err := checkLocalURL("RUSH_PAYMENT_CONTROL_URL", c.PaymentControlURL); err != nil {
			return c, err
		}
	}
	if c.HarnessURL != "" {
		if err := errors.Join(checkLocalURL("RUSH_HARNESS_URL", c.HarnessURL), checkSecret("RUSH_HARNESS_SECRET", c.HarnessSecret)); err != nil {
			return c, err
		}
	}
	return c, checkLoopback("RUSH_API_ADDR", c.Addr, elsewhere)
}

// Provider configures the payment provider. It knows nothing of the booking
// database. It has fault controls, so unlike the API it has no way to opt out
// of loopback.
type Provider struct {
	Addr        string
	DatabaseURL string
	Instance    string
	StopFile    string
	// CallbackURL is where answers are announced. Empty means nowhere.
	CallbackURL    string
	CallbackSecret string
}

func LoadProvider() (Provider, error) {
	c := Provider{
		Addr:        value("RUSH_PROVIDER_ADDR", "127.0.0.1:8092"),
		DatabaseURL: os.Getenv("RUSH_PROVIDER_DATABASE_URL"),
		Instance:    value("RUSH_INSTANCE", "unnamed"),
		StopFile:    os.Getenv("RUSH_STOP_FILE"),
		CallbackURL: os.Getenv("RUSH_CALLBACK_URL"), CallbackSecret: os.Getenv("RUSH_CALLBACK_SECRET"),
	}
	if c.DatabaseURL == "" {
		return c, errors.New("RUSH_PROVIDER_DATABASE_URL is required")
	}
	if c.CallbackURL != "" {
		if err := errors.Join(checkLocalURL("RUSH_CALLBACK_URL", c.CallbackURL), checkSecret("RUSH_CALLBACK_SECRET", c.CallbackSecret)); err != nil {
			return c, err
		}
	}
	return c, checkLoopback("RUSH_PROVIDER_ADDR", c.Addr, false)
}

// Worker configures the payment worker. It uses the booking role and speaks to
// the provider only over HTTP. Like the provider it always stays on loopback.
type Worker struct {
	Addr           string
	DatabaseURL    string
	ProviderURL    string
	CallbackSecret string
	Instance       string
	StopFile       string
	// Lease is how long a dead worker's jobs wait for the next one.
	Lease    time.Duration
	RetryCap time.Duration
	// Crew is "spare" for the worker one experiment kills. It works on that
	// experiment's payments only.
	Crew string
}

// Harness configures the only program that ends processes. It can end one kind:
// the worker it has started itself. It has no address, path or name to set.
type Harness struct {
	Addr, Secret, Instance, StopFile string
}

func LoadHarness() (Harness, error) {
	c := Harness{Addr: value("RUSH_HARNESS_ADDR", "127.0.0.1:8096"), Secret: os.Getenv("RUSH_HARNESS_SECRET"),
		Instance: value("RUSH_INSTANCE", "unnamed"), StopFile: os.Getenv("RUSH_STOP_FILE")}
	return c, errors.Join(checkSecret("RUSH_HARNESS_SECRET", c.Secret), checkLoopback("RUSH_HARNESS_ADDR", c.Addr, false))
}

func LoadWorker() (Worker, error) {
	c := Worker{
		Addr:           value("RUSH_WORKER_ADDR", "127.0.0.1:8094"),
		DatabaseURL:    os.Getenv("RUSH_DATABASE_URL"),
		ProviderURL:    value("RUSH_PROVIDER_URL", "http://127.0.0.1:8092"),
		CallbackSecret: os.Getenv("RUSH_CALLBACK_SECRET"),
		Instance:       value("RUSH_INSTANCE", "unnamed"),
		StopFile:       os.Getenv("RUSH_STOP_FILE"),
		Crew:           value("RUSH_WORKER_CREW", "house"),
	}
	if c.DatabaseURL == "" {
		return c, errors.New("RUSH_DATABASE_URL is required")
	}
	if c.Crew != "house" && c.Crew != "spare" {
		return c, errors.New("RUSH_WORKER_CREW must be house or spare")
	}
	// One attempt can ask the provider twice, two seconds each, so a lease much
	// shorter than this would take jobs away from healthy workers.
	var badLease, badCap error
	c.Lease, badLease = milliseconds("RUSH_WORKER_LEASE_MS", 15_000, 3_000, 60_000)
	c.RetryCap, badCap = milliseconds("RUSH_WORKER_RETRY_CAP_MS", 15_000, 250, 60_000)
	return c, errors.Join(badLease, badCap, checkSecret("RUSH_CALLBACK_SECRET", c.CallbackSecret), checkLocalURL("RUSH_PROVIDER_URL", c.ProviderURL),
		checkLoopback("RUSH_WORKER_ADDR", c.Addr, false))
}

func checkSecret(setting, secret string) error {
	if len(secret) < 16 {
		return errors.New(setting + " needs at least 16 characters")
	}
	return nil
}

// checkLocalURL keeps synthetic payment traffic on this machine.
func checkLocalURL(setting, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil {
		return fmt.Errorf("%s must look like http://127.0.0.1:8092", setting)
	}
	return checkLoopback(setting, u.Host, false)
}

// checkLoopback keeps the local control endpoints off the network. The
// container image opts out because Compose publishes its port on loopback.
func checkLoopback(setting, addr string, allowed bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s: %w", setting, err)
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) || allowed {
		return nil
	}
	return fmt.Errorf("%s %q is not loopback", setting, addr)
}

func milliseconds(setting string, fallback, least, most int) (time.Duration, error) {
	n, err := strconv.Atoi(value(setting, strconv.Itoa(fallback)))
	if err != nil || n < least || n > most {
		return 0, fmt.Errorf("%s must be between %d and %d", setting, least, most)
	}
	return time.Duration(n) * time.Millisecond, nil
}

func value(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
