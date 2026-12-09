package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pademelon/internal/imagefetch"
	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

// fakeFetcher records the last request and gives set answers.
type fakeFetcher struct {
	err      error
	last     imagefetch.Request
	canceled string
}

func (f *fakeFetcher) Start(req imagefetch.Request) (imagefetch.Job, error) {
	f.last = req
	if f.err != nil {
		return imagefetch.Job{}, f.err
	}
	return imagefetch.Job{ID: "dl1", Name: "a.iso", State: imagefetch.StateRunning}, nil
}

func (f *fakeFetcher) List() []imagefetch.Job {
	return []imagefetch.Job{{ID: "dl1", Name: "a.iso", State: imagefetch.StateRunning, Bytes: 5, Total: 10}}
}

func (f *fakeFetcher) Cancel(id string) error {
	if id != "dl1" {
		return fmt.Errorf("%w: %s", imagefetch.ErrUnknownJob, id)
	}
	f.canceled = id
	return nil
}

func (f *fakeFetcher) AllowLAN() bool { return false }

func imageServer(fullAdmin bool, token string, f ImageFetcher) *Server {
	return New(Config{
		Cache:   model.NewCache(),
		Log:     discardLogger(),
		Theme:   DefaultTheme,
		Token:   token,
		Truenas: &fakeTruenas{st: truenas.Status{Connected: true, RolesKnown: true, FullAdmin: fullAdmin}},
		Images:  f,
	})
}

func TestImageDownloadRoutes(t *testing.T) {
	fake := &fakeFetcher{}
	s := imageServer(true, "tok-1", fake)
	cookie := loginCookie(t, s, "tok-1")

	rec := postJSON(s, "/api/image/download", cookie, `{"dataset":"tank/isos","url":"https://example.org/a.iso","sha256":""}`)
	if rec.Code != http.StatusAccepted || fake.last.URL != "https://example.org/a.iso" || fake.last.Dataset != "tank/isos" {
		t.Errorf("start = %d %s, got %+v", rec.Code, rec.Body.String(), fake.last)
	}

	req := httptest.NewRequest("GET", "/api/image/downloads", nil)
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set("Cookie", cookie)
	list := httptest.NewRecorder()
	s.Handler().ServeHTTP(list, req)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"bytes": 5`) {
		t.Errorf("list = %d %s", list.Code, list.Body.String())
	}

	if rec := postJSON(s, "/api/image/downloads/dl1/cancel", cookie, `{}`); rec.Code != http.StatusOK || fake.canceled != "dl1" {
		t.Errorf("cancel = %d", rec.Code)
	}
	if rec := postJSON(s, "/api/image/downloads/nope/cancel", cookie, `{}`); rec.Code != http.StatusNotFound {
		t.Errorf("cancel unknown = %d, want 404", rec.Code)
	}

	fake.err = fmt.Errorf("%w: bad url", imagefetch.ErrBadRequest)
	if rec := postJSON(s, "/api/image/download", cookie, `{"url":"ftp://x"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad request = %d, want 400", rec.Code)
	}
	fake.err = fmt.Errorf("%w: two run", imagefetch.ErrBusy)
	if rec := postJSON(s, "/api/image/download", cookie, `{"url":"https://x/a.iso"}`); rec.Code != http.StatusConflict {
		t.Errorf("busy = %d, want 409", rec.Code)
	}
	fake.err = nil

	if rec := postJSON(s, "/api/image/download", "", `{}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("no cookie = %d, want 401", rec.Code)
	}
	if rec := post(s, "/api/image/download", cookie, false); rec.Code != http.StatusForbidden {
		t.Errorf("no CSRF header = %d, want 403", rec.Code)
	}
}

// TestImageDownloadNeedsTier3AndToken checks the refusals: a key without
// FULL_ADMIN, and a deployment with no token, where the routes do not
// exist at all.
func TestImageDownloadNeedsTier3AndToken(t *testing.T) {
	scoped := imageServer(false, "tok-1", &fakeFetcher{})
	cookie := loginCookie(t, scoped, "tok-1")
	if rec := postJSON(scoped, "/api/image/download", cookie, `{"url":"https://x/a.iso"}`); rec.Code != http.StatusForbidden {
		t.Errorf("tier 2 = %d, want 403", rec.Code)
	}

	fake := &fakeFetcher{}
	open := imageServer(true, "", fake)
	if rec := postJSON(open, "/api/image/download", "", `{"dataset":"tank/isos","url":"https://x/a.iso"}`); rec.Code == http.StatusAccepted || fake.last.URL != "" {
		t.Errorf("without a token the download route must not exist: %d", rec.Code)
	}
}
