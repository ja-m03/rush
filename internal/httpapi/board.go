package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"rush/internal/id"
)

// notice is what every state on a board starts with.
type notice struct {
	Service string `json:"service"` // another one after a restart, when seq starts again
	Seq     int64  `json:"seq"`     // goes up with every change, so an old state is recognized
	State   string `json:"state"`
	Message string `json:"message,omitempty"`
}

func (n *notice) head() *notice { return n }

// board shows how the one thing of its kind this process may be doing is going,
// and has its stop button. It is not a log: only the newest state counts.
type board[V any, P interface {
	*V
	head() *notice
}] struct {
	mu      sync.Mutex
	view    V
	stop    chan struct{} // closed by the stop button, nil when nothing runs
	changed chan struct{} // closed, and replaced, whenever view changes
}

func (b *board[V, P]) open(idle V) {
	b.view, b.changed = idle, make(chan struct{})
	h := P(&b.view).head()
	h.Service, h.State = id.New("svc"), "idle"
}

func (b *board[V, P]) set(change func(*V)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.put(change)
}

func (b *board[V, P]) put(change func(*V)) {
	before := *P(&b.view).head()
	change(&b.view)
	h := P(&b.view).head()
	h.Service, h.Seq = before.Service, before.Seq+1
	close(b.changed)
	b.changed = make(chan struct{})
}

// begin shows the first state and returns what the stop button closes.
func (b *board[V, P]) begin(first V) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stop = make(chan struct{})
	b.put(func(v *V) { *v = first })
	return b.stop
}

// end takes the stop button away.
func (b *board[V, P]) end(change func(*V)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stop = nil
	b.put(change)
}

// halt presses the button. Pressing it again, or when nothing runs, is fine.
func (b *board[V, P]) halt() V {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stop != nil {
		close(b.stop)
		b.stop = nil
	}
	return b.view
}

// watch returns the state and a channel that is closed when it is out of date.
func (b *board[V, P]) watch() (V, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.view, b.changed
}

func (b *board[V, P]) read() V {
	v, _ := b.watch()
	return v
}

func (b *board[V, P]) show(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, b.read())
}

// spectate sends the state whenever it changes. Whoever is behind gets only the
// newest.
func (b *board[V, P]) spectate(s *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.socket(w, r, func(ctx context.Context, send func([]byte) error) (string, error) {
			beat := time.NewTicker(s.Events.Beat)
			defer beat.Stop()
			for {
				view, changed := b.watch()
				raw, err := json.Marshal(view)
				if err != nil {
					return "", err
				}
				if err := send(raw); err != nil {
					return "", err
				}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-changed:
				case <-beat.C: // the same again, as a sign of life
				}
			}
		})
	}
}
