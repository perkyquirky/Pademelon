package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"

	"pademelon/internal/actions"
	"pademelon/internal/model"
)

// fakeActions is the whole ActionSubmitter interface, with set answers.
// It lets the route tests walk status codes and envelopes without a
// hypervisor.
type fakeActions struct {
	job        actions.Job
	err        error
	list       []actions.Job
	planned    []string
	skipped    []string
	lastDomain string
	lastAction actions.Action
	snapName   string
}

// SubmitSnapshot keeps the name, then does the same as Submit.
func (f *fakeActions) SubmitSnapshot(domain, name string) (*actions.Job, error) {
	f.snapName = name
	return f.Submit(domain, actions.ActionSnapshot)
}

func (f *fakeActions) Submit(domain string, action actions.Action) (*actions.Job, error) {
	f.lastDomain, f.lastAction = domain, action
	if f.err != nil {
		// The real store returns the running job with ErrInFlight, so the
		// reply can carry it. Do the same when the test gives a job.
		if f.job.ID != "" {
			return &f.job, f.err
		}
		return nil, f.err
	}
	f.job = actions.Job{ID: "abc123", Domain: domain, Action: action, State: actions.StatePending}
	return &f.job, nil
}
func (f *fakeActions) List() []actions.Job { return f.list }
func (f *fakeActions) ShutdownAll() ([]string, []string) {
	return f.planned, f.skipped
}
func (f *fakeActions) SubmitRestore(_ context.Context, domain string, opts actions.RestoreOpts) (*actions.Job, error) {
	f.lastDomain = domain
	if f.err != nil {
		return nil, f.err
	}
	f.job = actions.Job{ID: "rest1", Domain: domain, Action: actions.ActionRestore, Snapshot: opts.SnapshotID, Mode: opts.Mode}
	return &f.job, nil
}
func (f *fakeActions) SubmitDelete(_ context.Context, domain, snapshotID string) (*actions.Job, error) {
	f.lastDomain = domain
	if f.err != nil {
		return nil, f.err
	}
	f.job = actions.Job{ID: "del1", Domain: domain, Action: actions.ActionDelete, Snapshot: snapshotID}
	return &f.job, nil
}

func newActionsTestServer(token string, submitter ActionSubmitter) *Server {
	return New(Config{
		Truenas: adminKey(),
		Cache:   model.NewCache(),
		Log:     discardLogger(),
		Theme:   DefaultTheme,
		Token:   token,
		Actions: submitter,
	})
}

// post sends a POST with the CSRF header and optional cookie, like the
// page's fetches do.
func post(s *Server, path, cookie string, withCSRF bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, nil)
	req.RemoteAddr = "203.0.113.7:4444"
	if withCSRF {
		req.Header.Set(CSRFHeaderName, CSRFHeaderValue)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestActionRoutesUnregisteredWithoutActions(t *testing.T) {
	// Nil store: the routes do not exist. You can see that a read-only
	// deployment is read-only at runtime, not only with grep. The mux
	// answers a POST to an unregistered path with 405, because the page
	// route serves only GETs. That is the correct "this server does not do
	// that".
	s := newActionsTestServer("", nil)

	rec := post(s, "/api/vm/14_alpine_test/shutdown", "", true)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("action route with actions disabled = %d, want 405", rec.Code)
	}
	rec = post(s, "/api/actions/shutdown-all", "", true)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("shutdown-all with actions disabled = %d, want 405", rec.Code)
	}
}

func TestTypedNilStoreCountsAsDisabled(t *testing.T) {
	// Regression: a nil *Store in the interface once registered routes
	// that panicked when used. Capabilities also said that actions were
	// on. A typed nil must count as off, as an untyped nil does.
	var typedNil *actions.Store
	s := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Actions: typedNil})

	code, _, body := doGetBody(s, "/api/capabilities", nil)
	if code != http.StatusOK || !strings.Contains(body, `"actions": false`) {
		t.Errorf("capabilities with typed-nil store = %d %s, want actions false", code, body)
	}
	rec := post(s, "/api/vm/14_alpine_test/shutdown", "", true)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("action route with typed-nil store = %d, want 405 (unregistered)", rec.Code)
	}
}

func TestActionRoutesRequireToken(t *testing.T) {
	s := newActionsTestServer("tok-123", &fakeActions{})

	rec := post(s, "/api/vm/14_alpine_test/shutdown", "", true)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("action without credentials = %d, want 401", rec.Code)
	}

	// The server must refuse a request without the CSRF header, also with
	// a valid token. The header is the second lock: a cross-site script
	// needs a CORS preflight for it, and the server never answers one.
	req := httptest.NewRequest("POST", "/api/vm/14_alpine_test/shutdown", nil)
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set("Authorization", "Bearer tok-123")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("action without CSRF header = %d, want 403", rec.Code)
	}
}

