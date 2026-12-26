package audience

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rush/internal/local"
	"rush/internal/mono"
	"rush/internal/trace"
)

// maxReply is enough for the sessions of ten thousand buyers.
const maxReply = 8 << 20

// wire is the generator's side of the network: a fixed number of connections to
// one address on this machine, and a stopwatch on every request.
type wire struct {
	base   string
	client *http.Client
	slots  chan struct{} // one per connection

	requests, inFlight, peak, opened atomic.Int64
	mu                               sync.Mutex
	taken                            map[[2]string]*sample
}

type sample struct{ service, queued []time.Duration }

func newWire(base *url.URL, connections int) *wire {
	w := &wire{base: base.String(), slots: make(chan struct{}, connections), taken: map[[2]string]*sample{}}
	w.client = local.Client(connections, 0) // each request has a limit of its own
	w.client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		w.opened.Add(1)
		return local.Dial(ctx, network, address)
	}
	return w
}

func (w *wire) close() { w.client.CloseIdleConnections() }

type request struct {
	name, method, path string
	header             http.Header
	body               any
}

type answer struct {
	Status     int
	Code       string
	Replayed   bool
	RetryAfter time.Duration
}

func (a answer) kind() string {
	switch {
	case a.Status == 0:
		return "none"
	case a.Status < 400:
		return "ok"
	case a.Status == http.StatusTooManyRequests:
		return "busy"
	case a.Status >= 500:
		return "unavailable"
	default:
		return "refused"
	}
}

// send performs one request. Any HTTP answer is a result, an error means that
// there was none.
func (w *wire) send(ctx context.Context, q request, into any) (a answer, err error) {
	asked := mono.Now()
	select {
	case w.slots <- struct{}{}:
	case <-ctx.Done():
		return a, ctx.Err()
	}
	defer func() { <-w.slots }()
	w.requests.Add(1)
	open := w.inFlight.Add(1)
	defer w.inFlight.Add(-1)
	for p := w.peak.Load(); open > p && !w.peak.CompareAndSwap(p, open); p = w.peak.Load() {
	}
	sent := mono.Now()
	defer func() { w.record(q.name, a.kind(), mono.Now()-sent, sent-asked) }()

	var body io.Reader
	if q.body != nil {
		raw, err := json.Marshal(q.body)
		if err != nil {
			return a, err
		}
		body = bytes.NewReader(raw)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, q.method, w.base+q.path, body)
	if err != nil {
		return a, err
	}
	for k, v := range q.header {
		req.Header[k] = v
	}
	res, err := w.client.Do(req)
	if err != nil {
		return a, err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxReply))
	if err != nil {
		return a, err
	}
	a.Status, a.Replayed = res.StatusCode, res.Header.Get("Idempotent-Replayed") == "true"
	if res.Header.Get("Retry-After") != "" {
		a.RetryAfter = time.Second // the service never says anything else
	}
	if a.Status >= 400 {
		var problem struct {
			Code string `json:"code"`
		}
		err = json.Unmarshal(raw, &problem)
		a.Code = problem.Code
	}
	if err == nil && into != nil {
		err = json.Unmarshal(raw, into)
	}
	if err != nil {
		return a, fmt.Errorf("%s %s answered %d with something unreadable: %w", q.method, q.path, a.Status, err)
	}
	return a, nil
}

func (w *wire) record(name, kind string, service, queued time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := [2]string{name, kind}
	s := w.taken[key]
	if s == nil {
		s = &sample{}
		w.taken[key] = s
	}
	s.service, s.queued = append(s.service, service), append(s.queued, queued)
}

// percentile is the smallest measurement that at least p of them do not exceed.
func percentile(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return ms(sorted[max(int(math.Ceil(p*float64(len(sorted))))-1, 0)])
}

func ms(d time.Duration) float64 { return math.Round(float64(d.Microseconds())/10) / 100 }

func (w *wire) latency() (out []trace.Latency) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, s := range w.taken {
		slices.Sort(s.service)
		slices.Sort(s.queued)
		out = append(out, trace.Latency{Request: key[0], Answer: key[1], Count: len(s.service), P50Ms: percentile(s.service, 0.5),
			P95Ms: percentile(s.service, 0.95), P99Ms: percentile(s.service, 0.99), MaxMs: percentile(s.service, 1), QueuedP95: percentile(s.queued, 0.95)})
	}
	slices.SortFunc(out, func(a, b trace.Latency) int {
		return cmp.Or(strings.Compare(a.Request, b.Request), strings.Compare(a.Answer, b.Answer))
	})
	return out
}
