// Package metrics counts and times what the services do, in the format that
// Prometheus reads. Nothing in it is needed to sell a seat.
//
// Every label has a closed list of values, and every combination exists from the
// start. The number of series is therefore fixed when a process starts. Buyers,
// runs, seats and requests are never labels. They are found through a trace.
package metrics

import (
	"net/http"
	"slices"
	"time"

	"rush/internal/build"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Other stands for every value that is not on a label's list.
const Other = "other"

type label struct {
	name   string
	values []string
}

func one(name string, values ...string) label {
	return label{name, append(slices.Clone(values), Other)}
}

// known replaces what is not on the list, so a value from outside can never
// create a series.
func (l label) known(v string) string {
	if slices.Contains(l.values, v) {
		return v
	}
	return Other
}

// each calls do with every combination of the labels' values.
func each(labels []label, do func(values ...string)) {
	if len(labels) == 0 {
		do()
		return
	}
	for _, v := range labels[0].values {
		each(labels[1:], func(rest ...string) { do(append([]string{v}, rest...)...) })
	}
}

func names(labels []label) (n []string) {
	for _, l := range labels {
		n = append(n, l.name)
	}
	return n
}

func fit(labels []label, values []string) []string {
	out := make([]string, len(labels))
	for i, l := range labels {
		out[i] = l.known(values[i])
	}
	return out
}

type counter struct {
	labels []label
	vec    *prometheus.CounterVec
}

func newCounter(r prometheus.Registerer, name, help string, labels ...label) *counter {
	c := &counter{labels, prometheus.NewCounterVec(prometheus.CounterOpts{Name: name, Help: help}, names(labels))}
	each(labels, func(values ...string) { c.vec.WithLabelValues(values...) })
	r.MustRegister(c.vec)
	return c
}

func (c *counter) add(n int, values ...string) {
	c.vec.WithLabelValues(fit(c.labels, values)...).Add(float64(n))
}

type histogram struct {
	labels []label
	vec    *prometheus.HistogramVec
}

func newHistogram(r prometheus.Registerer, name, help string, buckets []float64, labels ...label) *histogram {
	h := &histogram{labels, prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: name, Help: help, Buckets: buckets}, names(labels))}
	each(labels, func(values ...string) { h.vec.WithLabelValues(values...) })
	r.MustRegister(h.vec)
	return h
}

// seen adds one duration. A trace is attached as an exemplar, one for each
// bucket and never a label, so a slow bucket leads to a payment that was slow.
func (h *histogram) seen(took time.Duration, trace string, values ...string) {
	o := h.vec.WithLabelValues(fit(h.labels, values)...)
	if with, ok := o.(prometheus.ExemplarObserver); ok && trace != "" {
		with.ObserveWithExemplar(took.Seconds(), prometheus.Labels{"trace": trace})
		return
	}
	o.Observe(took.Seconds())
}

// From a millisecond, a claim nobody contests, to a request that ran out of time.
var short = []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}

// From a payment without trouble to one that only just made it, or did not.
var long = []float64{.05, .1, .25, .5, 1, 2, 5, 10, 20, 30, 60, 120}

// Service is what every one of the programs reports.
type Service struct {
	registry *prometheus.Registry
	requests *counter
	latency  *histogram
}

func newService(name string, routes []string, pools map[string]*pgxpool.Pool) *Service {
	r := prometheus.NewRegistry()
	slices.Sort(routes)
	route := one("route", append(routes, "/")...)
	s := &Service{registry: r,
		requests: newCounter(r, "rush_http_requests_total", "Answered requests by route pattern and class of status. Refusals that keep a sale correct are 4xx.",
			route, one("status", "1xx", "2xx", "3xx", "4xx", "5xx", "aborted")),
		latency: newHistogram(r, "rush_http_request_duration_seconds", "From the first line of a request to the end of its answer. Open sockets are not in it.", short, route)}
	info := prometheus.NewGauge(prometheus.GaugeOpts{Name: "rush_build_info", Help: "Always 1. The labels name the program and the source it was built from.",
		ConstLabels: prometheus.Labels{"service": name, "revision": build.Revision}})
	info.Set(1)
	r.MustRegister(info, collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}), poolView(pools))
	return s
}

// Request counts one request. The route is the pattern it matched, never its path.
func (s *Service) Request(route string, status int, took time.Duration) {
	class := "aborted"
	if status >= 100 && status < 600 {
		class = string(rune('0'+status/100)) + "xx"
	}
	if route == "" {
		route = "/"
	}
	s.requests.add(1, route, class)
	if status != http.StatusSwitchingProtocols {
		s.latency.seen(took, "", route)
	}
}

// Handler answers a scrape. Exemplars are sent to whoever asks for OpenMetrics.
func (s *Service) Handler() http.HandlerFunc {
	return promhttp.HandlerFor(s.registry, promhttp.HandlerOpts{EnableOpenMetrics: true, MaxRequestsInFlight: 4}).ServeHTTP
}

// Registry is for tests that count the series.
func (s *Service) Registry() *prometheus.Registry { return s.registry }

// view reads numbers that are kept elsewhere at the moment of a scrape.
type view struct {
	described []*prometheus.Desc
	read      func(chan<- prometheus.Metric)
}

func (v *view) Describe(to chan<- *prometheus.Desc) {
	for _, d := range v.described {
		to <- d
	}
}
func (v *view) Collect(to chan<- prometheus.Metric) { v.read(to) }

func poolView(pools map[string]*pgxpool.Pool) *view {
	used := prometheus.NewDesc("rush_db_connections", "Connections by pool. In use and idle add up to those that are open.", []string{"pool", "state"}, nil)
	limit := prometheus.NewDesc("rush_db_connections_max", "The most connections a pool may open.", []string{"pool"}, nil)
	waits := prometheus.NewDesc("rush_db_pool_waits_total", "Times that no connection was free and somebody had to wait for one.", []string{"pool"}, nil)
	waited := prometheus.NewDesc("rush_db_pool_wait_seconds_total", "Time spent waiting for a connection.", []string{"pool"}, nil)
	return &view{[]*prometheus.Desc{used, limit, waits, waited}, func(to chan<- prometheus.Metric) {
		for name, pool := range pools {
			if pool == nil {
				continue
			}
			st := pool.Stat()
			to <- prometheus.MustNewConstMetric(used, prometheus.GaugeValue, float64(st.AcquiredConns()), name, "used")
			to <- prometheus.MustNewConstMetric(used, prometheus.GaugeValue, float64(st.IdleConns()), name, "idle")
			to <- prometheus.MustNewConstMetric(limit, prometheus.GaugeValue, float64(st.MaxConns()), name)
			to <- prometheus.MustNewConstMetric(waits, prometheus.CounterValue, float64(st.EmptyAcquireCount()), name)
			to <- prometheus.MustNewConstMetric(waited, prometheus.CounterValue, st.EmptyAcquireWaitTime().Seconds(), name)
		}
	}}
}
