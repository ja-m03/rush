package httpapi

import (
	"crypto/subtle"
	"net/http"
)

const controlCookie = "rush_control"

// openControl gives the local page or command line permission to create runs.
// It is a different credential from a buyer session. ServeHTTP has already
// refused foreign hosts and origins, and SameSite keeps other sites out.
func (s *Server) openControl(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: controlCookie, Value: s.controlToken, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "open"})
}

func (s *Server) controlled(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(controlCookie)
		if err != nil || subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(s.controlToken)) != 1 {
			fail(w, r, http.StatusUnauthorized, "CONTROL_SESSION_REQUIRED", "Open a local control session first.", false)
			return
		}
		next(w, r)
	}
}
