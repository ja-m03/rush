package httpapi_test

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"rush/db"
	"rush/internal/booking"
	"rush/internal/id"
	"rush/internal/payment"
	"rush/internal/provider"
	"rush/internal/store"
	"rush/internal/testdb"
	"rush/internal/worker"
)

const callbackSecret = "only-used-by-these-tests"

// till is a payment provider and a worker, connected by real HTTP both ways.
type till struct {
	provider *httptest.Server
	inbox    *httptest.Server
	service  *provider.Service
	client   *payment.Client
	close    func()
}

var sharedTill struct {
	sync.Once
	*till
	err error
}

// openTill starts both. With quiet workers nothing happens by itself: the test
// takes the jobs and delivers the answers in the order it wants.
func openTill(bookings, payments testdb.DB) (*till, error) {
	return startTill(bookings, payments, false)
}

func startTill(bookings, payments testdb.DB, quiet bool) (*till, error) {
	ctx, stop := context.WithCancel(context.Background())
	silent := slog.New(slog.DiscardHandler)
	books, err := store.Open(ctx, payments.URL(store.RoleProvider), poolSize, "test-provider")
	if err != nil {
		stop()
		return nil, err
	}
	pool, err := store.Open(ctx, bookings.URL(store.RoleApp), poolSize, "test-worker")
	if err != nil {
		stop()
		return nil, err
	}
	version, err := store.LatestVersion(db.Migrations)
	if err != nil {
		stop()
		return nil, err
	}
	booksVersion, err := store.LatestVersion(provider.Migrations)
	if err != nil {
		stop()
		return nil, err
	}
	service := &provider.Service{Pool: books, Delay: 1500 * time.Millisecond}
	shop := httptest.NewServer((&provider.Server{Service: service, SchemaVersion: booksVersion, Log: silent}).Handler())
	client := payment.NewClient(shop.URL, 2*time.Second)
	w := worker.New(&booking.Service{Pool: pool}, client, id.New("wrk"), 8, silent)
	inbox := httptest.NewServer((&worker.Server{Worker: w, Secret: callbackSecret, SchemaVersion: version, Log: silent}).Handler())
	var running sync.WaitGroup
	if !quiet {
		running.Go(func() { w.Run(ctx) })
		announcer := &provider.Announcer{Service: service, URL: inbox.URL + "/payments/callbacks", Secret: callbackSecret, Log: silent}
		running.Go(func() { announcer.Run(ctx) })
	}
	return &till{shop, inbox, service, client, func() {
		stop()
		running.Wait()
		inbox.Close()
		shop.Close()
		pool.Close()
		books.Close()
	}}, nil
}

func privateStack(t *testing.T) stack {
	t.Helper()
	return stackOn(t, testdb.Protected(t), testdb.New(t, store.RoleOwner, provider.Migrations, store.RoleProvider, store.RoleVerify))
}

// quietStack has databases of its own and nobody working on the jobs.
func quietStack(t *testing.T) (stack, *till) {
	t.Helper()
	s := privateStack(t)
	till, err := startTill(s.DB, s.payments, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(till.close)
	return s, till
}
