package model

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"
)

// Step is one thing that happens. References wrap around: hold 7 of 3 is hold 1.
// So every sequence stays valid when steps are taken out of it, and a step that
// refers to nothing is skipped.
type Step struct {
	Do    string `json:"do"`
	Buyer int    `json:"buyer,omitempty"` // for cancel and checkout: how far from the owner, 0 is the owner
	Seat  int    `json:"seat,omitempty"`
	Hold  int    `json:"hold,omitempty"`
	Which int    `json:"which,omitempty"` // an earlier command, or an earlier lease
	Ms    int    `json:"ms,omitempty"`
	With  *Step  `json:"with,omitempty"` // at the same moment
}

// What a step can do besides the operations below.
const (
	Again  = "again"  // an earlier command once more, unchanged
	Reuse  = "reuse"  // its key with another target
	Wait   = "wait"   // Ms pass
	Until  = "until"  // to Ms before (negative) or after a hold's deadline
	Lost   = "lost"   // the provider acts and nobody hears of it
	Expiry = "expiry" // an old lease runs out
)

// The operations a system under test has to offer.
const (
	OpHold     = "hold"
	OpCancel   = "cancel"
	OpCheckout = "checkout"
	OpSweep    = "sweep"
	OpTake     = "take"
	OpGiveBack = "give back"
	OpReply    = "reply"    // a worker reports the provider's answer
	OpCallback = "callback" // the provider reports it
	OpEffect   = "effect"   // the provider acts, no answer arrives
	OpReopen   = "reopen"   // payments that were given up get a new budget
)

// Case is one sequence with everything it needs to run again.
type Case struct {
	Schema   int    `json:"schema"`
	Name     string `json:"name,omitempty"`
	Seed     uint64 `json:"seed"`
	Buyers   int    `json:"buyers"`
	Seats    int    `json:"seats"`
	Declines []int  `json:"declines,omitempty"` // buyers whose payments the provider refuses
	Steps    []Step `json:"steps"`
	Found    *Found `json:"found,omitempty"`
}

// Found is how a sequence got into the collection.
type Found struct {
	By         string `json:"by"`
	Steps      int    `json:"stepsWhenFound"`
	Tries      int    `json:"triesToShrink"`
	Difference string `json:"difference"`
}

// Call is a step with its references filled in.
type Call struct {
	Op                string
	Buyer, Seat, Hold int
	HoldID, Key       string
	Lease             int
	Operation         string // the service's key of that lease's job
	Token             int64
	Job               *jobID // what the service took
}

// Answer is what came back. Status, Code and Version are for buyers, Effect for
// payment answers, Token for workers.
type Answer struct {
	Status   int
	Code     string
	Version  int64
	Replayed bool
	Hold     int // -1 for none
	Effect   string
	Refused  string // an error instead of an answer
	Token    int64
}

// Seat as anybody sees it.
type Seat struct {
	State   string
	Version int64
	Hold    int
}

// Got is an answer in the system's own names.
type Got struct {
	Answer
	HoldID, CheckoutID string
	Operation          string // of a job that was taken, empty for none
}

// GotSeat is a seat in the system's own names.
type GotSeat struct {
	State   string
	Version int64
	HoldID  string
}

// System is whatever is compared with the model.
type System interface {
	// Do makes one call. now is the time since the start. Two calls may come at once.
	Do(c Call, now time.Duration) (Got, error)
	Seats() ([]GotSeat, error)
}

// Repeatable is a System that takes two calls at once in the order they were
// written. A search in it gives the same result every time. The real service
// is not one: there the two really meet.
type Repeatable interface{ TakesTurns() }

// Difference is the first step at which the two did not agree.
type Difference struct {
	Step int
	What string
}

func (d *Difference) Error() string { return fmt.Sprintf("step %d, %s", d.Step+1, d.What) }

// play is one sequence under way. It knows which of the system's names belong
// to which reservation of the model.
type play struct {
	m         *Machine
	sys       System
	holds     []string // by the model's number
	checkouts map[string]int
	leases    []string // operation keys
	keys      int
	Seen      map[string]int // answers by name, to know what a set of sequences has reached
}

