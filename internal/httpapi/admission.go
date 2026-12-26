package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"rush/internal/admission"
	"rush/internal/booking"
)

// intake keeps a crowd at the door from using up what buyers inside need. A few
// requests may use the database, some more may wait, and the rest hear at once
// that they should come back.
type intake struct{ inside, working chan struct{} }

const (
	intakeWaiting = 256
	intakeWorking = 4 // of at least 16 database connections
)

func newIntake(waiting int) intake {
	if waiting == 0 {
		waiting = intakeWaiting
	}
	return intake{make(chan struct{}, waiting), make(chan struct{}, intakeWorking)}
}

func (g intake) enter(ctx context.Context) (leave func(), ok bool) {
	select {
	case g.inside <- struct{}{}:
	default:
		return nil, false
	}
	select {
	case g.working <- struct{}{}:
		return func() { <-g.working; <-g.inside }, true
	case <-ctx.Done():
		<-g.inside
		return nil, false
	}
}

func (s *Server) busy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "1")
	fail(w, r, http.StatusTooManyRequests, "INTAKE_BUSY", "Too many people are asking at once. Nothing was changed. Try again shortly.", true)
}

// atTheDoor lets a request in, finds its buyer and reports what do returns.
func (s *Server) atTheDoor(door intake, asks string, w http.ResponseWriter, r *http.Request, runID, token string, do func(context.Context, booking.Actor) (admission.Ticket, int, error)) {
	ctx, cancel := context.WithTimeout(r.Context(), commandTimeout)
	defer cancel()
	leave, ok := door.enter(ctx)
	if !ok {
		s.Meter.Door(asks, "INTAKE_BUSY")
		s.busy(w, r)
		return
	}
	defer leave()
	actor, err := s.Booking.Authenticate(ctx, runID, token)
	if errors.Is(err, booking.ErrUnknownSession) {
		s.Meter.Door(asks, "UNKNOWN_SESSION")
		fail(w, r, http.StatusForbidden, "UNKNOWN_SESSION", "This session does not belong to a buyer in this run.", false)
		return
	}
	var t admission.Ticket
	status := http.StatusOK
	if err == nil {
		t, status, err = do(ctx, actor)
	}
	answer := "ok"
	switch {
	case errors.Is(err, admission.ErrFull):
		answer = "QUEUE_FULL"
		w.Header().Set("Retry-After", "1")
		fail(w, r, http.StatusTooManyRequests, "QUEUE_FULL", "The line is full. You have no place yet. This says nothing about the seats.", true)
	case errors.Is(err, admission.ErrSoldOut):
		answer = booking.CodeSoldOut
		fail(w, r, http.StatusConflict, booking.CodeSoldOut, messages[booking.CodeSoldOut], false)
	case errors.Is(err, admission.ErrAlreadyBooked):
		answer = booking.CodeBuyerHasOrder
		fail(w, r, http.StatusConflict, booking.CodeBuyerHasOrder, messages[booking.CodeBuyerHasOrder], false)
	case errors.Is(err, admission.ErrNoTicket):
		answer = "NOT_IN_LINE"
		fail(w, r, http.StatusNotFound, "NOT_IN_LINE", "This buyer has not joined the line.", false)
	case err != nil:
		answer = "failed"
		s.broken(w, r, err)
	default:
		if status == http.StatusCreated {
			answer = "created"
		}
		writeJSON(w, status, struct {
			RequestID string `json:"requestId"`
			RunID     string `json:"runId"`
			admission.Ticket
		}{requestID(r), runID, t})
	}
	s.Meter.Door(asks, answer)
}

func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	c, ok := buyerCommand(w, r)
	if !ok {
		return
	}
	s.atTheDoor(s.joining, "join", w, r, c.runID, c.token, func(ctx context.Context, a booking.Actor) (admission.Ticket, int, error) {
		t, created, err := s.Admission.Join(ctx, a.RunID, a.BuyerID, c.key)
		if err != nil {
			return t, 0, err
		}
		s.Log.Info("join decided", "request", requestID(r), "run", a.RunID, "buyer", a.BuyerID, "ticket", t.Number, "state", t.State, "created", created)
		if created {
			return t, http.StatusCreated, nil
		}
		w.Header().Set("Idempotent-Replayed", "true")
		return t, http.StatusOK, nil
	})
}

func (s *Server) getMyTicket(w http.ResponseWriter, r *http.Request) {
	s.myTicket("ask", w, r, s.Admission.Status)
}

func (s *Server) leaveLine(w http.ResponseWriter, r *http.Request) {
	s.myTicket("leave", w, r, s.Admission.Leave)
}

func (s *Server) myTicket(asks string, w http.ResponseWriter, r *http.Request, do func(ctx context.Context, runID, buyerID string) (admission.Ticket, error)) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	token, ok := bearer(w, r)
	if !ok {
		return
	}
	s.atTheDoor(s.asking, asks, w, r, runID, token, func(ctx context.Context, a booking.Actor) (admission.Ticket, int, error) {
		t, err := do(ctx, a.RunID, a.BuyerID)
		return t, http.StatusOK, err
	})
}

// getRoom is public, like a seat's history. It names tickets, not sessions.
func (s *Server) getRoom(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	after, err := strconv.ParseInt("0"+r.URL.Query().Get("after"), 10, 64)
	if err != nil {
		fail(w, r, http.StatusUnprocessableEntity, "INVALID_TICKET", "after is a ticket number.", false)
		return
	}
	room, err := s.Admission.Room(r.Context(), runID, after)
	if errors.Is(err, admission.ErrNoTicket) {
		fail(w, r, http.StatusNotFound, "NO_WAITING_ROOM", "This run has no waiting room. Its buyers may claim seats right away.", false)
		return
	}
	s.answer(w, r, room, err)
}
