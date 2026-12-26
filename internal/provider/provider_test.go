package provider_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"rush/internal/contracttest"
	"rush/internal/id"
	"rush/internal/payment"
	"rush/internal/provider"
	"rush/internal/store"
	"rush/internal/testdb"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	poolSize = 16
	copies   = 20
	// A slow reply on a busy machine is not a fault, so clients wait long. Only
	// the test about silence uses the impatient one, which still gives up well
	// before the provider ends an ignored request.
	patience   = 15 * time.Second
	impatience = 1500 * time.Millisecond
	delay      = 1500 * time.Millisecond
)

func TestMain(m *testing.M) { testdb.Main(m) }

func database(t *testing.T) testdb.DB {
	t.Helper()
	return testdb.Shared(t, store.RoleOwner, provider.Migrations, store.RoleProvider, store.RoleVerify)
}

// shop is one run's view of a provider that can be restarted.
type shop struct {
	testdb.DB
	run, app string
	reader   *pgx.Conn
	url      string
	client   *payment.Client
	stop     func()
}

func open(t *testing.T) *shop {
	t.Helper()
	db := database(t)
	s := &shop{DB: db, run: id.New("run"), app: "test-" + t.Name(), reader: db.Connect(t, store.RoleVerify)}
	s.start(t)
	t.Cleanup(func() { s.stop() })
	return s
}

func (s *shop) start(t *testing.T) {
	t.Helper()
	pool, err := store.Open(context.Background(), s.URL(store.RoleProvider), poolSize, s.app)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer((&provider.Server{Service: &provider.Service{Pool: pool, Delay: delay}, Log: slog.New(slog.DiscardHandler)}).Handler())
	s.url, s.client = server.URL, payment.NewClient(server.URL, patience)
	s.stop = func() { server.CloseClientConnections(); server.Close(); pool.Close() }
}

// restart leaves nothing in memory. Only the database carries over.
func (s *shop) restart(t *testing.T) {
	t.Helper()
	s.stop()
	s.start(t)
}

func (s *shop) scenario(t *testing.T, buyer, name string) {
	t.Helper()
	if status, body := s.raw(t, "PUT", "/test/runs/"+s.run+"/buyers/"+buyer+"/scenario", `{"name":"`+name+`"}`, nil); status != 200 {
		t.Fatalf("scenario: %d %s", status, body)
	}
}

func (s *shop) raw(t *testing.T, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, s.url+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
		}
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func (s *shop) send(t *testing.T, key string, req payment.Request) payment.Result {
	t.Helper()
	r, err := s.client.Send(context.Background(), s.run, key, req)
	if err != nil {
		t.Errorf("%s: %v", key, err)
	}
	return r
}

func (s *shop) lookup(t *testing.T, key string, kind payment.Kind) payment.Result {
	t.Helper()
	r, err := s.client.Lookup(context.Background(), s.run, key, kind)
	if err != nil {
		t.Errorf("%s: %v", key, err)
	}
	return r
}

func (s *shop) rejected(t *testing.T, key string, req payment.Request, code string) {
	t.Helper()
	_, err := s.client.Send(context.Background(), s.run, key, req)
	var r *payment.Rejection
	if !errors.As(err, &r) || r.Code != code {
		t.Errorf("%s: got %v, want %s", key, err, code)
	}
}

func (s *shop) count(t *testing.T, table, where string, args ...any) (n int) {
	t.Helper()
	if err := s.reader.QueryRow(context.Background(), `SELECT count(*) FROM `+table+` WHERE run_id = $1 AND `+where,
		append([]any{s.run}, args...)...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func pay(buyer string) payment.Request {
	return payment.Request{Kind: payment.Authorize, PaymentID: "hold-" + buyer, BuyerID: buyer, AmountMinor: 8500, Currency: "USD"}
}

func ending(kind payment.Kind, authorization string) payment.Request {
	return payment.Request{Kind: kind, AuthorizationID: authorization}
}

func same(a, b payment.Result) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// storm sends identical copies at once and requires one identical answer.
func (s *shop) storm(t *testing.T, key string, req payment.Request) payment.Result {
	t.Helper()
	results := make([]payment.Result, copies)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() { results[i] = s.send(t, key, req) })
	}
	wg.Wait()
	for _, r := range results {
		if !r.Final() || !same(r, results[0]) {
			t.Fatalf("%s: answers differ: %+v and %+v", key, r, results[0])
		}
	}
	return results[0]
}