func TestSubmitActionHappyPathAndErrors(t *testing.T) {
	fa := &fakeActions{}
	s := newActionsTestServer("tok-123", fa)
	cookie := loginCookie(t, s, "tok-123")

	rec := post(s, "/api/vm/14_alpine_test/shutdown", cookie, true)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit = %d, want 202", rec.Code)
	}
	var got actions.Job
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("job decode: %v", err)
	}
	if got.ID != "abc123" || got.Action != actions.ActionShutdown {
		t.Errorf("job = %+v", got)
	}
	if fa.lastDomain != "14_alpine_test" || fa.lastAction != actions.ActionShutdown {
		t.Errorf("submitter saw %s/%s", fa.lastDomain, fa.lastAction)
	}

	// Unknown verb: a wrong address, so 404. A 400 would tell that the
	// server read the body.
	rec = post(s, "/api/vm/14_alpine_test/reboot-the-forest", cookie, true)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown verb = %d, want 404", rec.Code)
	}

	// Unknown domain and bad state map to 404 / 409 respectively.
	fa.err = actions.ErrUnknownDomain
	rec = post(s, "/api/vm/99_ghost/start", cookie, true)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown domain = %d, want 404", rec.Code)
	}

	fa.err = actions.ErrInvalidState
	rec = post(s, "/api/vm/14_alpine_test/start", cookie, true)
	if rec.Code != http.StatusConflict {
		t.Errorf("invalid state = %d, want 409", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "invalid state") {
		t.Errorf("409 body should explain itself, got: %s", rec.Body.String())
	}

	// A running job gives 409 *with* that job. Thus the caller can watch
	// it, and does not start a second one.
	fa.err = actions.ErrInFlight
	fa.job = actions.Job{ID: "twin", Domain: "14_alpine_test", Action: actions.ActionShutdown, State: actions.StateRunning}
	rec = post(s, "/api/vm/14_alpine_test/shutdown", cookie, true)
	if rec.Code != http.StatusConflict {
		t.Errorf("in-flight = %d, want 409", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"id": "twin"`) {
		t.Errorf("409 body should carry the in-flight job, got: %s", rec.Body.String())
	}
}

func TestShutdownAllAndJobsRoutes(t *testing.T) {
	fa := &fakeActions{
		planned: []string{"14_alpine_test"},
		skipped: []string{"12_test (no agent)"},
		list:    []actions.Job{{ID: "abc123", Domain: "14_alpine_test", Action: actions.ActionShutdown, State: actions.StateOK}},
	}
	s := newActionsTestServer("tok-123", fa)
	cookie := loginCookie(t, s, "tok-123")

	rec := post(s, "/api/actions/shutdown-all", cookie, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("shutdown-all = %d, want 200", rec.Code)
	}
	var plan struct {
		Planned []string `json:"planned"`
		Skipped []string `json:"skipped"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &plan); err != nil {
		t.Fatalf("plan decode: %v", err)
	}
	if len(plan.Planned) != 1 || len(plan.Skipped) != 1 {
		t.Errorf("plan = %+v", plan)
	}

	code, _, body := doGetBody(s, "/api/actions", cookieHeader(cookie))
	if code != http.StatusOK {
		t.Fatalf("jobs = %d, want 200", code)
	}
	if !strings.Contains(body, "abc123") {
		t.Errorf("jobs body missing the job id, got: %s", body)
	}
}

func TestCapabilitiesAdvertiseActions(t *testing.T) {
	on := newActionsTestServer("", &fakeActions{})
	code, _, body := doGetBody(on, "/api/capabilities", nil)
	if code != http.StatusOK || !strings.Contains(body, `"actions": true`) {
		t.Errorf("capabilities with actions on = %d %s, want actions true", code, body)
	}

	off := newActionsTestServer("", nil)
	_, _, body = doGetBody(off, "/api/capabilities", nil)
	if !strings.Contains(body, `"actions": false`) {
		t.Errorf("capabilities with actions off = %s, want actions false", body)
	}
}

// loginCookie walks the Bearer login so tests can hold a session cookie.
func loginCookie(t *testing.T, s *Server, token string) string {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/auth/check", nil)
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d, want 200", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("login issued %d cookies", len(cookies))
	}
	return cookies[0].String()
}

func cookieHeader(cookie string) http.Header {
	h := http.Header{}
	h.Set("Cookie", cookie)
	return h
}

// pageActionVerbs collects every action verb that the page can send: the
// item(...) calls of the power menu, and the panel buttons with data-act.
// TestPagePowerMenuVerbsMatchServer checks this set against ParseAction.
// TestPageActionVerbsHaveHandlerPaths checks it against the routes of
// handleAction. Both use this one function, so both ends stay the same.
func pageActionVerbs(page string) map[string]bool {
	verbs := map[string]bool{}
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`item\("([a-z-]+)"`),
		regexp.MustCompile(`data-act="([a-z-]+)"`),
	} {
		for _, m := range re.FindAllStringSubmatch(page, -1) {
			verbs[m[1]] = true
		}
	}
	return verbs
}

