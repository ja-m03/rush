package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"rush/internal/payment"
	"rush/internal/pulse"
)

var tracePattern = regexp.MustCompile(`^req_[a-z0-9]{16}$`)

// operationsTimeout is shorter than a command's. A view that waits helps nobody.
const operationsTimeout = 2 * time.Second

// getOperations is the operations view: samples of the last ten minutes after
// the one named, and the payments worth a look. It answers without a database
// too, and then says what it cannot know instead of leaving out that it cannot.
func (s *Server) getOperations(w http.ResponseWriter, r *http.Request) {
	after, err := strconv.ParseInt("0"+r.URL.Query().Get("after"), 10, 64)
	if err != nil {
		fail(w, r, http.StatusUnprocessableEntity, "INVALID_SAMPLE", "after is the number of the last sample you have.", false)
		return
	}
	samples, readAt := s.Pulse.Since(after)
	out := struct {
		Service       string          `json:"service"` // another one means samples are counted from one again
		At            time.Time       `json:"at"`
		EveryMs       int64           `json:"everyMs"`
		WindowMs      int64           `json:"windowMs"`
		LateMs        int64           `json:"lateMs"` // a payment this slow needed more than one try
		ReadAt        *time.Time      `json:"readAt"` // when the database last answered
		Samples       []pulse.Sample  `json:"samples"`
		Payments      []pulse.Payment `json:"payments"` // null if the database did not answer
		PaymentsTotal int             `json:"paymentsTotal"`
	}{Service: s.service, At: time.Now().UTC(), EveryMs: pulse.Every.Milliseconds(), WindowMs: pulse.Window.Milliseconds(), LateMs: payment.Patience.Milliseconds(), ReadAt: readAt, Samples: samples}
	ctx, cancel := context.WithTimeout(r.Context(), operationsTimeout)
	defer cancel()
	if out.Payments, out.PaymentsTotal, err = pulse.Payments(ctx, s.Pulse.Pool, pulse.Shown); err != nil {
		s.Log.Warn("payments could not be listed", "request", requestID(r), "error", err.Error())
		out.Payments = nil
	}
	writeJSON(w, http.StatusOK, out)
}

// getTrace puts together what followed from one request to pay.
func (s *Server) getTrace(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("trace")
	if !tracePattern.MatchString(name) {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), operationsTimeout)
	defer cancel()
	trace, err := pulse.Find(ctx, s.Pulse.Pool, name)
	switch {
	case errors.Is(err, pulse.ErrNoTrace):
		fail(w, r, http.StatusNotFound, "NO_TRACE", "No checkout was started by this request.", false)
	case err != nil:
		s.broken(w, r, err)
	default:
		writeJSON(w, http.StatusOK, trace)
	}
}
