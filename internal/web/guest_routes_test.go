package web

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

// fakeGuest is the GuestSubmitter interface, with set answers. It records
// the last request.
type fakeGuest struct {
	err      error
	user     string
	password string
	keys     []string
}

func (f *fakeGuest) SubmitGuestPassword(domain, user, password string) (*actions.Job, error) {
	f.user, f.password = user, password
	if f.err != nil {
		return nil, f.err
	}
	return &actions.Job{ID: "pw1", Domain: domain, Action: actions.ActionGuestPassword}, nil
}

func (f *fakeGuest) SubmitSSHKeys(domain, user string, keys []string) (*actions.Job, error) {
	f.user, f.keys = user, keys
	if f.err != nil {
		return nil, f.err
	}
	return &actions.Job{ID: "ssh1", Domain: domain, Action: actions.ActionSSHKeys}, nil
}

func (f *fakeGuest) GuestSSHKeys(domain, user string) ([]string, error) {
	f.user = user
	return []string{"ssh-ed25519 AAAA alice@laptop"}, f.err
}

func guestServer(fullAdmin bool, g GuestSubmitter, logs *bytes.Buffer) *Server {
	log := discardLogger()
	if logs != nil {
		log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return New(Config{
		Cache:   model.NewCache(),
		Log:     log,
		Theme:   DefaultTheme,
		Token:   "tok-1",
		Truenas: &fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, FullAdmin: fullAdmin}},
		Guest:   g,
	})
}

// TestGuestPasswordRoute checks the route: tier 3, the login and the
// CSRF header guard it, and the password never goes into a log line.
func TestGuestPasswordRoute(t *testing.T) {
	var logs bytes.Buffer
	fake := &fakeGuest{}
	s := guestServer(true, fake, &logs)
	cookie := loginCookie(t, s, "tok-1")

	rec := postJSON(s, "/api/vm/4_alpine/guest-password", cookie, `{"username":"alice","password":"Hunter2-secret"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("password = %d %s, want 202", rec.Code, rec.Body.String())
	}
	if fake.user != "alice" || fake.password != "Hunter2-secret" {
		t.Errorf("store got %q/%q", fake.user, fake.password)
	}
	if strings.Contains(logs.String(), "Hunter2-secret") {
		t.Error("a log line has the password")
	}
	if strings.Contains(rec.Body.String(), "Hunter2-secret") {
		t.Error("the reply has the password")
	}

	if rec := postJSON(s, "/api/vm/4_alpine/guest-password", "", `{}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("no cookie = %d, want 401", rec.Code)
	}
	if rec := post(s, "/api/vm/4_alpine/guest-password", cookie, false); rec.Code != http.StatusForbidden {
		t.Errorf("no CSRF header = %d, want 403", rec.Code)
	}

	fake.err = fmt.Errorf("%w: the agent in 4_alpine does not support guest-set-user-password", actions.ErrAgentUnsupported)
	if rec := postJSON(s, "/api/vm/4_alpine/guest-password", cookie, `{"username":"a","password":"b"}`); rec.Code != http.StatusConflict {
		t.Errorf("unsupported agent = %d, want 409", rec.Code)
	}
	fake.err = fmt.Errorf("%w: bad user", actions.ErrBadGuestRequest)
	if rec := postJSON(s, "/api/vm/4_alpine/guest-password", cookie, `{"username":"","password":"b"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad request = %d, want 400", rec.Code)
	}
}

// TestGuestRoutesNeedTier3 checks the refusals below tier 3: a key
// without FULL_ADMIN, and no middleware at all.
func TestGuestRoutesNeedTier3(t *testing.T) {
	scoped := guestServer(false, &fakeGuest{}, nil)
	cookie := loginCookie(t, scoped, "tok-1")
	if rec := postJSON(scoped, "/api/vm/4_alpine/guest-password", cookie, `{"username":"a","password":"b"}`); rec.Code != http.StatusForbidden {
		t.Errorf("tier 2 password = %d, want 403", rec.Code)
	}
	if rec := postJSON(scoped, "/api/vm/4_alpine/ssh-keys", cookie, `{"username":"a","keys":["ssh-ed25519 AAAA"]}`); rec.Code != http.StatusForbidden {
		t.Errorf("tier 2 ssh keys = %d, want 403", rec.Code)
	}

	noMiddleware := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Token: "tok-1", Guest: &fakeGuest{}})
	cookie = loginCookie(t, noMiddleware, "tok-1")
	if rec := postJSON(noMiddleware, "/api/vm/4_alpine/guest-password", cookie, `{"username":"a","password":"b"}`); rec.Code != http.StatusForbidden {
		t.Errorf("tier 1 password = %d, want 403", rec.Code)
	}

	noToken := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Guest: &fakeGuest{},
		Truenas: &fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, FullAdmin: true}}})
	if rec := postJSON(noToken, "/api/vm/4_alpine/guest-password", "", `{"username":"a","password":"b"}`); rec.Code == http.StatusAccepted {
		t.Error("without a token the password route must not exist")
	}
}

func TestSSHKeyRoutes(t *testing.T) {
	fake := &fakeGuest{}
	s := guestServer(true, fake, nil)
	cookie := loginCookie(t, s, "tok-1")

	rec := postJSON(s, "/api/vm/4_alpine/ssh-keys", cookie, `{"username":"alice","keys":["ssh-ed25519 AAAA alice"]}`)
	if rec.Code != http.StatusAccepted || fake.user != "alice" || len(fake.keys) != 1 {
		t.Errorf("add = %d %s, store got %q %v", rec.Code, rec.Body.String(), fake.user, fake.keys)
	}

	req := httptest.NewRequest("GET", "/api/vm/4_alpine/ssh-keys?user=alice", nil)
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set("Cookie", cookie)
	get := httptest.NewRecorder()
	s.Handler().ServeHTTP(get, req)
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), "alice@laptop") {
		t.Errorf("list = %d %s", get.Code, get.Body.String())
	}
}
