// Package trace is the recording format shared by both strategies and the
// viewer. contracts/trace.schema.json is its published description.
package trace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const (
	StrategyBaseline  = "baseline"
	StrategyProtected = "protected"

	// Both strategies run until the buyers have receipts. Earlier versions also
	// had recordings that stopped at a hold, which is not a sale.
	StageReceipt = "receipt"

	Measured = "measured"
	Fixture  = "fixture"

	Confirmed   = "confirmed"
	Held        = "held"
	Unavailable = "unavailable"
	Unknown     = "unknown" // a timeout or an unexpected reply, never a loss
)

type Trace struct {
	Schema      int         `json:"schema"`
	Kind        string      `json:"kind"`
	Source      string      `json:"source"`
	Strategy    string      `json:"strategy"`
	Stage       string      `json:"stage"`
	RunID       string      `json:"runId"`
	SeatID      string      `json:"seatId"`
	Event       string      `json:"event"`
	Venue       string      `json:"venue"`
	RecordedAt  time.Time   `json:"recordedAt"`
	Revision    string      `json:"revision"`
	Manifest    ManifestRef `json:"manifest"`
	Timing      Timing      `json:"timing"`
	Environment Environment `json:"environment"`
	Buyers      []Buyer     `json:"buyers"`
	Steps       []Step      `json:"steps"`
	Replies     []Reply     `json:"replies"`
	Issued      []Issue     `json:"issued"`
	Final       FinalRead   `json:"final"`
}

type ManifestRef struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	Seed   int64  `json:"seed"`
}

type Timing struct {
	Forced      bool   `json:"forced"`
	Description string `json:"description"`
	// ClockErrorUs bounds how far a database timestamp may sit from the
	// client clock after alignment. Zero when only one clock was used.
	ClockErrorUs int64 `json:"clockErrorUs"`
}

type Environment struct {
	OS          string `json:"os"`
	LogicalCPUs int    `json:"logicalCpus"`
	Go          string `json:"go"`
	PostgreSQL  string `json:"postgresql"`
	Topology    string `json:"topology"`
}

type Buyer struct {
	BuyerID string `json:"buyerId"`
	Alias   string `json:"alias"`
	Name    string `json:"name"`
}

type Step struct {
	Seq         int    `json:"seq"`
	AtUs        int64  `json:"atUs"`
	Clock       string `json:"clock"` // "client" or "database"
	Kind        string `json:"kind"`
	BuyerID     string `json:"buyerId,omitempty"`
	SeatState   string `json:"seatState,omitempty"`
	SeatVersion int64  `json:"seatVersion,omitempty"`
	Outcome     string `json:"outcome,omitempty"`
	Ref         string `json:"ref,omitempty"`
	RowWaitUs   int64  `json:"rowWaitUs,omitempty"`
}

// Reply is what one buyer was finally told.
type Reply struct {
	BuyerID    string `json:"buyerId"`
	Status     string `json:"status"`
	Ref        string `json:"ref,omitempty"` // order ID
	HoldID     string `json:"holdId,omitempty"`
	CheckoutID string `json:"checkoutId,omitempty"`
	Code       string `json:"code,omitempty"`
	HTTPStatus int    `json:"httpStatus,omitempty"`
	RequestID  string `json:"requestId,omitempty"`
	BackendPID int32  `json:"backendPid"`
	SentUs     int64  `json:"sentUs"`
	ReceivedUs int64  `json:"receivedUs"`
}

// Issue is one durable row that promised the seat to somebody.
type Issue struct {
	Ref      string    `json:"ref"`
	BuyerID  string    `json:"buyerId"`
	SeatID   string    `json:"seatId"`
	IssuedAt time.Time `json:"issuedAt"`
}

// FinalRead is the seat row after both buyers finished.
type FinalRead struct {
	SeatState     string `json:"seatState"`
	HolderBuyerID string `json:"holderBuyerId,omitempty"`
	Ref           string `json:"ref,omitempty"`
	SeatVersion   int64  `json:"seatVersion"`
	OccupiedSeats int    `json:"occupiedSeats"`
	Capacity      int    `json:"capacity"`
}

// Order sorts steps by time and numbers them from one. The sort is stable, so
// equal readings keep the order in which they were recorded.
func (t *Trace) Order() {
	sort.SliceStable(t.Steps, func(i, j int) bool { return t.Steps[i].AtUs < t.Steps[j].AtUs })
	for i := range t.Steps {
		t.Steps[i].Seq = i + 1
	}
}

func Read(path string) (Trace, error) {
	var t Trace
	raw, err := os.ReadFile(path)
	if err != nil {
		return t, err
	}
	return t, json.Unmarshal(raw, &t)
}

// WriteJSON creates parent directories and writes indented JSON.
func WriteJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}