// TestPagePowerMenuVerbsMatchServer keeps the action buttons of the page
// and the Go verb list the same, as the theme sync tests do. ParseAction
// must accept every verb that the page can send, from the power menu and
// from the panel buttons. If you add a verb on one side only, the build
// fails. Thus nobody can forget the other side.
func TestPagePowerMenuVerbsMatchServer(t *testing.T) {
	menuVerbs := pageActionVerbs(string(indexHTML))
	if len(menuVerbs) == 0 {
		t.Fatal("no action verbs found in index.html; did the menu markup change shape?")
	}
	serverVerbs := map[string]bool{}
	for _, a := range actions.Actions() {
		serverVerbs[string(a)] = true
	}

	var menuOnly, serverOnly []string
	for v := range menuVerbs {
		if !serverVerbs[v] {
			menuOnly = append(menuOnly, v)
		}
	}
	for v := range serverVerbs {
		if !menuVerbs[v] {
			serverOnly = append(serverOnly, v)
		}
	}
	if len(menuOnly) > 0 || len(serverOnly) > 0 {
		t.Errorf("page verbs and ParseAction disagree: page-only %v, server-only %v", menuOnly, serverOnly)
	}
}

// TestPageActionVerbsHaveHandlerPaths checks the part of the menu rule
// that the verb list cannot see. handleAction must send every verb that
// the page shows to IMMEDIATE (runs on the click) or to CONFIRMS (dialog
// first). A verb in neither list silently does nothing. That occurred:
// reboot did not work behind a "restart" key from the first UI commit,
// and pause and resume had no path. The test also finds a handler entry
// that no button can reach, so an old key cannot hide.
func TestPageActionVerbsHaveHandlerPaths(t *testing.T) {
	page := string(indexHTML)
	rendered := pageActionVerbs(page)
	if len(rendered) == 0 {
		t.Fatal("no action verbs found in index.html; did the menu markup change shape?")
	}

	// The routing side: the IMMEDIATE set literal and every CONFIRMS key.
	set := regexp.MustCompile(`const IMMEDIATE = new Set\(\[([^\]]*)\]\)`).FindStringSubmatch(page)
	if set == nil {
		t.Fatal("no IMMEDIATE verb set in handleAction; did the page markup change shape?")
	}
	immediate := map[string]bool{}
	for _, v := range strings.Split(set[1], ",") {
		immediate[strings.Trim(strings.TrimSpace(v), `"`)] = true
	}
	confirms := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^ {2}"?([a-z-]+)"?: +vm =>`).FindAllStringSubmatch(page, -1) {
		confirms[m[1]] = true
	}
	if len(confirms) == 0 {
		t.Fatal("no CONFIRMS entries found; did the page markup change shape?")
	}

	var unrouted, orphaned, double []string
	for v := range immediate {
		if confirms[v] {
			double = append(double, v)
		}
		if !rendered[v] {
			orphaned = append(orphaned, v)
		}
	}
	for v := range confirms {
		if !rendered[v] {
			orphaned = append(orphaned, v)
		}
	}
	for v := range rendered {
		if !immediate[v] && !confirms[v] {
			unrouted = append(unrouted, v)
		}
	}
	sort.Strings(unrouted)
	sort.Strings(orphaned)
	sort.Strings(double)
	if len(unrouted) > 0 || len(orphaned) > 0 || len(double) > 0 {
		t.Errorf("handleAction routing and the page's buttons disagree: unrouted %v, orphaned %v, routed twice %v", unrouted, orphaned, double)
	}
}

// TestSubmitSnapshotWithoutMiddlewareIs503: the snapshot verb exists, but
// the integration is off. "Service unavailable" means "try later, or
// change the configuration". 409 means "you did something wrong".
func TestSubmitSnapshotWithoutMiddlewareIs503(t *testing.T) {
	fa := &fakeActions{err: actions.ErrMiddlewareOff}
	s := newActionsTestServer("tok-123", fa)
	cookie := loginCookie(t, s, "tok-123")

	rec := post(s, "/api/vm/14_alpine_test/snapshot", cookie, true)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("snapshot with integration off = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "middleware integration is off") {
		t.Errorf("503 body should say why, got: %s", rec.Body.String())
	}
}

// TestSubmitSnapshotName: the body is optional, and it carries the name
// that the user chose. A body that is not JSON submits nothing.
func TestSubmitSnapshotName(t *testing.T) {
	cases := []struct {
		body, name string
		status     int
	}{
		{"", "", http.StatusAccepted},
		{`{"name":"before-upgrade"}`, "before-upgrade", http.StatusAccepted},
		{`{"name":`, "", http.StatusBadRequest},
	}
	for _, c := range cases {
		fa := &fakeActions{}
		s := newActionsTestServer("tok-123", fa)
		req := httptest.NewRequest("POST", "/api/vm/14_alpine_test/snapshot", strings.NewReader(c.body))
		req.RemoteAddr = "203.0.113.7:4444"
		req.Header.Set(CSRFHeaderName, CSRFHeaderValue)
		req.Header.Set("Cookie", loginCookie(t, s, "tok-123"))
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != c.status || fa.snapName != c.name {
			t.Errorf("body %q: status %d, name %q; want %d, %q", c.body, rec.Code, fa.snapName, c.status, c.name)
		}
	}
}

func TestRestoreAndDeleteRoutes(t *testing.T) {
	fa := &fakeActions{}
	s := newActionsTestServer("tok-123", fa)
	cookie := loginCookie(t, s, "tok-123")
	path := "/api/vm/14_alpine_test/snapshot/nvme%2Fvms%2Fx%40pademelon-x-1/restore"

	// Happy staged restore: 202 with the job envelope.
	rec := postJSON(s, path, cookie, `{"mode":"staged","startAfter":true,"ack":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("staged restore = %d, want 202 (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"id": "rest1"`) || !strings.Contains(rec.Body.String(), `"mode": "staged"`) {
		t.Errorf("restore body = %s", rec.Body.String())
	}

	// Direct restore of a running VM without ack: 409, the reason says so.
	fa.err = actions.ErrInvalidState
	rec = postJSON(s, path, cookie, `{"mode":"direct","ack":false}`)
	if rec.Code != http.StatusConflict {
		t.Errorf("direct without ack = %d, want 409", rec.Code)
	}

	// A guard that could not check, because the middleware was down at
	// submit time: 503 with the reason. Never a 404, which would mean "no
	// such snapshot".
	fa.err = actions.ErrGuardUnavailable
	rec = postJSON(s, path, cookie, `{"mode":"staged"}`)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "could not be verified") {
		t.Errorf("unverifiable snapshot = %d %s, want 503", rec.Code, rec.Body.String())
	}
	rec = postDelete(s, "/api/vm/14_alpine_test/snapshot/nvme%2Fvms%2Fx%40pademelon-x-1", cookie)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("delete with unverifiable snapshot = %d, want 503", rec.Code)
	}

	// Unknown snapshot: 404.
	fa.err = actions.ErrUnknownSnapshot
	rec = postJSON(s, path, cookie, `{"mode":"staged"}`)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown snapshot = %d, want 404", rec.Code)
	}

	// A malformed mode: 400.
	fa.err = actions.ErrBadRestore
	rec = postJSON(s, path, cookie, `{"mode":"sideways"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bad mode = %d, want 400", rec.Code)
	}

	// No body at all: 400, not a 500 from a nil decode.
	rec = post(s, path, cookie, true)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("bodyless restore = %d, want 400", rec.Code)
	}

	// Delete: 202, then 404 for an unknown snapshot.
	fa.err = nil
	rec = postDelete(s, "/api/vm/14_alpine_test/snapshot/nvme%2Fvms%2Fx%40pademelon-x-1", cookie)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"action": "delete"`) {
		t.Errorf("delete = %d %s, want 202 delete job", rec.Code, rec.Body.String())
	}
	fa.err = actions.ErrUnknownSnapshot
	rec = postDelete(s, "/api/vm/14_alpine_test/snapshot/nvme%2Fvms%2Fx%40ghost", cookie)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown snapshot delete = %d, want 404", rec.Code)
	}

	// Both routes sit behind the CSRF guard like every other write.
	fa.err = nil
	req := httptest.NewRequest("POST", path, strings.NewReader(`{"mode":"staged"}`))
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set("Cookie", cookie)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("restore without CSRF header = %d, want 403", rec.Code)
	}
	req = httptest.NewRequest("DELETE", "/api/vm/14_alpine_test/snapshot/nvme%2Fvms%2Fx%40pademelon-x-1", nil)
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set("Cookie", cookie)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("delete without CSRF header = %d, want 403", rec.Code)
	}
}

// postJSON posts a JSON body with the CSRF header, like the page's
// restore fetches do.
func postJSON(s *Server, path, cookie, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set(CSRFHeaderName, CSRFHeaderValue)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// postDelete sends a DELETE with the CSRF header.
func postDelete(s *Server, path, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("DELETE", path, nil)
	req.RemoteAddr = "203.0.113.7:4444"
	req.Header.Set(CSRFHeaderName, CSRFHeaderValue)
	req.Header.Set("Cookie", cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}
