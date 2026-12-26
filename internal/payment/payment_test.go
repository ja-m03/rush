package payment

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	run = "run_aaaaaaaaaaaaaaaa"
	key = "authorize:1"
)

func reply(status Status, extra string) string {
	return fmt.Sprintf(`{"runId":%q,"operationKey":%q,"kind":"authorize","status":%q%s}`, run, key, status, extra)
}

// Only a complete, matching, final answer counts. Anything less is unknown,
// and unknown is never a decline.
func TestUnclearAnswersAreUnknownNotDeclined(t *testing.T) {
	send := func(t *testing.T, method string, handler http.HandlerFunc) (Result, error) {
		server := httptest.NewServer(handler)
		defer server.Close()
		c := NewClient(server.URL, 150*time.Millisecond)
		if method == http.MethodGet {
			return c.Lookup(context.Background(), run, key, Authorize)
		}
		return c.Send(context.Background(), run, key, Request{Kind: Authorize})
	}
	say := func(status int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status); fmt.Fprint(w, body) }
	}
	silent := func(_ http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // until then the server does not notice the client leaving
		<-r.Context().Done()
	}
	for name, c := range map[string]struct {
		handler http.HandlerFunc
		want    Status
	}{
		"approved":           {say(200, reply(Approved, `,"authorizationId":"auth_1"`)), Approved},
		"declined":           {say(200, reply(Declined, "")), Declined},
		"pending":            {say(202, reply(Pending, "")), Pending},
		"no reply in time":   {silent, Unknown},
		"connection dropped": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, Unknown},
		"reply cut short": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "900")
			fmt.Fprint(w, reply(Declined, ""))
		}, Unknown},
		"provider failing":          {say(500, reply(Declined, "")), Unknown},
		"provider busy":             {say(503, `{"code":"BUSY"}`), Unknown},
		"not JSON":                  {say(200, "declined"), Unknown},
		"empty":                     {say(200, ""), Unknown},
		"decline for another key":   {say(200, `{"runId":"`+run+`","operationKey":"authorize:2","kind":"authorize","status":"declined"}`), Unknown},
		"decline for another run":   {say(200, `{"runId":"run_b","operationKey":"`+key+`","kind":"authorize","status":"declined"}`), Unknown},
		"answer to a capture":       {say(200, `{"runId":"`+run+`","operationKey":"`+key+`","kind":"capture","status":"refused"}`), Unknown},
		"decline marked unfinished": {say(202, reply(Declined, "")), Unknown},
		"pending marked finished":   {say(200, reply(Pending, "")), Unknown},
		"approved without proof":    {say(200, reply(Approved, "")), Unknown},
		"invented status":           {say(200, reply("rejected", "")), Unknown},
		"redirect":                  {func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", 307) }, Unknown},
		"bare 404":                  {say(404, "not here"), Unknown},
	} {
		for _, method := range []string{http.MethodPut, http.MethodGet} {
			got, err := send(t, method, c.handler)
			if err != nil || got.Status != c.want {
				t.Errorf("%s %s: got %s %v (%s), want %s", method, name, got.Status, err, got.Reason, c.want)
			}
			if got.Final() != (c.want == Approved || c.want == Declined) {
				t.Errorf("%s %s: final %v", method, name, got.Final())
			}
		}
	}
	missing := say(404, `{"code":"OPERATION_NOT_RECORDED","message":"x"}`)
	if got, err := send(t, http.MethodGet, missing); err != nil || got.Status != NotRecorded || got.Final() {
		t.Errorf("lookup of nothing: %+v %v", got, err)
	}
	var rejected *Rejection
	if got, err := send(t, http.MethodPut, say(409, `{"code":"OPERATION_KEY_REUSED"}`)); !errors.As(err, &rejected) || rejected.HTTPStatus != 409 || got.Status != Unknown {
		t.Errorf("rejection: %+v %v", got, err)
	}
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	if got, err := NewClient("http://"+closed.Addr().String(), time.Second).Send(context.Background(), run, key, Request{Kind: Authorize}); err != nil || got.Status != Unknown {
		t.Errorf("nobody listening: %+v %v", got, err)
	}
}