// Run plays a sequence on both sides, and then lets the sale finish. It returns
// the first difference, or nil.
func Run(c Case, sys System) (seen map[string]int, diff *Difference, err error) {
	p := &play{m: NewMachine(c), sys: sys, checkouts: map[string]int{}, Seen: map[string]int{}}
	for i, s := range c.Steps {
		if what, err := p.step(c, s); err != nil || what != "" {
			return p.Seen, difference(i, what), err
		}
	}
	what, err := p.finish(c)
	return p.Seen, difference(len(c.Steps), what), err
}

func difference(step int, what string) *Difference {
	if what == "" {
		return nil
	}
	return &Difference{step, what}
}

func (p *play) step(c Case, s Step) (string, error) {
	p.m.pass(tick)
	switch s.Do {
	case Wait:
		p.m.pass(time.Duration(s.Ms) * time.Millisecond)
		return "", nil
	case Until:
		if len(p.m.holds) > 0 {
			if d := p.m.holds[s.Hold%len(p.m.holds)].until + time.Duration(s.Ms)*time.Millisecond - p.m.now; d > 0 {
				p.m.pass(d)
			}
		}
		return "", nil
	case Expiry:
		if len(p.m.leases) > 0 {
			if d := p.m.jobs[p.m.leases[s.Which%len(p.m.leases)].job].leased + tick - p.m.now; d > 0 {
				p.m.pass(d)
			}
		}
		return "", nil
	}
	first, ok := p.resolve(c, s)
	if !ok {
		return "", nil
	}
	if s.With == nil {
		return p.one(first)
	}
	second, ok := p.resolve(c, *s.With)
	if !ok {
		return p.one(first)
	}
	return p.both(first, second)
}

// resolve fills in what a step refers to. It returns false if that does not exist yet.
func (p *play) resolve(c Case, s Step) (Call, bool) {
	m, call := p.m, Call{Op: s.Do}
	fresh := func() string { p.keys++; return fmt.Sprintf("sequence-key-%04d", p.keys) }
	switch s.Do {
	case OpHold:
		call.Buyer, call.Seat, call.Key = s.Buyer%c.Buyers, s.Seat%c.Seats, fresh()
	case OpCancel, OpCheckout:
		if len(m.holds) == 0 {
			return call, false
		}
		call.Hold = s.Hold % len(m.holds)
		call.Buyer, call.HoldID, call.Key = (m.holds[call.Hold].buyer+s.Buyer)%c.Buyers, p.holds[call.Hold], fresh()
	case Again, Reuse:
		if len(m.commands) == 0 {
			return call, false
		}
		call = m.commands[s.Which%len(m.commands)].call
		if s.Do == Reuse {
			if call.Op == OpHold && c.Seats == 1 || call.Op != OpHold && len(m.holds) == 1 {
				return call, false // there is no other target
			}
			if call.Op == OpHold {
				call.Seat = (call.Seat + 1) % c.Seats
			} else {
				call.Hold = (call.Hold + 1) % len(m.holds)
				call.HoldID = p.holds[call.Hold]
			}
		}
	case OpSweep, OpTake, OpReopen:
	case OpGiveBack, OpReply, OpCallback, Lost:
		if len(m.leases) == 0 {
			return call, false
		}
		call.Lease = s.Which % len(m.leases)
		call.Operation, call.Token = p.leases[call.Lease], m.leases[call.Lease].token
		if s.Do == Lost {
			call.Op = OpEffect
		}
	default:
		panic("unknown step " + s.Do)
	}
	return call, true
}

// one sends a call to both sides and compares answer and seats.
func (p *play) one(c Call) (string, error) {
	got, err := p.sys.Do(c, p.m.now)
	if err != nil || c.Op == OpEffect {
		return "", err
	}
	want, ok := p.agree(p.m, []Call{c}, []Got{got})
	if !ok {
		return fmt.Sprintf("%s: wanted %s, got %s", p.describe(c), want, p.show(got)), nil
	}
	return p.seats(p.describe(c))
}

