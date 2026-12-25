package web

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

// adminKey is a middleware with a FULL_ADMIN key, so the gate lets each
// request through.
func adminKey() *fakeTruenas {
	return &fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, FullAdmin: true}}
}

// testToken is the login token of the test servers.
const testToken = "tok-1"

// bearer is the header of a request that has the login.
func bearer() http.Header {
	return http.Header{"Authorization": {"Bearer " + testToken}}
}

// TestAdminKeyGate checks that the API stays locked until TrueNAS
// confirms a FULL_ADMIN key, and that the reply tells why.
func TestAdminKeyGate(t *testing.T) {
	cases := []struct {
		name     string
		provider TruenasStatusProvider
		code     int
		reason   string
	}{
		{"no client", nil, http.StatusServiceUnavailable, "not connected"},
		{"not connected yet", &fakeTruenas{}, http.StatusServiceUnavailable, "not connected"},
		{"scoped key", &fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, Roles: []string{"SNAPSHOT_READ"}}}, http.StatusForbidden, "FULL_ADMIN"},
		{"unknown roles", &fakeTruenas{st: truenas.Status{Connected: true}}, http.StatusForbidden, "cannot read the roles"},
		{"admin key", adminKey(), http.StatusOK, ""},
		// The connection is down after a good login. The dashboard must
		// continue to show the VMs, so that you can stop them.
		{"admin key, connection down", &fakeTruenas{st: truenas.Status{RolesKnown: true, FullAdmin: true}}, http.StatusOK, ""},
	}
	for _, tc := range cases {
		s := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme,
			Token: "a-long-enough-token", Truenas: tc.provider})
		for _, path := range []string{"/api/vms", "/api/vm/1_alpha/snapshots"} {
			code, _, body := doGetBody(s, path, nil)
			// An unknown VM gets 404 when the gate lets the request through.
			want := tc.code
			if want == http.StatusOK && path != "/api/vms" {
				want = http.StatusNotFound
			}
			if code != want || !strings.Contains(body, tc.reason) {
				t.Errorf("%s: %s = %d %q, want %d with %q", tc.name, path, code, body, want, tc.reason)
			}
		}
		// The page needs these routes to show why it is locked.
		for _, path := range []string{"/", "/api/capabilities", "/api/truenas"} {
			if code, _, _ := doGetBody(s, path, nil); code != http.StatusOK {
				t.Errorf("%s: %s = %d, want 200", tc.name, path, code)
			}
		}
		_, _, body := doGetBody(s, "/api/truenas", nil)
		ready := `"ready":false`
		if tc.code == http.StatusOK {
			ready = `"ready":true`
		}
		if !strings.Contains(strings.ReplaceAll(body, " ", ""), ready) {
			t.Errorf("%s: /api/truenas = %s, want %s", tc.name, body, ready)
		}
	}
}

// TestSecurityHeaders checks the headers that every reply carries.
func TestSecurityHeaders(t *testing.T) {
	s := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme})
	_, res, _ := doGetBody(s, "/", nil)
	for h, want := range map[string]string{
		"X-Frame-Options":         "DENY",
		"Content-Security-Policy": "frame-ancestors 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
	} {
		if got := res.Header.Get(h); got != want {
			t.Errorf("%s = %q, want %q", h, got, want)
		}
	}
}

// A server with a missing setting serves the page and tells what is
// missing. It gives no VM data and reports that it is not healthy.
func TestSetupMode(t *testing.T) {
	h := New(Config{
		Cache:   model.NewCache(),
		Log:     slog.New(slog.DiscardHandler),
		Missing: []string{"TRUENAS_HOST"},
	}).Handler()
	get := func(path string) (int, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Code, rec.Body.String()
	}

	for path, want := range map[string]int{
		"/":                 http.StatusOK,
		"/api/vms":          http.StatusServiceUnavailable,
		"/api/settings":     http.StatusServiceUnavailable,
		"/healthz":          http.StatusServiceUnavailable,
		"/api/truenas":      http.StatusOK,
		"/api/capabilities": http.StatusOK,
	} {
		if code, _ := get(path); code != want {
			t.Errorf("GET %s = %d, want %d", path, code, want)
		}
	}
	_, body := get("/api/truenas")
	for _, want := range []string{`"ready": false`, `"TRUENAS_HOST"`, setupReason} {
		if !strings.Contains(body, want) {
			t.Errorf("/api/truenas lacks %q: %s", want, body)
		}
	}
	if _, body := get("/api/capabilities"); !strings.Contains(body, `"setup": true`) {
		t.Errorf("/api/capabilities lacks setup: %s", body)
	}
}
