package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func httptestRequest(method, path string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "203.0.113.7:4444"
	return req
}

// TestXMLRouteServesSnapshotCopy checks the happy path: a domain the
// poller reported gets its cached XML back, byte for byte.
func TestXMLRouteServesSnapshotCopy(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{
		Connected: true,
		VMs: []model.VM{
			{Domain: "7_web", XML: "<domain type='kvm'>\n  <name>7_web</name>\n</domain>"},
			{Domain: "9_no_xml", XML: ""},
		},
	})
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme})

	code, _, body := doGetBody(s, "/api/vm/7_web/xml", nil)
	if code != http.StatusOK {
		t.Fatalf("xml for known domain = %d, want 200", code)
	}
	if !strings.Contains(body, "<name>7_web</name>") {
		t.Errorf("xml body doesn't match the cached copy, got: %q", body)
	}

	// A domain in the snapshot without XML, because the poll stopped,
	// gives a 404, not an empty 200. An empty file is useless.
	if code, _, _ := doGetBody(s, "/api/vm/9_no_xml/xml", nil); code != http.StatusNotFound {
		t.Errorf("xml for snapshot domain with no stored XML = %d, want 404", code)
	}

	// A guessed name the poller never reported is worth nothing.
	if code, _, _ := doGetBody(s, "/api/vm/99_nope/xml", nil); code != http.StatusNotFound {
		t.Errorf("xml for unknown domain = %d, want 404", code)
	}
}

// TestVMsPayloadOmitsXML keeps /api/vms small. The XML viewer has its own
// route. The full domain XML of every VM in every 1.5s poll would waste
// bytes. The snapshot on the server must still have it, because the XML
// route reads the same cache.
func TestVMsPayloadOmitsXML(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{
		Connected: true,
		VMs: []model.VM{
			{Domain: "7_web", XML: "<domain type='kvm'>\n  <name>7_web</name>\n</domain>"},
		},
	})
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme})

	code, _, body := doGetBody(s, "/api/vms", nil)
	if code != http.StatusOK {
		t.Fatalf("/api/vms = %d, want 200", code)
	}
	if strings.Contains(body, "xml") {
		t.Error("/api/vms body contains XML; the payload should carry only the parsed fields")
	}

	// Same cache, dedicated route: the XML is still there for the viewer.
	code, _, body = doGetBody(s, "/api/vm/7_web/xml", nil)
	if code != http.StatusOK {
		t.Fatalf("/api/vm/7_web/xml = %d, want 200 (XML must stay cached server-side)", code)
	}
	if !strings.Contains(body, "<name>7_web</name>") {
		t.Errorf("xml body doesn't match the cached copy, got: %q", body)
	}
}

// TestRefreshRoutePokesNudge checks three things. The refresh route sends
// one nudge when the channel has space. It drops a nudge when the buffer
// is full. It does not panic without a channel; tests give nil.
func TestRefreshRoutePokesNudge(t *testing.T) {
	nudge := make(chan struct{}, 1)
	s := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Nudge: nudge})

	req := httptestRequest("POST", "/api/refresh")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first refresh = %d, want 200", rec.Code)
	}
	select {
	case <-nudge:
	default:
		t.Fatal("first refresh should have poked the nudge channel")
	}

	// Buffer full: the route drops the second nudge and still answers 200.
	// The channel still holds the first nudge. That is the minimum interval
	// at work.
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("second refresh = %d, want 200", rec.Code)
	}
	if len(nudge) != 1 {
		t.Fatalf("nudge channel holds %d pokes, want 1 (second must be dropped)", len(nudge))
	}

	// Wrong method never reaches the handler: the mux sends the GET to the
	// page catch-all, which 404s unknown paths. Either way, no poke.
	reqGet := httptestRequest("GET", "/api/refresh")
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, reqGet)
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /api/refresh = %d, want 404", rec.Code)
	}
	if len(nudge) != 1 {
		t.Fatalf("nudge channel holds %d pokes after GET, want 1", len(nudge))
	}

	// No channel: still 200, no panic, no poke anywhere.
	sNoNudge := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme})
	rec = httptest.NewRecorder()
	sNoNudge.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh with nil nudge = %d, want 200", rec.Code)
	}
}

