// Package payment is how the rest of RUSH talks to the synthetic payment
// provider. No real money, card or bank detail exists anywhere in it.
package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type Kind string

const (
	Authorize Kind = "authorize"
	Capture   Kind = "capture"
	Void      Kind = "void"
)

type Status string

const (
	Approved Status = "approved"
	Declined Status = "declined"
	Captured Status = "captured"
	Voided   Status = "voided"
	Refused  Status = "refused" // a capture or void that came too late
	Pending  Status = "pending" // accepted, the answer comes later

	// Unknown means this client cannot tell what happened. It is not a decline.
	// The operation may have taken effect, or may still do so. Look it up or
	// send it again with the same key.
	Unknown Status = "unknown"
	// NotRecorded is the answer to a lookup when the provider has not settled
	// the operation. An earlier request may still be on its way, so this is
	// not a decline either.
	NotRecorded Status = "not_recorded"
)

// outcomes lists what each kind of operation can end as.
var outcomes = map[Kind][]Status{Authorize: {Approved, Declined}, Capture: {Captured, Refused}, Void: {Voided, Refused}}

// Reasons for a refusal or decline.
const (
	ReasonDeclined        = "SYNTHETIC_DECLINE"
	ReasonAlreadyCaptured = "ALREADY_CAPTURED"
	ReasonAlreadyVoided   = "ALREADY_VOIDED"
)

// Request is the body of an operation. An authorize names the payment, the
// buyer and the price. A capture or void names only the authorization.
type Request struct {
	Kind            Kind   `json:"kind"`
	PaymentID       string `json:"paymentId,omitempty"`
	BuyerID         string `json:"buyerId,omitempty"`
	AmountMinor     int64  `json:"amountMinor,omitempty"`
	Currency        string `json:"currency,omitempty"`
	AuthorizationID string `json:"authorizationId,omitempty"`
}

// Result is what the provider says about one operation.
type Result struct {
	RunID           string     `json:"runId"`
	OperationKey    string     `json:"operationKey"`
	Kind            Kind       `json:"kind"`
	Status          Status     `json:"status"`
	Reason          string     `json:"reason,omitempty"`
	PaymentID       string     `json:"paymentId"`
	AuthorizationID string     `json:"authorizationId,omitempty"`
	EffectID        string     `json:"effectId,omitempty"`
	AmountMinor     int64      `json:"amountMinor"`
	Currency        string     `json:"currency"`
	AcceptedAt      time.Time  `json:"acceptedAt"`
	AvailableAt     *time.Time `json:"availableAt,omitempty"` // only while pending
}

// Final reports whether the provider has given its last word.
func (r Result) Final() bool {
	switch r.Status {
	case Approved, Declined, Captured, Voided, Refused:
		return true
	}
	return false
}

// Rejection means the request itself was wrong and nothing was done.
type Rejection struct {
	HTTPStatus int
	Code       string `json:"code"`
	Message    string `json:"message"`
}

func (r *Rejection) Error() string { return fmt.Sprintf("payment provider: %s: %s", r.Code, r.Message) }

// Patience is how long the worker waits for one reply. A payment that took
// longer than this needed another try.
const Patience = 2 * time.Second

// TraceHeader tells the provider which checkout a call belongs to. It only
// writes it down, so that one search finds the lines of every program.
const TraceHeader = "X-Rush-Trace"

type traceKey struct{}

// WithTrace names the trace for all calls made with this context.
func WithTrace(ctx context.Context, trace string) context.Context {
	return context.WithValue(ctx, traceKey{}, trace)
}

// Client calls the provider. It never retries by itself: the caller owns the
// retry budget, because the caller has to survive a crash between attempts.
type Client struct {
	base string
	http *http.Client
}

func NewClient(base string, timeout time.Duration) *Client {
	return &Client{base: base, http: &http.Client{Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Send performs an operation, or fetches its stored answer if this key was
// used before. The error is a *Rejection. Everything unclear is Unknown.
func (c *Client) Send(ctx context.Context, runID, key string, req Request) (Result, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return Result{Status: Unknown}, err
	}
	return c.call(ctx, http.MethodPut, runID, key, req.Kind, body)
}

// Lookup asks what became of an operation without performing it. The kind is
// what the caller meant to do, so an answer about anything else is not accepted.
func (c *Client) Lookup(ctx context.Context, runID, key string, kind Kind) (Result, error) {
	return c.call(ctx, http.MethodGet, runID, key, kind, nil)
}

func (c *Client) call(ctx context.Context, method, runID, key string, kind Kind, body []byte) (Result, error) {
	unknown := Result{RunID: runID, OperationKey: key, Kind: kind, Status: Unknown}
	unclear := func(format string, args ...any) (Result, error) {
		unknown.Reason = fmt.Sprintf(format, args...)
		return unknown, nil
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/v1/runs/"+url.PathEscape(runID)+"/operations/"+url.PathEscape(key), bytes.NewReader(body))
	if err != nil {
		return unknown, err
	}
	if trace, _ := ctx.Value(traceKey{}).(string); trace != "" {
		req.Header.Set(TraceHeader, trace)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return unclear("no reply: %v", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return unclear("the reply broke off: %v", err)
	}
	if res.StatusCode >= 400 && res.StatusCode < 500 {
		r := Rejection{HTTPStatus: res.StatusCode}
		if err := json.Unmarshal(raw, &r); err != nil || r.Code == "" {
			return unclear("status %d without an explanation", res.StatusCode)
		}
		if method == http.MethodGet && r.Code == CodeNotRecorded {
			unknown.Status = NotRecorded
			return unknown, nil
		}
		return unknown, &r
	}
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusAccepted {
		return unclear("status %d", res.StatusCode)
	}
	var got Result
	if err := json.Unmarshal(raw, &got); err != nil {
		return unclear("unreadable reply: %v", err)
	}
	if err := got.check(runID, key, kind, res.StatusCode); err != nil {
		return unclear("%v", err)
	}
	return got, nil
}

// CodeNotRecorded is the provider's error code for a key it has not settled.
const CodeNotRecorded = "OPERATION_NOT_RECORDED"

// check accepts an answer only if it is about this operation and makes sense
// for it. Acting on a garbled "declined" would be as wrong as inventing one.
func (r Result) check(runID, key string, kind Kind, httpStatus int) error {
	if r.RunID != runID || r.OperationKey != key || r.Kind != kind {
		return fmt.Errorf("the reply is about another operation")
	}
	if r.Status == Pending && httpStatus == http.StatusAccepted {
		return nil
	}
	for _, s := range outcomes[r.Kind] {
		if r.Status != s || httpStatus != http.StatusOK {
			continue
		}
		if s == Approved && r.AuthorizationID == "" || (s == Captured || s == Voided) && r.EffectID == "" {
			return fmt.Errorf("%s without a reference", s)
		}
		return nil
	}
	return fmt.Errorf("status %q does not fit %s with HTTP %d", r.Status, r.Kind, httpStatus)
}
