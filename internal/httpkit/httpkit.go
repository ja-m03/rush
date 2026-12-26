// Package httpkit is the HTTP behavior every local RUSH service shares: request
// IDs, loopback and same-origin checks, bounded strict JSON and one error shape.
package httpkit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"rush/internal/id"

	"github.com/jackc/pgx/v5/pgconn"
)

// maxBody bounds every request body. The largest legal command is far smaller.
const maxBody = 4 << 10

type requestIDKey struct{}

// RequestID names the request in logs and answers.
func RequestID(r *http.Request) string {
	v, _ := r.Context().Value(requestIDKey{}).(string)
	return v
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Seen is told of every finished request. route is the pattern it matched, "/"
// if none did. status is 0 if the connection was closed without an answer.
type Seen func(route string, status int, took time.Duration)

// Wrap puts the shared checks and logging in front of a service.
func Wrap(log *slog.Logger, next http.Handler, seen ...Seen) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		reqID := id.New("req")
		rec := &recorder{ResponseWriter: w}
		r = r.WithContext(context.WithValue(r.Context(), requestIDKey{}, reqID))
		h := rec.Header()
		h.Set("X-Request-Id", reqID)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		defer func() {
			cause := recover()
			if cause != nil && cause != http.ErrAbortHandler {
				log.Error("panic", "request", reqID, "cause", cause, "stack", string(debug.Stack()))
				if rec.status == 0 {
					Fail(rec, r, http.StatusInternalServerError, "INTERNAL", "The service failed unexpectedly.", true)
				}
			}
			took := time.Since(started)
			route := r.Pattern // the mux has filled it in by now
			if route == "" {
				route = "/"
			}
			log.Info("http", "request", reqID, "method", r.Method, "path", r.URL.Path, "route", route,
				"status", rec.status, "durationUs", took.Microseconds())
			for _, tell := range seen {
				tell(route, rec.status, took)
			}
			if cause == http.ErrAbortHandler {
				panic(cause) // the server closes the connection without an answer
			}
		}()
		if !localHost(r.Host) || !sameOrigin(r) {
			Fail(rec, r, http.StatusForbidden, "FORBIDDEN_ORIGIN", "This service only answers its own local pages.", false)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(rec, r)
	})
}

// localHost defeats DNS rebinding: a hostile page can point its own name at
// 127.0.0.1, but the Host header still carries that name.
func localHost(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	ip := net.ParseIP(trimBrackets(host))
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func trimBrackets(host string) string {
	if len(host) > 1 && host[0] == '[' && host[len(host)-1] == ']' {
		return host[1 : len(host)-1]
	}
	return host
}

// sameOrigin rejects cross-site mutations. Command-line clients send no Origin.
func sameOrigin(r *http.Request) bool {
	// Browsers let any page open a WebSocket to any address and read what comes,
	// so an upgrade is treated like a mutation.
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Upgrade") == "" {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		site := r.Header.Get("Sec-Fetch-Site")
		return site == "" || site == "same-origin" || site == "none"
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// WriteJSON sends one uncacheable JSON answer.
func WriteJSON(w http.ResponseWriter, status int, body any) {
	raw, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(append(raw, '\n'))
}

// Problem is the error shape shared by every endpoint.
type Problem struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"requestId"`
	Retryable bool   `json:"retryable"`
}

// Fail sends a Problem.
func Fail(w http.ResponseWriter, r *http.Request, status int, code, message string, retryable bool) {
	WriteJSON(w, status, Problem{code, message, RequestID(r), retryable})
}

// Decode reads one JSON object with only known fields, or answers the request.
func Decode(w http.ResponseWriter, r *http.Request, into any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	err := dec.Decode(into)
	if err == nil && dec.Decode(&struct{}{}) != io.EOF {
		err = errors.New("trailing data")
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		Fail(w, r, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "The request body is too large.", false)
	case err != nil:
		Fail(w, r, http.StatusBadRequest, "INVALID_BODY", "Send one JSON object with only the documented fields.", false)
	}
	return err == nil
}

// Broken reports infrastructure trouble as such. It is never disguised as a
// sold seat, and it is never stored as the answer to a command.
func Broken(log *slog.Logger, w http.ResponseWriter, r *http.Request, err error) {
	log.Error("request failed", "request", RequestID(r), "error", err.Error())
	var pg *pgconn.PgError
	var connect *pgconn.ConnectError
	switch {
	case errors.As(err, &pg) && pg.Code == "55P03", errors.Is(err, context.DeadlineExceeded):
		w.Header().Set("Retry-After", "1")
		Fail(w, r, http.StatusServiceUnavailable, "BUSY", "The request waited too long. Retry with the same key.", true)
	case errors.As(err, &connect), errors.As(err, &pg) && strings.HasPrefix(pg.Code, "57P"), pgconn.SafeToRetry(err):
		w.Header().Set("Retry-After", "1")
		Fail(w, r, http.StatusServiceUnavailable, "DATABASE_UNAVAILABLE", "The outcome is unknown. Retry with the same key.", true)
	default:
		Fail(w, r, http.StatusInternalServerError, "INTERNAL", "The outcome is unknown. Retry with the same key.", true)
	}
}