// Every operation, twenty copies at once, then twenty more after a restart.
func TestDuplicatesShareOneEffect(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.scenario(t, "refused", provider.Decline)
	type sent struct {
		key  string
		req  payment.Request
		want payment.Status
		got  payment.Result
	}
	var all []*sent
	do := func(key string, req payment.Request, want payment.Status) payment.Result {
		r := s.storm(t, key, req)
		if r.Status != want {
			t.Fatalf("%s: %+v, want %s", key, r, want)
		}
		all = append(all, &sent{key, req, want, r})
		return r
	}
	kept := do("authorize-kept", pay("kept"), payment.Approved)
	given := do("authorize-given", pay("given-up"), payment.Approved)
	do("authorize-refused", pay("refused"), payment.Declined)
	do("capture-kept", ending(payment.Capture, kept.AuthorizationID), payment.Captured)
	do("void-given", ending(payment.Void, given.AuthorizationID), payment.Voided)
	// Too late, under new keys: refused, and still refused after the restart.
	do("capture-given", ending(payment.Capture, given.AuthorizationID), payment.Refused)
	do("void-kept", ending(payment.Void, kept.AuthorizationID), payment.Refused)
	do("capture-kept-again", ending(payment.Capture, kept.AuthorizationID), payment.Refused)

	s.restart(t)
	for _, op := range all {
		if again := s.storm(t, op.key, op.req); !same(again, op.got) {
			t.Errorf("%s changed after a restart: %+v, was %+v", op.key, again, op.got)
		}
		if found := s.lookup(t, op.key, op.req.Kind); !same(found, op.got) {
			t.Errorf("%s: lookup says %+v, answer was %+v", op.key, found, op.got)
		}
	}
	ops, auths, ends, attempts := s.count(t, "operations", "true"), s.count(t, "authorizations", "true"), s.count(t, "settlements", "true"), s.count(t, "attempts", "true")
	if ops != len(all) || auths != 2 || ends != 2 || attempts != 2*copies*len(all) {
		t.Errorf("%d operations, %d authorizations, %d settlements, %d attempts", ops, auths, ends, attempts)
	}
	t.Logf("%d attempts at %d operations left %d authorizations and %d settlements", attempts, ops, auths, ends)
}

// The copies above only prove something if they really overlap. Stop the
// first one inside its transaction and require the rest to queue in
// PostgreSQL behind it.
func TestDuplicatesQueueInsideTheDatabase(t *testing.T) {
	t.Parallel()
	db := testdb.New(t, store.RoleOwner, provider.Migrations, store.RoleProvider, store.RoleVerify)
	s := &shop{DB: db, run: id.New("run"), app: "test-" + t.Name(), reader: db.Connect(t, store.RoleVerify)}
	s.start(t)
	t.Cleanup(func() { s.stop() })
	ctx := context.Background()
	blocker, err := db.Connect(t, store.RoleOwner).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(ctx, `LOCK TABLE attempts IN SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	done := make(chan payment.Result)
	go func() { done <- s.storm(t, "contended-1", pay("kept")) }()
	observer, blocked := db.Connect(t, testdb.Superuser), 0
	for deadline := time.Now().Add(4 * time.Second); blocked < poolSize && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if err := observer.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND application_name = $1 AND wait_event_type = 'Lock'`, s.app).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
	}
	if err := blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.Status != payment.Approved || blocked != poolSize || s.count(t, "authorizations", "true") != 1 {
		t.Fatalf("%+v with %d waiting", r, blocked)
	}
	t.Logf("%d copies of one operation waiting in the database at once, one authorization", blocked)
}

