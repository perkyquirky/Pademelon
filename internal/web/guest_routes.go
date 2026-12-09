package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"pademelon/internal/actions"
)

// GuestSubmitter is the part of the job store that the guest account
// routes use. These routes give root access to the guests, so they need
// tier 3. Nil turns the routes off.
type GuestSubmitter interface {
	SubmitGuestPassword(domain, user, password string) (*actions.Job, error)
	SubmitSSHKeys(domain, user string, keys []string) (*actions.Job, error)
	GuestSSHKeys(domain, user string) ([]string, error)
}

// maxGuestBody is the size limit of a password or SSH key request.
const maxGuestBody = 32 << 10

// registerGuestRoutes adds the guest account routes. It adds them only
// with a login token, because each route changes who can log in to a
// guest.
func (s *Server) registerGuestRoutes(mux *http.ServeMux) {
	if s.guest == nil || s.auth.token == "" {
		return
	}
	mux.Handle("POST /api/vm/{name}/guest-password", s.requireToken(csrfGuard(s.tier3(http.HandlerFunc(s.handleGuestPassword)))))
	mux.Handle("GET /api/vm/{name}/ssh-keys", s.requireToken(s.tier3(http.HandlerFunc(s.handleSSHKeysGet))))
	mux.Handle("POST /api/vm/{name}/ssh-keys", s.requireToken(csrfGuard(s.tier3(http.HandlerFunc(s.handleSSHKeysAdd)))))
}

// tier3 guards a route that needs tier 3 in all cases. fullAdmin lets a
// request through when the middleware is off. This guard does not: with
// the middleware off, the tier is 1, and the route answers 403.
func (s *Server) tier3(next http.Handler) http.Handler {
	return s.fullAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tier, _ := s.tier(); tier != 3 {
			http.Error(w, "this feature needs tier 3: a TrueNAS API key with FULL_ADMIN", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// handleGuestPassword sets the password of one guest user. The handler
// never logs the body.
func (s *Server) handleGuestPassword(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxGuestBody)).Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "a password change needs a JSON body: {username, password}"})
		return
	}
	job, err := s.guest.SubmitGuestPassword(domain, body.Username, body.Password)
	if s.guestSentinel(w, r, domain, job, err) {
		s.log.Info("guest password change submitted", "domain", domain, "user", body.Username, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleSSHKeysGet lists the authorized keys of one guest user.
func (s *Server) handleSSHKeysGet(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	user := r.URL.Query().Get("user")
	keys, err := s.guest.GuestSSHKeys(domain, user)
	if err != nil {
		s.guestSentinel(w, r, domain, nil, err)
		return
	}
	if keys == nil {
		keys = []string{}
	}
	s.actionJSON(w, http.StatusOK, map[string]any{"user": user, "keys": keys})
}

// handleSSHKeysAdd adds public keys for one guest user.
func (s *Server) handleSSHKeysAdd(w http.ResponseWriter, r *http.Request) {
	domain := r.PathValue("name")
	var body struct {
		Username string   `json:"username"`
		Keys     []string `json:"keys"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxGuestBody)).Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "an SSH key request needs a JSON body: {username, keys}"})
		return
	}
	job, err := s.guest.SubmitSSHKeys(domain, body.Username, body.Keys)
	if s.guestSentinel(w, r, domain, job, err) {
		s.log.Info("ssh keys submitted", "domain", domain, "user", body.Username, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// guestSentinel maps the store errors to status codes. It returns true
// when there is no error. The error texts never contain a password.
func (s *Server) guestSentinel(w http.ResponseWriter, r *http.Request, domain string, job *actions.Job, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, actions.ErrUnknownDomain):
		http.NotFound(w, r)
	case errors.Is(err, actions.ErrBadGuestRequest):
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, actions.ErrInvalidState), errors.Is(err, actions.ErrAgentUnsupported):
		s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case errors.Is(err, actions.ErrInFlight):
		s.actionJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "job": job})
	default:
		s.log.Error("guest request failed", "domain", domain, "err", err)
		s.actionJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
	}
	return false
}