// both sends two calls at the same moment. The service may take them in either
// order, but it has to be one of the two.
func (p *play) both(a, b Call) (string, error) {
	calls, got, errs := []Call{a, b}, make([]Got, 2), make([]error, 2)
	var wg sync.WaitGroup
	_, turns := p.sys.(Repeatable)
	for i := range calls {
		wg.Go(func() { got[i], errs[i] = p.sys.Do(calls[i], p.m.now) })
		if turns {
			wg.Wait()
		}
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return "", err
		}
	}
	what := p.describe(a) + " and " + p.describe(b) + " at once"
	var wanted []string
	seats, err := p.sys.Seats()
	if err != nil {
		return "", err
	}
	for _, order := range [][]int{{0, 1}, {1, 0}} {
		try := &play{m: p.m.clone(), sys: p.sys, holds: slices.Clone(p.holds), checkouts: copyOf(p.checkouts), leases: slices.Clone(p.leases), keys: p.keys, Seen: copyOf(p.Seen)}
		want, ok := try.agree(try.m, []Call{calls[order[0]], calls[order[1]]}, []Got{got[order[0]], got[order[1]]})
		if ok {
			if want = try.compare(seats); want == "" {
				try.Seen["two at once"]++
				*p = *try
				return "", nil
			}
		}
		wanted = append(wanted, want)
	}
	return fmt.Sprintf("%s: got %s and %s, which neither order explains (%s)", what, p.show(got[0]), p.show(got[1]), strings.Join(wanted, " / ")), nil
}

func copyOf[K comparable, V any](from map[K]V) map[K]V {
	to := make(map[K]V, len(from))
	for k, v := range from {
		to[k] = v
	}
	return to
}

// agree applies calls to the model in this order and compares each answer.
func (p *play) agree(m *Machine, calls []Call, got []Got) (string, bool) {
	for i, c := range calls {
		g := got[i]
		if c.Op == OpEffect {
			continue
		}
		if c.Op == OpTake && g.Operation != "" {
			id, ok := p.jobOf(g.Operation)
			if !ok {
				return "a job this sale has", false
			}
			c.Job = &id
		}
		want := m.Do(c)
		if c.Op == OpTake && want.Refused == "" && g.Operation != "" {
			p.leases = append(p.leases, g.Operation)
		}
		if want.Hold == len(p.holds) && g.HoldID != "" && !slices.Contains(p.holds, g.HoldID) {
			p.holds = append(p.holds, g.HoldID) // the first time either side mentions it
		}
		if want.Status == 202 && g.CheckoutID != "" && !want.Replayed {
			p.checkouts[g.CheckoutID] = want.Hold
		}
		g.Hold = -1
		if g.HoldID != "" {
			if g.Hold = slices.Index(p.holds, g.HoldID); g.Hold < 0 {
				g.Hold = -2
			}
		}
		if g.HoldID == "" && want.Status == 0 { // workers are not told which hold it is
			g.Hold = want.Hold
		}
		if g.Answer != want {
			return want.String(), false
		}
		p.Seen[want.name(c.Op)]++
	}
	return "", true
}

func (p *play) jobOf(operation string) (jobID, bool) {
	checkout, kind, _ := strings.Cut(operation, ":")
	hold, ok := p.checkouts[checkout]
	return jobID{hold, kind}, ok
}

func (p *play) seats(after string) (string, error) {
	seats, err := p.sys.Seats()
	if err != nil {
		return "", err
	}
	if what := p.compare(seats); what != "" {
		return "after " + after + ": " + what, nil
	}
	return "", nil
}

func (p *play) compare(got []GotSeat) string {
	for i, want := range p.m.Seats() {
		id := ""
		if want.Hold >= len(p.holds) {
			id = "a hold nobody was told about"
		} else if want.Hold >= 0 {
			id = p.holds[want.Hold]
		}
		if got[i] != (GotSeat{want.State, want.Version, id}) {
			return fmt.Sprintf("seat %d should be %s version %d for %s, but is %s version %d for %s", i+1, want.State, want.Version, p.nameOf(id), got[i].State, got[i].Version, p.nameOf(got[i].HoldID))
		}
	}
	return ""
}

