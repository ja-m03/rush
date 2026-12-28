package audience

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"rush/contracts"
	"rush/internal/manifest"
	"rush/internal/mono"
	"rush/internal/trace"
)

func TestSameInputsSameBytes(t *testing.T) {
	for _, preset := range Presets() {
		first, err := Generate(preset, Seed)
		if err != nil {
			t.Fatal(err)
		}
		again, _ := Generate(preset, Seed)
		frozen, err := contracts.Manifests.ReadFile("manifests/" + preset + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, again) || !bytes.Equal(first, frozen) {
			t.Errorf("%s: generated twice equal: %v, equal to the committed file: %v", preset, bytes.Equal(first, again), bytes.Equal(first, frozen))
		}
		if other, _ := Generate(preset, Seed+1); bytes.Equal(first, other) {
			t.Errorf("%s: another seed changed nothing", preset)
		}
	}
	if _, err := Generate("../duel", Seed); err == nil {
		t.Error("an unknown preset was generated")
	}
}

// The first outputs of the published SplitMix64 for seed 1234567.
func TestDiceAreTheKnownGenerator(t *testing.T) {
	d := dice(1234567)
	for i, want := range []uint64{6457827717110365317, 3203168211198807973, 9817491932198370423, 4593380528125082431, 16408922859458223821} {
		if got := d.next(); got != want {
			t.Fatalf("output %d is %d, want %d", i, got, want)
		}
	}
}

// Every behavior the recipe asks for is there, as often as it says.
func TestCrowdsAreWhatTheySay(t *testing.T) {
	for preset, size := range map[string][2]int{"smoke": {200, 80}, "soak": {100, 40}, "show": {1500, 1000}, "rung-2500": {2500, 1000}, "rung-5000": {5000, 1000}, "release": {10000, 1000}} {
		m, err := manifest.Load(preset)
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Buyers) != size[0] || len(m.Seats) != size[1] || m.Generator != Generator {
			t.Errorf("%s: %d buyers, %d seats, generator %s", preset, len(m.Buyers), len(m.Seats), m.Generator)
		}
		got := map[string]int{}
		for _, b := range m.Buyers {
			got[b.Plan]++
			got["pay "+b.Payment]++
			got["lose "+b.Loses]++
			wishes := append([]string{b.TargetSeat}, b.AlsoWants...)
			slices.Sort(wishes)
			if len(slices.Compact(wishes)) != 4 {
				t.Fatalf("%s wants %v", b.BuyerID, wishes)
			}
		}
		r := recipes[preset]
		for what, want := range map[string]int{PlanBrowse: r.browse, PlanReconsider: r.reconsider, PlanForget: r.forget, "pay decline": r.declined,
			"pay timeout_first": r.timeoutFirst, "pay lose_first_reply": r.lostPay, "lose hold": r.losesHold, "lose checkout": r.losesCheckout} {
			if got[what] != want {
				t.Errorf("%s: %d times %q, want %d", preset, got[what], what, want)
			}
		}
	}
}

// Whatever a URL, a name, a proxy or a redirect says, the generator connects
// to this machine or not at all.
func TestGeneratorCannotLeaveThisMachine(t *testing.T) {
	reached := false
	proxy := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("http_proxy", proxy.URL)
	for _, base := range []string{"http://192.0.2.1:80", "http://10.0.0.1:8090", "http://[2001:db8::1]:80"} {
		u, _ := url.Parse(base)
		started := time.Now()
		_, err := newWire(u, 1).send(context.Background(), request{name: "x", method: "GET", path: "/"}, nil)
		if err == nil || !strings.Contains(err.Error(), "only talks to this machine") || time.Since(started) > time.Second {
			t.Errorf("%s: %v", base, err)
		}
	}
	if reached {
		t.Error("a request went through the proxy")
	}
	away := httptest.NewServer(http.RedirectHandler("http://192.0.2.1/", http.StatusFound))
	defer away.Close()
	u, _ := url.Parse(away.URL)
	if _, err := newWire(u, 1).send(context.Background(), request{name: "x", method: "GET", path: "/"}, nil); err == nil || !strings.Contains(err.Error(), "must not redirect") {
		t.Errorf("redirect: %v", err)
	}
	m, _ := manifest.Load("soak")
	for _, o := range []Options{{Service: "http://example.com", Provider: "http://127.0.0.1:1"}, {Service: "http://127.0.0.1:1", Provider: "http://example.com"}} {
		o.Manifest = m
		if j, err := Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "loopback") || j.RunID != "" {
			t.Errorf("%+v: %v", o.Service, err)
		}
	}
}

