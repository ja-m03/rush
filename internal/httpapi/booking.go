package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"rush/internal/booking"
	"rush/internal/build"
	"rush/internal/httpkit"
	"rush/internal/manifest"
)

var (
	runIDPattern      = regexp.MustCompile(`^run_[a-z0-9]{16}$`)
	holdIDPattern     = regexp.MustCompile(`^hold_[a-z0-9]{16}$`)
	checkoutIDPattern = regexp.MustCompile(`^chk_[a-z0-9]{16}$`)
	keyPattern        = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)
)

// commandTimeout covers waiting for a pooled connection and for the seat row.
const commandTimeout = 8 * time.Second

func (s *Server) createRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Preset string `json:"preset"`
	}
	if !decode(w, r, &body) {
		return
	}
	m, err := manifest.Load(body.Preset)
	if err != nil {
		fail(w, r, http.StatusUnprocessableEntity, "UNKNOWN_PRESET", "Choose one of: "+strings.Join(manifest.Presets(), ", ")+".", false)
		return
	}
	runID, sessions, err := s.Booking.CreateRun(r.Context(), m, build.Revision)
	if err != nil {
		s.broken(w, r, err)
		return
	}
	w.Header().Set("Location", "/v1/runs/"+runID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"runId": runID, "preset": m.ID, "manifestSha256": m.SHA256, "seats": m.Seats, "buyers": sessions,
	})
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	run, err := s.Booking.Run(r.Context(), runID)
	s.answer(w, r, run, err)
}

func (s *Server) getSeat(w http.ResponseWriter, r *http.Request) {
	if runID, seatID, ok := pathSeat(w, r); ok {
		seat, err := s.Booking.Seat(r.Context(), runID, seatID)
		s.answer(w, r, seat, err)
	}
}

func (s *Server) getHistory(w http.ResponseWriter, r *http.Request) {
	if runID, seatID, ok := pathSeat(w, r); ok {
		history, err := s.Booking.History(r.Context(), runID, seatID)
		s.answer(w, r, history, err)
	}
}

// hold is the contested command. The buyer comes from the session, never from
// the body, and nothing about price, expiry or ownership is accepted.
func (s *Server) hold(w http.ResponseWriter, r *http.Request) {
	c, ok := buyerCommand(w, r)
	if !ok {
		return
	}
	var body struct {
		SeatID string `json:"seatId"`
	}
	if !decode(w, r, &body) {
		return
	}
	if !manifest.SeatID.MatchString(body.SeatID) {
		fail(w, r, http.StatusUnprocessableEntity, "INVALID_SEAT", "Seats look like C-07, rows A to Y and seats 01 to 40.", false)
		return
	}
	s.decide(w, r, c, "hold", func(ctx context.Context, a booking.Actor) (booking.Outcome, error) {
		return s.Booking.Hold(ctx, a, body.SeatID, c.key)
	})
}

// cancel takes no body: the path names the hold and the session names the buyer.
func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	c, ok := buyerCommand(w, r)
	if !ok {
		return
	}
	holdID := r.PathValue("hold")
	if !holdIDPattern.MatchString(holdID) {
		fail(w, r, http.StatusNotFound, booking.CodeHoldNotFound, messages[booking.CodeHoldNotFound], false)
		return
	}
	s.decide(w, r, c, "cancel", func(ctx context.Context, a booking.Actor) (booking.Outcome, error) {
		return s.Booking.Cancel(ctx, a, holdID, c.key)
	})
}

// checkout takes no body. The price is the run's, never the caller's. A 202
// says where to read the outcome, which exists only once payment is settled.
func (s *Server) checkout(w http.ResponseWriter, r *http.Request) {
	c, ok := buyerCommand(w, r)
	if !ok {
		return
	}
	holdID := r.PathValue("hold")
	if !holdIDPattern.MatchString(holdID) {
		fail(w, r, http.StatusNotFound, booking.CodeHoldNotFound, messages[booking.CodeHoldNotFound], false)
		return
	}
	s.decide(w, r, c, "checkout", func(ctx context.Context, a booking.Actor) (booking.Outcome, error) {
		return s.Booking.Checkout(ctx, a, holdID, c.key)
	})
}