// finish lets every deadline pass and every payment end, as a real sale would.
func (p *play) finish(c Case) (string, error) {
	asked := map[int]bool{}
	for _, x := range p.m.commands {
		asked[x.call.Buyer] = true
	}
	for b := range c.Buyers { // nobody may be left who never did anything
		if !asked[b] {
			if what, err := p.step(c, Step{Do: OpHold, Buyer: b}); err != nil || what != "" {
				return what, err
			}
		}
	}
	p.m.pass(HoldTTL + PaymentTTL)
	if what, err := p.step(c, Step{Do: OpSweep}); err != nil || what != "" {
		return what, err
	}
	for range 8 * (len(p.m.holds) + 1) {
		if open, stuck := p.m.left(); open+stuck == 0 {
			return "", nil
		}
		if _, stuck := p.m.left(); stuck > 0 {
			if what, err := p.step(c, Step{Do: OpReopen}); err != nil || what != "" {
				return what, err
			}
		}
		before := len(p.m.leases)
		for _, s := range []Step{{Do: OpTake}, {Do: OpReply, Which: before}, {Do: Wait, Ms: int(LeaseTTL.Milliseconds())}} {
			if s.Do == OpReply && len(p.m.leases) == before {
				continue
			}
			if what, err := p.step(c, s); err != nil || what != "" {
				return what, err
			}
		}
	}
	open, stuck := p.m.left()
	return fmt.Sprintf("the sale does not end: %d payments open, %d given up", open, stuck), nil
}

func (a Answer) String() string {
	parts := []string{}
	add := func(ok bool, format string, args ...any) {
		if ok {
			parts = append(parts, fmt.Sprintf(format, args...))
		}
	}
	add(a.Refused != "", "%s", a.Refused)
	add(a.Status != 0, "%d", a.Status)
	add(a.Code != "", "%s", a.Code)
	add(a.Effect != "", "%s", a.Effect)
	add(a.Hold >= 0, "hold %d", a.Hold+1)
	add(a.Version != 0, "seat version %d", a.Version)
	add(a.Token != 0, "lease %d", a.Token)
	add(a.Replayed, "repeated")
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, " ")
}

func (a Answer) name(op string) string {
	switch {
	case a.Replayed:
		return op + ": the same answer again"
	case a.Refused != "":
		return op + ": " + a.Refused
	case a.Code != "":
		return op + ": " + a.Code
	case a.Effect != "":
		return op + ": " + a.Effect
	case op == OpTake && a.Token == 0:
		return op + ": nothing to do"
	case op == OpTake && a.Token > 1:
		return op + ": over from another worker"
	}
	return op + ": done"
}

func (p *play) nameOf(id string) string {
	if i := slices.Index(p.holds, id); i >= 0 {
		return fmt.Sprintf("hold %d of buyer %d", i+1, p.m.holds[i].buyer+1)
	}
	if id == "" {
		return "nobody"
	}
	return "a hold nobody was told about"
}

func (p *play) show(g Got) string {
	g.Hold = slices.Index(p.holds, g.HoldID)
	return g.Answer.String()
}

func (p *play) describe(c Call) string {
	switch c.Op {
	case OpHold:
		return fmt.Sprintf("buyer %d wants seat %d", c.Buyer+1, c.Seat+1)
	case OpCancel, OpCheckout:
		return fmt.Sprintf("buyer %d sends %s for hold %d", c.Buyer+1, c.Op, c.Hold+1)
	case OpGiveBack, OpReply, OpCallback:
		l := p.m.leases[c.Lease]
		return fmt.Sprintf("%s for the %s of hold %d under lease %d", c.Op, l.job.kind, l.job.hold+1, l.token)
	}
	return c.Op
}

// Generate makes the sequence of a seed. The same seed gives the same steps
// everywhere, as long as this function is not changed.
func Generate(seed uint64) Case {
	r := rand.New(rand.NewPCG(seed, 1))
	c := Case{Schema: 1, Seed: seed, Buyers: 2 + r.IntN(3), Seats: 1 + r.IntN(3)}
	for b := range c.Buyers {
		if r.IntN(4) == 0 {
			c.Declines = append(c.Declines, b)
		}
	}
	for range 12 + r.IntN(36) {
		s := step(r, c)
		// Two things at once, if both are requests.
		if other := step(r, c); r.IntN(5) == 0 && request(s) && request(other) {
			s.With = &other
		}
		c.Steps = append(c.Steps, s)
	}
	return c
}

func request(s Step) bool {
	return slices.Contains([]string{OpHold, OpCancel, OpCheckout, OpSweep, OpReply, OpCallback}, s.Do)
}