// TestPageMarkupSyncWithRoutes keeps the fetches of the page on routes
// that exist, as TestAuthMarkupSyncWithPage does. The XML viewer of the
// panel, the refresh button, the CSRF header and the action controls must
// always match the server.
func TestPageMarkupSyncWithRoutes(t *testing.T) {
	page := string(indexHTML)

	for _, want := range []string{
		`fetch("/api/refresh"`,
		"/api/vm/",
		// Built from the Go constants: if either the header name or the
		// value ever changes, this check fails until the page matches.
		fmt.Sprintf(`"%s": "%s"`, CSRFHeaderName, CSRFHeaderValue),
		`/api/vm/${encodeURIComponent(domain)}/`,
		`/api/actions/shutdown-all`,
		`fetch("/api/datasets"`,
		`id="btn-settings"`,
		`id="settings-dialog"`,
		`id="image-location-select"`,
		`id="zvol-location-select"`,
		`"pademelon.imageLocation"`,
		`"pademelon.zvolLocation"`,
		`/api/vm/${encodeURIComponent(domain)}/display`,
		`data-vnc=`,
		`id="vnc-dialog"`,
		`id="vnc-close"`,
		`id="vnc-copy"`,
		`id="vnc-copy"`,
		`id="btn-create"`,
		`id="btn-clone"`,
		`id="clone-submit"`,
		`id="create-dialog"`,
		`id="create-submit"`,
		`fetch("/api/wizard"`,
		`/api/vm/create`,
		`/api/vm/create`,
		`data-edit=`,
		`id="edit-dialog"`,
		`id="edit-save"`,
		`/api/vm/${encodeURIComponent(editDomain)}/config`,
		"`/api/vm/${encodeURIComponent(editDomain)}/` + path",
		`editSubmit("update"`,
		`editSubmit("device-update"`,
		`editSubmit("device-delete"`,
		`editSubmit("device-add"`,
		`id="btn-tasks"`,
		`id="tasks-dialog"`,
		`id="task-form-dialog"`,
		`fetch("/api/tasks"`,
		`id="move-dialog"`,
		`/zvol-move`,
		`/zvol-destroy`,
		`id="btn-delete"`,
		`id="delete-dialog"`,
		`/vm-delete`,
		`id="add-dev-type"`,
		`id="add-dev-submit"`,
		`id="cf-check"`,
		`dialog#edit-dialog { max-width: 570px;`,
		`id="iso-file"`,
		`#edit-dialog input[type="text"], #edit-dialog input[type="number"]`,
		`#vnc-dialog a {`,
		`id="iso-upload"`,
		`/api/iso/upload`,
		`id="btn-images"`,
		`id="images-dialog"`,
		`/api/image/download`,
		`/api/image/downloads`,
		`id="btn-refresh"`,
		`id="btn-shutdown-all"`,
		`id="xml-dialog"`,
		`id="confirm-dialog"`,
		`class="vmcell"`,
		`class="detail"`,
		`class="menu-btn"`,
		`caps.actions`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html missing %q", want)
		}
	}
}