func (s *Server) getCheckout(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	checkoutID := r.PathValue("checkout")
	if !checkoutIDPattern.MatchString(checkoutID) {
		fail(w, r, http.StatusNotFound, "NOT_FOUND", "No such checkout.", false)
		return
	}
	view, err := s.Booking.CheckoutByID(r.Context(), runID, checkoutID)
	s.answer(w, r, view, err)
}

// getMyOrder needs nothing but the session, so it works for a buyer who never
// received a single reply.
func (s *Server) getMyOrder(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	token, ok := bearer(w, r)
	if !ok {
		return
	}
	actor, err := s.Booking.Authenticate(r.Context(), runID, token)
	if errors.Is(err, booking.ErrUnknownSession) {
		fail(w, r, http.StatusForbidden, "UNKNOWN_SESSION", "This session does not belong to a buyer in this run.", false)
		return
	}
	if err != nil {
		s.broken(w, r, err)
		return
	}
	order, err := s.Booking.MyOrder(r.Context(), actor)
	if errors.Is(err, booking.ErrNotFound) {
		fail(w, r, http.StatusNotFound, "NO_ORDER", "This buyer has no confirmed order. A payment may still be pending.", false)
		return
	}
	s.answer(w, r, order, err)
}

type credentials struct{ runID, token, key string }

// buyerCommand reads what every buyer command must carry.
func buyerCommand(w http.ResponseWriter, r *http.Request) (c credentials, ok bool) {
	if c.runID, ok = pathRun(w, r); !ok {
		return c, false
	}
	if c.token, ok = bearer(w, r); !ok {
		return c, false
	}
	if c.key = r.Header.Get("Idempotency-Key"); !keyPattern.MatchString(c.key) {
		fail(w, r, http.StatusBadRequest, "IDEMPOTENCY_KEY_REQUIRED", "Send an Idempotency-Key of 8 to 128 letters, digits or . _ : -", false)
		return c, false
	}
	return c, true
}

func bearer(w http.ResponseWriter, r *http.Request) (string, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || token == "" {
		fail(w, r, http.StatusUnauthorized, "SESSION_REQUIRED", "Send a buyer session as a bearer token.", false)
		return "", false
	}
	return token, true
}

// decide resolves the buyer, runs the command and reports its settled answer.
func (s *Server) decide(w http.ResponseWriter, r *http.Request, c credentials, operation string,
	run func(context.Context, booking.Actor) (booking.Outcome, error)) {
	ctx, cancel := context.WithTimeout(r.Context(), commandTimeout)
	defer cancel()
	actor, err := s.Booking.Authenticate(ctx, c.runID, c.token)
	if errors.Is(err, booking.ErrUnknownSession) {
		fail(w, r, http.StatusForbidden, "UNKNOWN_SESSION", "This session does not belong to a buyer in this run.", false)
		return
	}
	if err != nil {
		s.broken(w, r, err)
		return
	}
	actor.RequestID = requestID(r)
	out, err := run(ctx, actor)
	switch {
	case errors.Is(err, booking.ErrKeyReused):
		s.Meter.Command(operation, "IDEMPOTENCY_KEY_REUSED")
		fail(w, r, http.StatusConflict, "IDEMPOTENCY_KEY_REUSED", "This key already belongs to a different request. Nothing was changed.", false)
		return
	case err != nil:
		s.Meter.Command(operation, "failed")
		s.broken(w, r, err)
		return
	}
	outcome := "done"
	if out.Replayed {
		outcome = "repeat"
	} else if out.Code != "" {
		outcome = out.Code
	}
	s.Meter.Command(operation, outcome)
	s.Log.Info(operation+" decided", "request", requestID(r), "run", c.runID, "buyer", actor.BuyerID, "command", out.CommandID,
		"seat", out.SeatID, "status", out.Status, "code", out.Code, "hold", out.HoldID, "checkout", out.CheckoutID, "replayed", out.Replayed)
	if out.Replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	reply := map[string]any{"requestId": requestID(r), "commandId": out.CommandID, "runId": c.runID, "decidedAt": out.DecidedAt}
	if out.SeatID != "" {
		reply["seatId"], reply["seatVersion"] = out.SeatID, out.SeatVersion
	}
	if out.HoldID != "" {
		reply["holdId"] = out.HoldID
	}
	if out.CheckoutID != "" {
		statusURL := "/v1/runs/" + c.runID + "/checkouts/" + out.CheckoutID
		reply["checkoutId"], reply["statusUrl"] = out.CheckoutID, statusURL
		if out.Status == http.StatusAccepted {
			w.Header().Set("Location", statusURL)
			w.Header().Set("Retry-After", "1")
		}
	}
	switch out.Status {
	case http.StatusAccepted:
		reply["state"], reply["paymentDeadline"] = "PAYMENT_PENDING", out.PaymentDeadline
		reply["amountMinor"], reply["currency"] = out.AmountMinor, out.Currency
	case http.StatusCreated:
		reply["state"], reply["expiresAt"] = "HELD", out.ExpiresAt
	case http.StatusOK:
		reply["state"] = "CANCELLED"
	default:
		reply["code"], reply["message"], reply["retryable"] = out.Code, messages[out.Code], false
	}
	writeJSON(w, out.Status, reply)
}