func TestRequestsShareABoundedNumberOfConnections(t *testing.T) {
	// The first three wait for each other, so all three connections are in use at once.
	var together sync.WaitGroup
	together.Add(3)
	var came atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if came.Add(1) <= 3 {
			together.Done()
			together.Wait()
		}
		w.Write([]byte("{}"))
	}))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	w := newWire(u, 3)
	defer w.close()
	done := make(chan error)
	for range 12 {
		go func() {
			_, err := w.send(context.Background(), request{name: "x", method: "GET", path: "/"}, nil)
			done <- err
		}()
	}
	for range 12 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	l := w.latency()
	if w.peak.Load() != 3 || w.opened.Load() > 3 || w.requests.Load() != 12 || len(l) != 1 || l[0].Count != 12 {
		t.Fatalf("peak %d, opened %d, requests %d, %+v", w.peak.Load(), w.opened.Load(), w.requests.Load(), l)
	}
}

// inLine tells when a request looks at its context, which it does while it waits for a connection.
type inLine struct {
	context.Context
	once  *sync.Once
	there chan struct{}
}

func (c inLine) Done() <-chan struct{} {
	c.once.Do(func() { close(c.there) })
	return c.Context.Done()
}

// Time in the generator's own line is not blamed on the service. The times are
// compared with each other and not with a limit, so a slow computer changes nothing.
func TestWaitingForAConnectionIsNotTheServicesTime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("{}")) }))
	defer server.Close()
	u, _ := url.Parse(server.URL)
	w := newWire(u, 1)
	defer w.close()

	w.slots <- struct{}{} // the only connection is taken
	there, done := make(chan struct{}), make(chan error)
	go func() {
		_, err := w.send(inLine{context.Background(), new(sync.Once), there}, request{name: "x", method: "GET", path: "/"}, nil)
		done <- err
	}()
	<-there
	began := mono.Now()
	time.Sleep(100 * time.Millisecond)
	freed := mono.Now()
	<-w.slots
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	waited, rest := ms(freed-began), ms(mono.Now()-freed)
	if l := w.latency(); len(l) != 1 || l[0].Count != 1 || l[0].QueuedP95 < waited || l[0].MaxMs > rest {
		t.Errorf("it waited at least %v ms and was served in at most %v ms, noted is %+v", waited, rest, l)
	}
}

func TestPreflightRefusesSurprises(t *testing.T) {
	for _, c := range []struct {
		buyers int
		heavy  bool
		cpus   int
		free   uint64
		ok     bool
	}{
		{200, false, 2, 600, true}, {200, false, 1, 600, false}, {200, false, 2, 500, false},
		{1500, false, 16, 9000, false}, {1500, true, 4, 2048, true}, {1500, true, 2, 9000, false},
		{10000, true, 4, 9000, false}, {10000, true, 8, 4096, true}, {10000, true, 8, 4000, false},
	} {
		if err := check(c.buyers, c.heavy, c.cpus, c.free); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if free, err := freeMemory(); err != nil || free == 0 {
		t.Errorf("free memory: %d MiB, %v", free, err)
	}
}

func TestPercentiles(t *testing.T) {
	var d []time.Duration
	for i := 1; i <= 100; i++ {
		d = append(d, time.Duration(i)*time.Millisecond)
	}
	if a, b, c, e := percentile(d, 0.5), percentile(d, 0.95), percentile(d, 0.99), percentile(d, 1); a != 50 || b != 95 || c != 99 || e != 100 {
		t.Errorf("%v %v %v %v", a, b, c, e)
	}
	if percentile(d[:1], 0.99) != 1 || percentile(nil, 0.5) != 0 {
		t.Error("small samples")
	}
}

func TestTotalsCoverEverybody(t *testing.T) {
	var j trace.Audience
	var people []*actor
	for _, o := range []string{trace.Booked, trace.Failed, trace.Interrupted, trace.Dropped, trace.NeverStarted, trace.Browsed} {
		people = append(people, &actor{seen: trace.Actor{Outcome: o}})
	}
	count(&j, people)
	if x := j.Totals; x.Planned != 6 || x.Started != 4 || x.Finished != 3 || x.Interrupted != 1 || x.Dropped != 1 || x.NeverStarted != 1 || len(j.Actors) != 6 {
		t.Fatalf("%+v", x)
	}
}