// TestVMDisplayRoute checks the console route. Only this route serves the
// password. The route needs the login.
func TestVMDisplayRoute(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{
		Connected: true,
		VMs: []model.VM{
			{Domain: "3_win", ID: 3, Display: &model.Display{Protocol: "vnc", Port: "5900", Listen: "0.0.0.0", Password: "s3cret-console"}},
			{Domain: "7_web"}, // no display device
		},
	})

	// With the login, the route serves the display and its password.
	open := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: testToken})
	code, _, body := doGetBody(open, "/api/vm/3_win/display", bearer())
	if code != http.StatusOK {
		t.Fatalf("display = %d, want 200", code)
	}
	for _, want := range []string{`"protocol": "vnc"`, `"port": "5900"`, `"password": "s3cret-console"`} {
		if !strings.Contains(body, want) {
			t.Errorf("display body missing %s, got: %s", want, body)
		}
	}

	// A VM with no display device: display null, still 200.
	code, _, body = doGetBody(open, "/api/vm/7_web/display", bearer())
	if code != http.StatusOK || !strings.Contains(body, `"display": null`) {
		t.Errorf("display for VM without a console = %d %s, want 200 with display null", code, body)
	}

	// The VM list never carries the password, but the non-secret display
	// fields do.
	_, _, body = doGetBody(open, "/api/vms", nil)
	if strings.Contains(body, "s3cret-console") {
		t.Error("/api/vms carries the VNC password; only the display route may serve it")
	}
	if !strings.Contains(body, `"protocol": "vnc"`) {
		t.Errorf("/api/vms should still carry the display's non-secret fields, got: %s", body)
	}

	// With the middleware on, the route lists every display device.
	// The browser flag follows the XML display: VNC with a fixed port.
	// The listen address of 3_win is 0.0.0.0, and the test sets no
	// middleware host. Thus there is no host to dial, and the flag is
	// false with a reason.
	mixed := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: testToken,
		VMConfig: &fakeVMConfig{devices: []truenas.VMDevice{
			{ID: 9, Dtype: "DISPLAY", Attributes: map[string]any{"type": "VNC", "port": float64(5900), "web": false}},
			{ID: 10, Dtype: "DISPLAY", Attributes: map[string]any{"type": "SPICE", "port": float64(5906), "web_port": float64(5955), "web": true}},
		}}})
	code, _, body = doGetBody(mixed, "/api/vm/3_win/display", bearer())
	var got struct {
		Browser    bool             `json:"browser"`
		BrowserWhy string           `json:"browserWhy"`
		Displays   []map[string]any `json:"displays"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusOK {
		t.Fatalf("vnc + spice = %d %s (%v)", code, body, err)
	}
	if len(got.Displays) != 2 || got.Displays[0]["protocol"] != "vnc" || got.Displays[1]["protocol"] != "spice" {
		t.Errorf("displays = %v, want vnc and spice", got.Displays)
	}
	if got.Browser || got.BrowserWhy == "" {
		t.Errorf("browser = %v (%q), want false with a reason: no host to dial", got.Browser, got.BrowserWhy)
	}

	// A VM made by the wizard and not started yet: the XML has no display,
	// but the middleware row has one. The route shows the row as pending,
	// and the browser flag is false with "start the VM first".
	fresh := model.NewCache()
	fresh.Set(model.Snapshot{Connected: true, VMs: []model.VM{{Domain: "12_test2", ID: 12, State: "stopped"}}})
	pendingSrv := New(Config{Truenas: adminKey(), Cache: fresh, Log: discardLogger(), Theme: DefaultTheme, Token: testToken,
		VMConfig: &fakeVMConfig{devices: []truenas.VMDevice{
			{ID: 30, Dtype: "DISPLAY", Attributes: map[string]any{"type": "VNC", "port": float64(5901), "bind": "0.0.0.0", "password": "pw-1", "web": false}},
		}}})
	code, _, body = doGetBody(pendingSrv, "/api/vm/12_test2/display", bearer())
	var pend struct {
		Display    map[string]any `json:"display"`
		Pending    bool           `json:"pending"`
		Browser    bool           `json:"browser"`
		BrowserWhy string         `json:"browserWhy"`
	}
	if err := json.Unmarshal([]byte(body), &pend); err != nil || code != http.StatusOK {
		t.Fatalf("pending display = %d %s (%v)", code, body, err)
	}
	if !pend.Pending || pend.Display["protocol"] != "vnc" || pend.Display["port"] != "5901" || pend.Display["password"] != "pw-1" {
		t.Errorf("pending display = %+v, want the middleware VNC row marked pending", pend)
	}
	if pend.Browser || !strings.Contains(pend.BrowserWhy, "start the VM") {
		t.Errorf("browser = %v (%q), want false with a start hint", pend.Browser, pend.BrowserWhy)
	}

	// Anonymous gets 401, Bearer gets the password.
	tok := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: "tok-1"})
	code, _, _ = doGetBody(tok, "/api/vm/3_win/display", nil)
	if code != http.StatusUnauthorized {
		t.Errorf("anonymous display with token on = %d, want 401", code)
	}
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer tok-1")
	code, _, body = doGetBody(tok, "/api/vm/3_win/display", hdr)
	if code != http.StatusOK || !strings.Contains(body, `"password": "s3cret-console"`) {
		t.Errorf("bearer display = %d, want 200 with the password", code)
	}
}