var messages = map[string]string{
	booking.CodeNotAdmitted:     "It is not your turn yet. Join the line first. Nothing was changed.",
	booking.CodeSoldOut:         "Every seat in this run is sold.",
	booking.CodeGrantExpired:    "Your turn is over. Join the line again with a new key.",
	booking.CodeSeatUnavailable: "Another buyer has this seat.",
	booking.CodeSeatNotFound:    "This run does not sell that seat.",
	booking.CodeBuyerHasHold:    "This buyer already holds a seat in this run.",
	booking.CodeHoldNotFound:    "This run has no such hold.",
	booking.CodeNotHoldOwner:    "This hold belongs to another buyer. Nothing was changed.",
	booking.CodeHoldCancelled:   "This hold was already cancelled.",
	booking.CodeHoldExpired:     "This hold ran out of time. The seat is back on sale.",
	booking.CodeBuyerHasOrder:   "This buyer already has a confirmed seat in this run.",
	booking.CodeCheckoutStarted: "Checkout already started for this hold. Read statusUrl for its outcome.",
	booking.CodePaymentStarted:  "Payment has started, so the hold can no longer be cancelled.",
	booking.CodePaymentDeclined: "The payment was declined and the seat went back on sale.",
	booking.CodeBookingFinal:    "This booking is confirmed and final.",
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request, body any, err error) {
	switch {
	case errors.Is(err, booking.ErrNotFound):
		fail(w, r, http.StatusNotFound, "NOT_FOUND", "No such resource.", false)
	case err != nil:
		s.broken(w, r, err)
	default:
		writeJSON(w, http.StatusOK, body)
	}
}

func (s *Server) broken(w http.ResponseWriter, r *http.Request, err error) {
	httpkit.Broken(s.Log, w, r, err)
}

func pathRun(w http.ResponseWriter, r *http.Request) (string, bool) {
	runID := r.PathValue("run")
	if !runIDPattern.MatchString(runID) {
		fail(w, r, http.StatusNotFound, "NOT_FOUND", "No such run.", false)
		return "", false
	}
	return runID, true
}

func pathSeat(w http.ResponseWriter, r *http.Request) (runID, seatID string, ok bool) {
	if runID, ok = pathRun(w, r); !ok {
		return
	}
	if seatID = r.PathValue("seat"); !manifest.SeatID.MatchString(seatID) {
		fail(w, r, http.StatusUnprocessableEntity, "INVALID_SEAT", "Seats look like C-07, rows A to Y and seats 01 to 40.", false)
		return "", "", false
	}
	return runID, seatID, true
}
