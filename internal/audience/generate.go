// Package audience simulates a crowd. It writes frozen descriptions of who
// comes, when, and what they do, and then sends those people to a local
// service over HTTP. It knows the public API and nothing about the database.
package audience

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"rush/internal/manifest"
)

// Generator names the rules below. Changing any of them needs a new name,
// because the same seed would then describe other people.
const Generator = "audience-1"

// Seed is the one the committed files use.
const Seed = 42

const (
	event = "Night Service · Brooklyn"
	venue = "Pier 09"
)

// Plans of a simulated buyer. What becomes of them is decided by the run.
const (
	PlanBuy        = "buy"
	PlanBrowse     = "browse"     // looks at seats and goes away
	PlanReconsider = "reconsider" // gives the first seat back and takes another
	PlanForget     = "forget"     // holds a seat and comes back too late
)

// Replies a buyer can lose. They send the same request again.
const (
	LosesHold     = "hold"
	LosesCheckout = "checkout"
)

// Presets are the workloads, smallest first. The two rungs are release with fewer
// people and nothing else changed, for measuring what a larger crowd does.
func Presets() []string {
	return []string{"duel", "collision", "smoke", "soak", "show", "rung-2500", "rung-5000", "release"}
}

// recipe describes a mixed crowd. Counts are exact, so a run that is large
// enough to matter always contains every behavior.
type recipe struct {
	buyers, rows                    int // rows of 40 seats, from A unless firstRow says otherwise
	firstRow                        int
	hotRows                         int // this many rows in front are the first choice of most people
	arriveMs                        int
	browse, reconsider, forget      int
	declined, timeoutFirst, lostPay int // what the payment service does to some buyers
	losesHold, losesCheckout        int
	patienceMs                      [2]int
	queue                           manifest.Queue
	holdMs, payMs, maxRunMs         int
	load                            manifest.Clients
}

// smaller is the same recipe for a part of the people, every behavior included.
func (r recipe) smaller(buyers int) recipe {
	for _, n := range []*int{&r.browse, &r.reconsider, &r.forget, &r.declined, &r.timeoutFirst, &r.lostPay, &r.losesHold, &r.losesCheckout} {
		*n = *n * buyers / r.buyers
	}
	r.buyers = buyers
	return r
}

func init() {
	recipes["rung-2500"] = recipes["release"].smaller(2500)
	recipes["rung-5000"] = recipes["release"].smaller(5000)
}

var recipes = map[string]recipe{
	"smoke": {buyers: 200, rows: 2, firstRow: 2, hotRows: 1, arriveMs: 5000,
		browse: 14, reconsider: 16, forget: 10, declined: 14, timeoutFirst: 4, lostPay: 4, losesHold: 8, losesCheckout: 8,
		patienceMs: [2]int{2000, 7000}, queue: manifest.Queue{Slots: 20, WaitingLimit: 30, GrantTTLMs: 6000, AdmitPerSecond: 40},
		holdMs: 2500, payMs: 8000, maxRunMs: 30_000, load: manifest.Clients{MaxActors: 200, Connections: 32}},
	"soak": {buyers: 100, rows: 1, firstRow: 2, hotRows: 1, arriveMs: 2500,
		browse: 7, reconsider: 8, forget: 5, declined: 7, timeoutFirst: 2, lostPay: 2, losesHold: 4, losesCheckout: 4,
		patienceMs: [2]int{1500, 5000}, queue: manifest.Queue{Slots: 12, WaitingLimit: 15, GrantTTLMs: 5000, AdmitPerSecond: 25},
		holdMs: 2000, payMs: 8000, maxRunMs: 20_000, load: manifest.Clients{MaxActors: 100, Connections: 16}},
	"show": {buyers: 1500, rows: 25, hotRows: 5, arriveMs: 15_000,
		browse: 90, reconsider: 90, forget: 45, declined: 60, timeoutFirst: 15, lostPay: 15, losesHold: 30, losesCheckout: 30,
		patienceMs: [2]int{4000, 20_000}, queue: manifest.Queue{Slots: 60, WaitingLimit: 250, GrantTTLMs: 8000, AdmitPerSecond: 150},
		holdMs: 4000, payMs: 15_000, maxRunMs: 60_000, load: manifest.Clients{MaxActors: 1500, Connections: 48}},
	"release": {buyers: 10_000, rows: 25, hotRows: 5, arriveMs: 30_000,
		browse: 800, reconsider: 500, forget: 200, declined: 300, timeoutFirst: 50, lostPay: 50, losesHold: 150, losesCheckout: 100,
		patienceMs: [2]int{5000, 40_000}, queue: manifest.Queue{Slots: 250, WaitingLimit: 2500, GrantTTLMs: 10_000, AdmitPerSecond: 400},
		holdMs: 5000, payMs: 30_000, maxRunMs: 120_000, load: manifest.Clients{MaxActors: 6000, Connections: 64}},
}

