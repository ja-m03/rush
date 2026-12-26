package httpkit

import (
	"bufio"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The refusal has to arrive even while the rest of the body is still coming.
// Closing the connection with unread bytes resets it, and the caller then sees
// a network error where the reply should be.
func TestRefusalOfALargeBodyReachesACallerWhoIsStillSending(t *testing.T) {
	server := httptest.NewServer(Wrap(slog.New(slog.NewTextHandler(io.Discard, nil)), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Name string }
		if Decode(w, r, &body) {
			w.WriteHeader(http.StatusOK)
		}
	})))
	defer server.Close()
	lost := 0
	const rounds = 20
	for range rounds {
		c, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		io.WriteString(c, "POST / HTTP/1.1\r\nHost: "+server.Listener.Addr().String()+
			"\r\nConnection: close\r\nContent-Type: application/json\r\nContent-Length: 600000\r\n\r\n{\"Name\":\""+strings.Repeat("C", 8000))
		time.Sleep(20 * time.Millisecond)
		io.WriteString(c, strings.Repeat("C", 8000)) // arrives after the refusal
		time.Sleep(20 * time.Millisecond)
		res, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			lost++
			t.Logf("no reply: %v", err)
		} else if res.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("status %d", res.StatusCode)
		}
		c.Close()
	}
	if lost > 0 {
		t.Errorf("%d of %d refusals never arrived", lost, rounds)
	}
}
