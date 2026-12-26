// Package manifest loads frozen workload inputs. Both strategies read the same
// bytes, and the digest of those bytes travels with every result.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"rush/contracts"
)

type Buyer struct {
	BuyerID    string `json:"buyerId"`
	Alias      string `json:"alias"`
	Name       string `json:"name"`
	TargetSeat string `json:"targetSeat"`
	// Only used with a waiting room: when this buyer shows up and what they do.
	ArrivesMs int    `json:"arrivesMs,omitempty"`
	Plan      string `json:"plan,omitempty"`
	// Only in generated crowds, see package audience. AlsoWants are second
	// choices, in order. Payment is how the synthetic provider treats this buyer.
	// Loses names the request whose first reply never reaches them.
	AlsoWants  []string `json:"alsoWants,omitempty"`
	ThinksMs   int      `json:"thinksMs,omitempty"`
	DecidesMs  int      `json:"decidesMs,omitempty"`
	PatienceMs int      `json:"patienceMs,omitempty"`
	Payment    string   `json:"payment,omitempty"`
	Loses      string   `json:"loses,omitempty"`
}

// Clients limits the generator itself.
type Clients struct {
	MaxActors   int `json:"maxActors"`   // buyers under way at once, any more are dropped and counted
	Connections int `json:"connections"` // to the service, and so requests open at once
}

// Queue is a run's waiting room policy, frozen with the rest of the input.
type Queue struct {
	Slots          int `json:"slots"`        // how many may shop at once
	WaitingLimit   int `json:"waitingLimit"` // how long the line may get
	GrantTTLMs     int `json:"grantTtlMs"`   // how long each may shop
	AdmitPerSecond int `json:"admitPerSecond"`
}

type Manifest struct {
	Schema      int      `json:"schema"`
	ID          string   `json:"id"`
	Generator   string   `json:"generator"`
	Seed        int64    `json:"seed"`
	Event       string   `json:"event"`
	Venue       string   `json:"venue"`
	Seats       []string `json:"seats"`
	Buyers      []Buyer  `json:"buyers"`
	Eligibility string   `json:"eligibility"`
	Queue       *Queue   `json:"queue,omitempty"`
	Approval    string   `json:"approval"`
	// Crew says which payment workers this run is for. Empty is the usual one.
	Crew      string `json:"crew,omitempty"`
	HoldTTLMs int    `json:"holdTtlMs"`
	// One price for every seat in a run, in minor units of a synthetic currency.
	PriceMinor   int64    `json:"priceMinor"`
	Currency     string   `json:"currency"`
	PaymentTTLMs int      `json:"paymentTtlMs"`
	MaxRunMs     int      `json:"maxRunMs"`
	Clients      *Clients `json:"clients,omitempty"`

	SHA256 string `json:"-"`
}

func (m Manifest) MaxRun() time.Duration { return time.Duration(m.MaxRunMs) * time.Millisecond }

// SeatID matches the 25 rows A to Y and 40 seats per row of Pier 09.
var SeatID = regexp.MustCompile(`^[A-Y]-(0[1-9]|[1-3][0-9]|40)$`)

// Load reads an embedded preset. The name is an allowlist, never a path.
func Load(preset string) (Manifest, error) {
	if !slices.Contains(Presets(), preset) {
		return Manifest{}, fmt.Errorf("unknown preset %q", preset)
	}
	raw, err := contracts.Manifests.ReadFile("manifests/" + preset + ".json")
	if err != nil {
		return Manifest{}, err
	}
	return parse(raw)
}

func Presets() []string {
	return []string{"duel", "collision", "payments", "late-approval", "waiting-room", "smoke", "soak", "show", "rung-2500", "rung-5000", "release", "worker-restart"}
}

func parse(raw []byte) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, err
	}
	sum := sha256.Sum256(raw)
	m.SHA256 = hex.EncodeToString(sum[:])
	return m, m.validate()
}

func (m Manifest) validate() error {
	switch {
	case m.Schema != 1:
		return fmt.Errorf("unsupported manifest schema %d", m.Schema)
	case len(m.Seats) == 0 || len(m.Buyers) == 0:
		return errors.New("a manifest needs seats and buyers")
	case m.Queue != nil && (m.Queue.Slots < 1 || m.Queue.WaitingLimit < 1 || m.Queue.GrantTTLMs < 500 || m.Queue.AdmitPerSecond < 1):
		return errors.New("a waiting room needs positive limits")
	case (m.Eligibility != "all" || m.Queue != nil) && (m.Eligibility != "queue" || m.Queue == nil) || (m.Approval != "immediate" && m.Approval != "scripted"):
		return errors.New("unsupported eligibility or approval")
	case m.Crew != "" && m.Crew != "spare":
		return errors.New("unknown crew")
	case m.PriceMinor < 1 || m.Currency != "USD":
		return errors.New("a manifest needs a price in USD")
	case m.HoldTTLMs < 1000 || m.PaymentTTLMs < 1000 || m.MaxRunMs < 1000 || m.MaxRunMs > 120000:
		return errors.New("durations out of range")
	}
	if m.Clients != nil && (m.Queue == nil || m.Clients.MaxActors < 1 || m.Clients.MaxActors > 10000 || m.Clients.Connections < 1 || m.Clients.Connections > 128) {
		return errors.New("a crowd needs a waiting room, 1 to 10000 actors and 1 to 128 connections")
	}
	seats, buyers := map[string]bool{}, map[string]bool{}
	for _, s := range m.Seats {
		if !SeatID.MatchString(s) || seats[s] {
			return fmt.Errorf("invalid or repeated seat %q", s)
		}
		seats[s] = true
	}
	arrived := 0
	for _, b := range m.Buyers {
		if m.Clients != nil {
			if err := b.checkCrowd(seats, arrived, m.MaxRunMs); err != nil {
				return fmt.Errorf("%s: %w", b.BuyerID, err)
			}
			arrived = b.ArrivesMs
		}
		if b.BuyerID == "" || b.Alias == "" || buyers[b.BuyerID] || !seats[b.TargetSeat] {
			return fmt.Errorf("invalid or repeated buyer %q", b.BuyerID)
		}
		buyers[b.BuyerID] = true
	}
	return nil
}

// checkCrowd refuses a generated buyer the simulator could not play.
func (b Buyer) checkCrowd(seats map[string]bool, after, maxRunMs int) error {
	switch {
	case b.ArrivesMs < after || b.ArrivesMs >= maxRunMs:
		return errors.New("buyers must be listed in order of arrival, before the run ends")
	case !slices.Contains([]string{"buy", "browse", "reconsider", "forget"}, b.Plan):
		return fmt.Errorf("unknown plan %q", b.Plan)
	case !slices.Contains([]string{"", "decline", "timeout_first", "lose_first_reply"}, b.Payment):
		return fmt.Errorf("unknown payment behavior %q", b.Payment)
	case !slices.Contains([]string{"", "hold", "checkout"}, b.Loses):
		return fmt.Errorf("cannot lose the reply to %q", b.Loses)
	case b.ThinksMs < 0 || b.DecidesMs < 0 || b.PatienceMs < 1:
		return errors.New("times cannot be negative")
	}
	for _, s := range b.AlsoWants {
		if !seats[s] {
			return fmt.Errorf("wants seat %q, which is not for sale", s)
		}
	}
	return nil
}