// Generate writes a preset's manifest. The same preset and seed give the same
// bytes on every machine. The seed fixes what people intend to do. Who wins a
// seat still depends on the run.
func Generate(preset string, seed int64) ([]byte, error) {
	switch preset {
	case "duel": // two named people, nothing to draw
		return duel(seed), nil
	case "collision":
		return collision(seed)
	}
	r, ok := recipes[preset]
	if !ok {
		return nil, fmt.Errorf("unknown preset %q", preset)
	}
	return r.write(preset, seed)
}

// dice is SplitMix64, written out so that no library update can change a file.
type dice uint64

func (d *dice) next() uint64 {
	*d += 0x9e3779b97f4a7c15
	z := uint64(*d)
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (d *dice) below(n int) int { return int(d.next() % uint64(n)) }

func (d *dice) between(r [2]int) int { return r[0] + d.below(r[1]-r[0]+1) }

func shuffle[T any](d *dice, s []T) {
	for i := len(s) - 1; i > 0; i-- {
		j := d.below(i + 1)
		s[i], s[j] = s[j], s[i]
	}
}

// deal gives each of n people one of the labels, as often as asked. Everybody
// else gets the empty one.
func deal(d *dice, n int, counts ...any) []string {
	out := make([]string, 0, n)
	for i := 0; i < len(counts); i += 2 {
		for range counts[i+1].(int) {
			out = append(out, counts[i].(string))
		}
	}
	out = append(out, make([]string, n-len(out))...)
	shuffle(d, out)
	return out
}

// arrival is when the doors-open rush sends somebody: 40% come in the first
// fifth of the time, 45% in the next half, 15% trickle in at the end.
func arrival(d *dice, window int) int {
	switch p := d.below(100); {
	case p < 40:
		return d.below(window / 5)
	case p < 85:
		return window/5 + d.below(window/2)
	default:
		return window*7/10 + d.below(window-window*7/10)
	}
}

var names = []string{"Mara", "Jonah", "Priya", "Tomas", "Aiko", "Leon", "Noor", "Elif", "Ravi", "Greta", "Samir", "Bea",
	"Ines", "Kofi", "Lena", "Mateo", "Nadia", "Oskar", "Pilar", "Quinn", "Rosa", "Sven", "Talia", "Umar", "Vera", "Wes",
	"Ximena", "Yusuf", "Zoe", "Anouk", "Bram", "Chidi", "Dana", "Emre", "Farah", "Goran", "Hana", "Ivo", "June", "Kai"}

func (r recipe) write(preset string, seed int64) ([]byte, error) {
	m := manifest.Manifest{Schema: 1, ID: preset, Generator: Generator, Seed: seed, Event: event, Venue: venue,
		Eligibility: "queue", Queue: &r.queue, Approval: "scripted", HoldTTLMs: r.holdMs, PriceMinor: 8500, Currency: "USD",
		PaymentTTLMs: r.payMs, MaxRunMs: r.maxRunMs, Clients: &r.load}
	seat := func(row, n int) string { return fmt.Sprintf("%c-%02d", 'A'+r.firstRow+row, n+1) }
	for row := range r.rows {
		for n := range 40 {
			m.Seats = append(m.Seats, seat(row, n))
		}
	}
	// A stream of its own for each question, so a new one does not change the rest.
	stream := func(question uint64) *dice {
		d := dice(uint64(seed)*0x9e3779b97f4a7c15 ^ question<<48)
		d.next()
		return &d
	}
	times := stream(1)
	arrivals := make([]int, r.buyers)
	for i := range arrivals {
		arrivals[i] = arrival(times, r.arriveMs)
	}
	slices.Sort(arrivals) // people are numbered as they arrive
	plans := deal(stream(2), r.buyers, PlanBrowse, r.browse, PlanReconsider, r.reconsider, PlanForget, r.forget)
	payments := deal(stream(3), r.buyers, "decline", r.declined, "timeout_first", r.timeoutFirst, "lose_first_reply", r.lostPay)
	losses := deal(stream(4), r.buyers, LosesHold, r.losesHold, LosesCheckout, r.losesCheckout)
	wishes, habits := stream(5), stream(6)
	digits := len(fmt.Sprint(r.buyers))
	for i := range r.buyers {
		row := wishes.below(r.rows)
		if wishes.below(100) < 60 {
			row = wishes.below(r.hotRows)
		}
		wants := []string{seat(row, wishes.below(40))}
		for len(wants) < 4 { // then something beside it, and after that anything
			other := min(max(row-1+wishes.below(3), 0), r.rows-1)
			if len(wants) > 1 {
				other = wishes.below(r.rows)
			}
			if s := seat(other, wishes.below(40)); !slices.Contains(wants, s) {
				wants = append(wants, s)
			}
		}
		if plans[i] == "" {
			plans[i] = PlanBuy
		}
		m.Buyers = append(m.Buyers, manifest.Buyer{
			BuyerID: fmt.Sprintf("buyer-%0*d", digits, i+1), Alias: fmt.Sprintf("%0*d", digits, i+1), Name: names[habits.below(len(names))],
			TargetSeat: wants[0], AlsoWants: wants[1:], ArrivesMs: arrivals[i], Plan: plans[i],
			ThinksMs: habits.between([2]int{80, 600}), DecidesMs: habits.between([2]int{80, 500}), PatienceMs: habits.between(r.patienceMs),
			Payment: payments[i], Loses: losses[i],
		})
	}
	return render(m, false)
}

func collision(seed int64) ([]byte, error) {
	m := manifest.Manifest{Schema: 1, ID: "collision", Generator: "counted-1", Seed: seed, Event: event, Venue: venue, Seats: []string{"C-07"},
		Eligibility: "all", Approval: "immediate", HoldTTLMs: 120_000, PriceMinor: 8500, Currency: "USD", PaymentTTLMs: 60_000, MaxRunMs: 20_000}
	for i := range 100 {
		n := fmt.Sprintf("%03d", i+1)
		m.Buyers = append(m.Buyers, manifest.Buyer{BuyerID: "buyer-" + n, Alias: n, Name: "Buyer " + n, TargetSeat: "C-07"})
	}
	return render(m, true)
}

func duel(seed int64) []byte {
	return fmt.Appendf(nil, `{
  "schema": 1,
  "id": "duel",
  "generator": "hand-written-1",
  "seed": %d,
  "event": "%s",
  "venue": "%s",
  "seats": ["C-07"],
  "buyers": [
    { "buyerId": "buyer-a", "alias": "A", "name": "Mara", "targetSeat": "C-07" },
    { "buyerId": "buyer-b", "alias": "B", "name": "Jonah", "targetSeat": "C-07" }
  ],
  "eligibility": "all",
  "approval": "immediate",
  "holdTtlMs": 120000,
  "priceMinor": 8500,
  "currency": "USD",
  "paymentTtlMs": 60000,
  "maxRunMs": 10000
}
`, seed, event, venue)
}

// render writes one line per field and one per buyer, so a change is readable
// in a diff. tallSeats puts every seat on its own line too.
func render(m manifest.Manifest, tallSeats bool) ([]byte, error) {
	var b bytes.Buffer
	enc := func(v any) string {
		var one bytes.Buffer
		e := json.NewEncoder(&one)
		e.SetEscapeHTML(false)
		if err := e.Encode(v); err != nil {
			panic(err) // plain structs of strings and numbers
		}
		return string(bytes.TrimSpace(one.Bytes()))
	}
	line := func(name string, v any) { fmt.Fprintf(&b, "  %q: %s,\n", name, enc(v)) }
	b.WriteString("{\n")
	line("schema", m.Schema)
	line("id", m.ID)
	line("generator", m.Generator)
	line("seed", m.Seed)
	line("event", m.Event)
	line("venue", m.Venue)
	if tallSeats {
		b.WriteString("  \"seats\": [\n")
		for i, s := range m.Seats {
			fmt.Fprintf(&b, "    %q%s\n", s, comma(i, len(m.Seats)))
		}
		b.WriteString("  ],\n")
	} else {
		line("seats", m.Seats)
	}
	b.WriteString("  \"buyers\": [\n")
	for i, x := range m.Buyers {
		fmt.Fprintf(&b, "    %s%s\n", enc(x), comma(i, len(m.Buyers)))
	}
	b.WriteString("  ],\n")
	line("eligibility", m.Eligibility)
	if m.Queue != nil {
		line("queue", m.Queue)
	}
	line("approval", m.Approval)
	line("holdTtlMs", m.HoldTTLMs)
	line("priceMinor", m.PriceMinor)
	line("currency", m.Currency)
	line("paymentTtlMs", m.PaymentTTLMs)
	if m.Clients != nil {
		line("clients", m.Clients)
	}
	fmt.Fprintf(&b, "  \"maxRunMs\": %d\n}\n", m.MaxRunMs)
	return b.Bytes(), nil
}

func comma(i, n int) string {
	if i < n-1 {
		return ","
	}
	return ""
}