func step(r *rand.Rand, c Case) Step {
	stranger := 0
	if r.IntN(8) == 0 {
		stranger = 1 + r.IntN(c.Buyers-1)
	}
	recent := func() int { // mostly what happened lately, which is what is still alive
		return r.IntN(6)
	}
	switch n := r.IntN(100); {
	case n < 24:
		return Step{Do: OpHold, Buyer: r.IntN(c.Buyers), Seat: r.IntN(c.Seats)}
	case n < 42:
		return Step{Do: OpCheckout, Buyer: stranger, Hold: recent()}
	case n < 48:
		return Step{Do: OpCancel, Buyer: stranger, Hold: recent()}
	case n < 53:
		return Step{Do: Again, Which: r.IntN(12)}
	case n < 55:
		return Step{Do: Reuse, Which: r.IntN(12)}
	case n < 67:
		return Step{Do: OpTake}
	case n < 77:
		return Step{Do: OpReply, Which: recent()}
	case n < 81:
		return Step{Do: OpCallback, Which: recent()}
	case n < 83:
		return Step{Do: Lost, Which: recent()}
	case n < 85:
		return Step{Do: OpGiveBack, Which: recent()}
	case n < 88:
		return Step{Do: OpSweep}
	case n < 90:
		return Step{Do: Expiry, Which: recent()}
	case n < 97:
		return Step{Do: Until, Hold: recent(), Ms: []int{-1, 1, 1}[r.IntN(3)]}
	}
	return Step{Do: Wait, Ms: []int{1, 500, 3000, 5000}[r.IntN(4)]}
}

// Shrink takes away whatever the failure does not need. fails must run the
// sequence from the start. tries limits how often.
func Shrink(c Case, tries int, fails func(Case) bool) (Case, int) {
	used := 0
	try := func(next Case) bool {
		if used >= tries {
			return false
		}
		used++
		if !fails(next) {
			return false
		}
		c = next
		return true
	}
	for again := true; again && used < tries; {
		again = false
		for size := len(c.Steps) / 2; size > 0; size /= 2 { // whole stretches first, then single steps
			for at := 0; at+size <= len(c.Steps); {
				next := c
				next.Steps = slices.Delete(slices.Clone(c.Steps), at, at+size)
				if try(next) {
					again = true
				} else {
					at++
				}
			}
		}
		for i := range c.Steps {
			for _, simpler := range simplify(c.Steps[i]) {
				next := c
				next.Steps = slices.Clone(c.Steps)
				next.Steps[i] = simpler
				if try(next) {
					again = true
					break
				}
			}
		}
		for i := 0; i < len(c.Steps); i++ { // one after the other is easier to follow than at once
			if s := c.Steps[i]; s.With != nil {
				first, second := s, *s.With
				first.With = nil
				for _, pair := range [][]Step{{first, second}, {second, first}} {
					next := c
					next.Steps = slices.Replace(slices.Clone(c.Steps), i, i+1, pair...)
					if try(next) {
						again = true
						break
					}
				}
			}
		}
		for len(c.Declines) > 0 {
			next := c
			next.Declines = slices.Clone(c.Declines[1:])
			if len(next.Declines) == 0 {
				next.Declines = nil
			}
			if !try(next) {
				break
			}
			again = true
		}
		for c.Buyers > 1 && try(with(c, c.Buyers-1, c.Seats)) {
			again = true
		}
		for c.Seats > 1 && try(with(c, c.Buyers, c.Seats-1)) {
			again = true
		}
	}
	return c, used
}

func with(c Case, buyers, seats int) Case { c.Buyers, c.Seats = buyers, seats; return c }

// simplify lists steps that say less, the simplest first.
func simplify(s Step) (out []Step) {
	if s.With != nil {
		alone := s
		alone.With = nil
		return []Step{alone, *s.With}
	}
	for _, field := range []func(*Step) *int{func(s *Step) *int { return &s.Buyer }, func(s *Step) *int { return &s.Seat }, func(s *Step) *int { return &s.Hold }, func(s *Step) *int { return &s.Which }} {
		for lower := 0; lower < *field(&s); lower++ {
			less := s
			*field(&less) = lower
			out = append(out, less)
		}
	}
	return out
}