// The effect is stored and the reply is lost, for each kind of operation.
// Asking about the same operation settles it, before and after a restart.
func TestLostReplyIsResolvedByLookup(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.scenario(t, "unlucky", provider.LoseFirstReply)
	s.scenario(t, "unlucky-too", provider.LoseFirstReply)
	lose := func(key string, req payment.Request, want payment.Status) payment.Result {
		t.Helper()
		if first := s.send(t, key, req); first.Status != payment.Unknown || first.Final() {
			t.Fatalf("%s: a lost reply must be unknown, got %+v", key, first)
		}
		found := s.lookup(t, key, req.Kind)
		if found.Status != want {
			t.Fatalf("%s: lookup says %+v, want %s", key, found, want)
		}
		s.restart(t)
		if again := s.send(t, key, req); !same(again, found) || !same(s.lookup(t, key, req.Kind), found) {
			t.Fatalf("%s: after a restart %+v, was %+v", key, again, found)
		}
		return found
	}
	one := lose("authorize-1", pay("unlucky"), payment.Approved)
	lose("capture-1", ending(payment.Capture, one.AuthorizationID), payment.Captured)
	two := lose("authorize-2", pay("unlucky-too"), payment.Approved)
	lose("void-two", ending(payment.Void, two.AuthorizationID), payment.Voided)
	if a, e := s.count(t, "authorizations", "true"), s.count(t, "settlements", "true"); a != 2 || e != 2 {
		t.Errorf("%d authorizations and %d settlements, want 2 and 2", a, e)
	}
	if n := s.count(t, "attempts", "handling = 'reply_lost'"); n != 4 {
		t.Errorf("%d replies lost, want 4", n)
	}
}

// The request vanishes before anything is stored. The client must not take
// silence for a decline, and the retry must work.
func TestTimeoutBeforeProcessingIsNotADecline(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.scenario(t, "ignored", provider.TimeoutFirst)
	try := func(key string, req payment.Request, want payment.Status) payment.Result {
		t.Helper()
		s.client = payment.NewClient(s.url, impatience)
		if first := s.send(t, key, req); first.Status != payment.Unknown || first.Final() || !strings.Contains(first.Reason, "Timeout") {
			t.Fatalf("%s: %+v", key, first)
		}
		if found := s.lookup(t, key, req.Kind); found.Status != payment.NotRecorded || found.Final() {
			t.Fatalf("%s: lookup of nothing: %+v", key, found)
		}
		if n := s.count(t, "operations", "operation_key = $2", key); n != 0 {
			t.Fatalf("%s: %d operations were stored", key, n)
		}
		s.restart(t) // must not bring the fault back
		second := s.send(t, key, req)
		if second.Status != want || !same(s.lookup(t, key, req.Kind), second) {
			t.Fatalf("%s: retry: %+v, want %s", key, second, want)
		}
		return second
	}
	a := try("authorize-1", pay("ignored"), payment.Approved)
	try("capture-1", ending(payment.Capture, a.AuthorizationID), payment.Captured)
	if a, e := s.count(t, "authorizations", "true"), s.count(t, "settlements", "true"); a != 1 || e != 1 {
		t.Errorf("%d authorizations and %d settlements", a, e)
	}
}

// A late answer is pending, gives nothing away, then becomes final once.
func TestLateAnswerGoesFromPendingToFinalOnce(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.scenario(t, "slow", provider.AnswerLate)
	first := s.send(t, "authorize-1", pay("slow"))
	if first.Status != payment.Pending || first.AvailableAt == nil || first.AuthorizationID != "" || first.Reason != "" || first.Final() {
		t.Fatalf("%+v", first)
	}
	var hidden string // the provider already knows
	if err := s.reader.QueryRow(context.Background(), `SELECT authorization_id FROM authorizations WHERE run_id = $1`, s.run).Scan(&hidden); err != nil {
		t.Fatal(err)
	}
	s.rejected(t, "capture-early", ending(payment.Capture, hidden), "AUTHORIZATION_NOT_FOUND")
	s.restart(t)
	seen := []payment.Result{first}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		seen = append(seen, s.lookup(t, "authorize-1", payment.Authorize), s.send(t, "authorize-1", pay("slow")))
		if seen[len(seen)-3].Final() {
			break
		}
	}
	last := seen[len(seen)-1]
	if last.Status != payment.Approved || last.AuthorizationID != hidden {
		t.Fatalf("%+v, want authorization %s", last, hidden)
	}
	final := false
	for i, r := range seen {
		if final = final || r.Final(); final && !same(r, last) || !final && !same(r, first) {
			t.Fatalf("answer %d went back or changed: %+v", i, r)
		}
	}
	s.scenario(t, "slow", provider.AnswerLate) // repeating the same choice is fine
	if r := s.send(t, "capture-1", ending(payment.Capture, hidden)); r.Status != payment.Captured {
		t.Fatalf("%+v", r)
	}
}

