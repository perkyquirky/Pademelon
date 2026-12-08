package web

import (
	"net/http"
	"strings"
	"testing"

	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

// TestTierAndFullAdminGate checks the tier in /api/capabilities and the
// server-side gate on a tier-3 route: a key without FULL_ADMIN gets 403
// with the reason, a FULL_ADMIN key gets through.
func TestTierAndFullAdminGate(t *testing.T) {
	newServer := func(tn TruenasStatusProvider) *Server {
		return New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Token: "a-long-enough-token",
			Truenas: tn, Datasets: &fakeDatasets{out: []string{"tank"}}})
	}

	off := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme})
	if _, _, body := doGetBody(off, "/api/capabilities", nil); !strings.Contains(body, `"tier": 1`) {
		t.Errorf("no middleware: %s, want tier 1", body)
	}

	scoped := newServer(&fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, Roles: []string{"SNAPSHOT_READ"}}})
	if _, _, body := doGetBody(scoped, "/api/capabilities", nil); !strings.Contains(body, `"tier": 2`) {
		t.Errorf("scoped key: %s, want tier 2", body)
	}
	code, _, body := doGetBody(scoped, "/api/datasets", nil)
	if code != http.StatusForbidden || !strings.Contains(body, "FULL_ADMIN") {
		t.Errorf("scoped key on a tier-3 route = %d %q, want 403 naming FULL_ADMIN", code, body)
	}

	admin := newServer(&fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, FullAdmin: true}})
	if _, _, body := doGetBody(admin, "/api/capabilities", nil); !strings.Contains(body, `"tier": 3`) {
		t.Errorf("admin key: %s, want tier 3", body)
	}
	if code, _, body := doGetBody(admin, "/api/datasets", nil); code != http.StatusOK {
		t.Errorf("admin key on a tier-3 route = %d %q, want 200", code, body)
	}

	// A FULL_ADMIN key without a login token stays at tier 2: every
	// device on the network would have full control of the NAS.
	open := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme,
		Truenas:  &fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, FullAdmin: true}},
		Datasets: &fakeDatasets{out: []string{"tank"}}})
	if _, _, body := doGetBody(open, "/api/capabilities", nil); !strings.Contains(body, `"tier": 2`) || !strings.Contains(body, "PADAMELON_TOKEN") {
		t.Errorf("admin key without a token: %s, want tier 2 with the reason", body)
	}
	if code, _, body := doGetBody(open, "/api/datasets", nil); code != http.StatusForbidden || !strings.Contains(body, "PADAMELON_TOKEN") {
		t.Errorf("admin key without a token on a tier-3 route = %d %q, want 403", code, body)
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
