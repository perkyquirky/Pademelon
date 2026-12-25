package web

import (
	"net/http"
	"strings"

	"pademelon/internal/truenas"
)

// Pademelon works only with a TrueNAS API key that has FULL_ADMIN. This
// file holds the one check for it.

// openRoutes are the API routes that answer before TrueNAS confirms the
// key. The page needs them to show why it is locked, and to log in.
var openRoutes = map[string]bool{
	"/api/capabilities": true,
	"/api/truenas":      true,
	"/api/auth/check":   true,
	"/api/auth/logout":  true,
}

// truenasStatus is the middleware status. A server without a client has
// an empty status, so it stays locked.
func (s *Server) truenasStatus() truenas.Status {
	if s.truenas == nil {
		return truenas.Status{}
	}
	return s.truenas.Status()
}

// keyProblem tells why Pademelon is locked. An empty reason means that
// TrueNAS confirmed a FULL_ADMIN key. That answer stays while the
// connection is down, so the power actions continue to work.
func keyProblem(st truenas.Status) (code int, reason string) {
	switch {
	case st.FullAdmin:
		return http.StatusOK, ""
	case st.RolesKnown:
		return http.StatusForbidden, "the TrueNAS API key does not have FULL_ADMIN; give Pademelon an administrator key"
	case st.Connected:
		return http.StatusForbidden, "Pademelon cannot read the roles of the TrueNAS API key"
	default:
		return http.StatusServiceUnavailable, "Pademelon is not connected to TrueNAS, so it cannot check the API key"
	}
}

// lockReason is keyProblem for this server. A server that is not set up
// is locked, whatever the middleware says.
func (s *Server) lockReason() (code int, reason string) {
	if len(s.missing) > 0 {
		return http.StatusServiceUnavailable, setupReason
	}
	return keyProblem(s.truenasStatus())
}

// requireAdminKey refuses each API route, apart from openRoutes, until
// TrueNAS confirms the key. The check is in one place, so a new route
// cannot miss it.
func (s *Server) requireAdminKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") && !openRoutes[r.URL.Path] {
			if code, reason := s.lockReason(); reason != "" {
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, reason, code)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