// Captures and voids race for one authorization under different keys.
func TestCaptureAndVoidExcludeEachOther(t *testing.T) {
	t.Parallel()
	s := open(t)
	wins := map[payment.Status]int{}
	for round := range 12 {
		a := s.send(t, fmt.Sprintf("authorize-%d", round), pay(fmt.Sprintf("buyer-%d", round)))
		results := make([]payment.Result, 12)
		var wg sync.WaitGroup
		for i := range results {
			kind := []payment.Kind{payment.Capture, payment.Void}[i%2]
			wg.Go(func() { results[i] = s.send(t, fmt.Sprintf("ending-%d-%d", round, i), ending(kind, a.AuthorizationID)) })
		}
		wg.Wait()
		var won payment.Result
		for _, r := range results {
			if r.Status == payment.Captured || r.Status == payment.Voided {
				if won.Status != "" {
					t.Fatalf("round %d ended twice: %+v and %+v", round, won, r)
				}
				won = r
			}
		}
		reason := map[payment.Status]string{payment.Captured: payment.ReasonAlreadyCaptured, payment.Voided: payment.ReasonAlreadyVoided}[won.Status]
		for _, r := range results {
			if r.OperationKey != won.OperationKey && (r.Status != payment.Refused || r.Reason != reason) {
				t.Errorf("round %d: %+v after %s", round, r, won.Status)
			}
		}
		wins[won.Status]++
	}
	t.Logf("12 authorizations, each ended once: %v", wins)
}

func TestKeyBelongsToOneRequest(t *testing.T) {
	t.Parallel()
	s := open(t)
	original := pay("mara")
	first := s.send(t, "the-key-1", original)
	for name, change := range map[string]func(*payment.Request){
		"amount":   func(r *payment.Request) { r.AmountMinor++ },
		"currency": func(r *payment.Request) { r.Currency = "EUR" },
		"buyer":    func(r *payment.Request) { r.BuyerID = "jonah" },
		"payment":  func(r *payment.Request) { r.PaymentID = "another" },
		"kind":     func(r *payment.Request) { *r = ending(payment.Void, first.AuthorizationID) },
	} {
		changed := original
		change(&changed)
		t.Run(name, func(t *testing.T) { s.rejected(t, "the-key-1", changed, "OPERATION_KEY_REUSED") })
	}
	// A caller that lost its key and made up a new one cannot pay twice.
	s.rejected(t, "the-key-2", original, "PAYMENT_ALREADY_SUBMITTED")
	if again := s.send(t, "the-key-1", original); !same(again, first) {
		t.Errorf("%+v, was %+v", again, first)
	}
	if a, e := s.count(t, "authorizations", "true"), s.count(t, "settlements", "true"); a != 1 || e != 0 {
		t.Errorf("%d authorizations, %d settlements", a, e)
	}
	// The same labels in another run are a different payment.
	other := *s
	other.run = id.New("run")
	if r := other.send(t, "the-key-1", original); r.Status != payment.Approved || r.AuthorizationID == first.AuthorizationID {
		t.Errorf("another run: %+v", r)
	}
	other.rejected(t, "capture-foreign", ending(payment.Capture, first.AuthorizationID), "AUTHORIZATION_NOT_FOUND")
}

func TestRequestsAreValidatedAndCarryNoFinancialData(t *testing.T) {
	t.Parallel()
	s := open(t)
	path := "/v1/runs/" + s.run + "/operations/some-key-1"
	good := `{"kind":"authorize","paymentId":"p","buyerId":"b","amountMinor":100,"currency":"USD"`
	for name, c := range map[string]struct {
		path, body string
		headers    map[string]string
		status     int
		code       string
	}{
		"card number":        {path, good + `,"cardNumber":"4242424242424242"}`, nil, 400, "INVALID_BODY"},
		"zero amount":        {path, strings.Replace(good, "100", "0", 1) + `}`, nil, 422, "INVALID_REQUEST"},
		"fractional amount":  {path, strings.Replace(good, "100", "1.5", 1) + `}`, nil, 400, "INVALID_BODY"},
		"too much":           {path, strings.Replace(good, "100", "100000001", 1) + `}`, nil, 422, "INVALID_REQUEST"},
		"unknown kind":       {path, `{"kind":"refund","authorizationId":"auth_aaaaaaaaaaaaaaaa"}`, nil, 422, "INVALID_REQUEST"},
		"capture with price": {path, `{"kind":"capture","authorizationId":"auth_aaaaaaaaaaaaaaaa","amountMinor":5}`, nil, 422, "INVALID_REQUEST"},
		"no authorization":   {path, `{"kind":"capture","authorizationId":"auth_aaaaaaaaaaaaaaaa"}`, nil, 404, "AUTHORIZATION_NOT_FOUND"},
		"short key":          {"/v1/runs/" + s.run + "/operations/x", good + `}`, nil, 422, "INVALID_OPERATION"},
		"bad run":            {"/v1/runs/nope/operations/some-key-1", good + `}`, nil, 422, "INVALID_OPERATION"},
		"foreign origin":     {path, good + `}`, map[string]string{"Origin": "https://example.com"}, 403, "FORBIDDEN_ORIGIN"},
		"foreign host":       {path, good + `}`, map[string]string{"Host": "rebound.example.com"}, 403, "FORBIDDEN_ORIGIN"},
		"unknown scenario":   {"/test/runs/" + s.run + "/buyers/b/scenario", `{"name":"explode"}`, nil, 422, "UNKNOWN_SCENARIO"},
	} {
		status, body := s.raw(t, "PUT", c.path, c.body, c.headers)
		if status != c.status || !strings.Contains(body, `"`+c.code+`"`) {
			t.Errorf("%s: %d %s, want %d %s", name, status, body, c.status, c.code)
		}
	}
	if n := s.count(t, "attempts", "true"); n != 0 {
		t.Errorf("%d attempts recorded for refused requests", n)
	}
	s.send(t, "some-key-1", pay("b"))
	if status, body := s.raw(t, "PUT", "/test/runs/"+s.run+"/buyers/b/scenario", `{"name":"decline"}`, nil); status != 409 || !strings.Contains(body, "SCENARIO_FIXED") {
		t.Errorf("a scenario changed after the buyer paid: %d %s", status, body)
	}
}

