package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"rush/internal/events"

	"github.com/coder/websocket"
)

var cursorPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})$`)

// writeWait is how long one message to one spectator may take. It is spent in
// that spectator's own goroutine, without a lock or a database connection.
const writeWait = 5 * time.Second

// lastWait is how long the last message, and then the closing one, may take once
// the service stops.
const lastWait = time.Second

func (s *Server) getSnapshot(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	snapshot, err := events.ReadSnapshot(r.Context(), s.Events.Pool, runID)
	switch {
	case errors.Is(err, events.ErrNoRun):
		s.notFound(w, r)
	case err != nil:
		s.broken(w, r, err)
	default:
		writeJSON(w, http.StatusOK, snapshot)
	}
}

// getStream sends what happened after the cursor in the query and then stays
// open. What is refused is refused before the upgrade, as ordinary HTTP.
func (s *Server) getStream(w http.ResponseWriter, r *http.Request) {
	runID, ok := pathRun(w, r)
	if !ok {
		return
	}
	after := r.URL.Query().Get("after")
	if after == "" {
		after = "0"
	}
	if !cursorPattern.MatchString(after) {
		fail(w, r, http.StatusUnprocessableEntity, "INVALID_CURSOR", "after is the cursor of the last event you have, as a whole number.", false)
		return
	}
	cursor, _ := strconv.ParseInt(after, 10, 64)
	end, err := s.Events.End(r.Context(), runID)
	if errors.Is(err, events.ErrNoRun) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.broken(w, r, err)
		return
	}
	s.socket(w, r, func(ctx context.Context, send func([]byte) error) (string, error) {
		return s.Events.Follow(ctx, runID, events.Cursor(cursor), end, send)
	})
}

// socket upgrades the request and runs talk until it returns, the other side
// leaves or the process stops. Nobody is expected to say anything to us.
func (s *Server) socket(w http.ResponseWriter, r *http.Request, talk func(ctx context.Context, send func([]byte) error) (resync string, err error)) {
	if r.Header.Get("Upgrade") == "" {
		w.Header().Set("Upgrade", "websocket")
		fail(w, r, http.StatusUpgradeRequired, "UPGRADE_REQUIRED", "This address speaks WebSocket.", false)
		return
	}
	leave, err := s.Events.Enter()
	if err != nil {
		w.Header().Set("Retry-After", "2")
		fail(w, r, http.StatusServiceUnavailable, "TOO_MANY_SPECTATORS", "Too many are watching already. Bookings are not affected.", true)
		return
	}
	defer leave()
	s.sockets.Add(1)
	defer s.sockets.Done()
	// Accept compares Origin and Host once more. Wrap has done so already.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // answered
	}
	defer conn.CloseNow()
	// Not derived from Life: when that ends, the library would cut the
	// connection before we can say why.
	ctx, stop := context.WithCancel(conn.CloseRead(context.Background()))
	defer stop()
	defer context.AfterFunc(s.Life, stop)()
	resync, err := talk(ctx, func(raw []byte) error {
		// Not derived from ctx either, for the same reason: a message on its way
		// is finished first. If the other side has left, the write fails by itself.
		writing, cancel := context.WithTimeout(context.Background(), writeWait)
		defer cancel()
		defer context.AfterFunc(s.Life, func() { time.AfterFunc(lastWait, cancel) })()
		return conn.Write(writing, websocket.MessageText, raw)
	})
	switch {
	case s.Life.Err() != nil:
		goodbye(conn, websocket.StatusServiceRestart, "the service is stopping")
	case resync != "" && err == nil:
		goodbye(conn, websocket.StatusTryAgainLater, resync)
	case err != nil && ctx.Err() == nil:
		s.Log.Warn("a spectator was let go", "request", requestID(r), "error", err.Error())
		goodbye(conn, websocket.StatusInternalError, "try again")
	}
}

// goodbye gives the other side a moment to answer the closing message.
func goodbye(conn *websocket.Conn, code websocket.StatusCode, reason string) {
	done := make(chan struct{})
	go func() { defer close(done); conn.Close(code, reason) }()
	select {
	case <-done:
	case <-time.After(lastWait):
	}
}

// Wait returns when every socket is closed. Call it after Life has ended.
func (s *Server) Wait() { s.sockets.Wait() }

func (s *Server) getStreamStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.Events.Stats(r.Context())
	if err != nil {
		s.broken(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}
