package trace

import "time"

// Room is a recorded waiting room. Tickets and sales come from the service,
// with times from the database clock. Moments are what the clients ran into.
// Every time is microseconds since the first person joined.
type Room struct {
	Schema      int         `json:"schema"`
	Kind        string      `json:"kind"`
	Source      string      `json:"source"`
	RunID       string      `json:"runId"`
	Event       string      `json:"event"`
	Venue       string      `json:"venue"`
	RecordedAt  time.Time   `json:"recordedAt"`
	Revision    string      `json:"revision"`
	Manifest    ManifestRef `json:"manifest"`
	Environment Environment `json:"environment"`
	Slots       int         `json:"slots"`
	Limit       int         `json:"waitingLimit"`
	TurnMs      int         `json:"grantTtlMs"`
	Seats       []string    `json:"seats"`
	Buyers      []Buyer     `json:"buyers"`
	Tickets     []Ticket    `json:"tickets"`
	Sales       []Sale      `json:"sales"`
	Moments     []Moment    `json:"moments"`
	EndUs       int64       `json:"endUs"`
}

type Ticket struct {
	Number   int64  `json:"ticket"`
	BuyerID  string `json:"buyerId"`
	State    string `json:"state"`
	JoinedUs int64  `json:"joinedUs"`
	CalledUs *int64 `json:"calledUs,omitempty"`
	ClosedUs *int64 `json:"closedUs,omitempty"`
}

type Sale struct {
	OrderID string `json:"orderId"`
	BuyerID string `json:"buyerId"`
	SeatID  string `json:"seatId"`
	AtUs    int64  `json:"atUs"`
}

// Moment kinds: "line.full", "jump.refused" and "sold_out.at_door".
type Moment struct {
	AtUs    int64  `json:"atUs"`
	Kind    string `json:"kind"`
	BuyerID string `json:"buyerId"`
}