// What the database refuses even if the program asks, and who can reach it.
func TestProviderStorageIsAppendOnlyAndSeparate(t *testing.T) {
	t.Parallel()
	s := open(t)
	ctx := context.Background()
	a := s.send(t, "authorize-1", pay("mara"))
	s.send(t, "capture-1", ending(payment.Capture, a.AuthorizationID))
	conn := s.Connect(t, store.RoleProvider)
	const operation = `INSERT INTO operations SELECT run_id, $2, kind, fingerprint, $3, buyer_id, amount_minor, currency, $4, reason, authorization_id, accepted_at, available_at FROM operations WHERE run_id = $1 AND operation_key = $5`
	for name, c := range map[string]struct {
		code, constraint, sql string
		args                  []any
	}{
		"editing an answer":     {"42501", "", `UPDATE operations SET outcome = 'declined' WHERE run_id = $1`, []any{s.run}},
		"erasing an effect":     {"42501", "", `DELETE FROM settlements WHERE run_id = $1`, []any{s.run}},
		"erasing an attempt":    {"42501", "", `DELETE FROM attempts WHERE run_id = $1`, []any{s.run}},
		"second ending":         {"23505", "one_ending_per_authorization", `INSERT INTO settlements SELECT run_id, 'eff_aaaaaaaaaaaaaaaa', authorization_id, kind, 'other-key-1', created_at FROM settlements WHERE run_id = $1`, []any{s.run}},
		"second authorization":  {"23505", "one_authorization_per_operation", `INSERT INTO authorizations SELECT run_id, 'auth_aaaaaaaaaaaaaaaa', operation_key, created_at FROM authorizations WHERE run_id = $1`, []any{s.run}},
		"same payment, new key": {"23505", "one_authorize_per_payment", operation, []any{s.run, "other-key-1", "hold-mara", "approved", "authorize-1"}},
		"voided by a capture":   {"23514", "outcome_fits_kind", operation, []any{s.run, "other-key-1", "x", "voided", "capture-1"}},
		"decline without why":   {"23514", "", operation, []any{s.run, "other-key-1", "x", "declined", "authorize-1"}},
	} {
		_, err := conn.Exec(ctx, c.sql, c.args...)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != c.code || (c.constraint != "" && pg.ConstraintName != c.constraint) {
			t.Errorf("%s: got %v, want %s %s", name, err, c.code, c.constraint)
		}
	}
	bookings := testdb.Protected(t)
	for role, db := range map[string]testdb.DB{store.RoleApp: s.DB, store.RoleProvider: bookings} {
		other, err := pgx.Connect(ctx, db.URL(role))
		if err == nil {
			other.Close(ctx)
			t.Errorf("%s can enter the other service's database", role)
		}
	}
}

func TestContractMatchesRoutes(t *testing.T) {
	contracttest.Matches(t, "../../contracts/provider.openapi.yaml", (&provider.Server{}).Routes())
}
