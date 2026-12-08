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
	s := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme})

	code, _, body := doGetBody(s, "/api/vm/7_web/xml", nil)
	if code != http.StatusOK {
		t.Fatalf("xml for known domain = %d, want 200", code)
	}
	if !strings.Contains(body, "<name>7_web</name>") {
		t.Errorf("xml body doesn't match the cached copy, got: %q", body)
	}

	// A domain in the snapshot whose XML never landed (poll died mid-way)
	// is a 404, not an empty 200 — a blank file is useless.
	if code, _, _ := doGetBody(s, "/api/vm/9_no_xml/xml", nil); code != http.StatusNotFound {
		t.Errorf("xml for snapshot domain with no stored XML = %d, want 404", code)
	}

	// A guessed name the poller never reported is worth nothing.
	if code, _, _ := doGetBody(s, "/api/vm/99_nope/xml", nil); code != http.StatusNotFound {
		t.Errorf("xml for unknown domain = %d, want 404", code)
	}
}

// TestVMsPayloadOmitsXML keeps /api/vms lean: the XML viewer has its own
// route, so shipping every VM's full domain XML on every 1.5s poll would
// waste bytes. The snapshot must still carry it server-side — the XML
// route reads the same cache.
func TestVMsPayloadOmitsXML(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{
		Connected: true,
		VMs: []model.VM{
			{Domain: "7_web", XML: "<domain type='kvm'>\n  <name>7_web</name>\n</domain>"},
		},
	})
	s := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme})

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

// TestRefreshRoutePokesNudge checks the refresh route pokes the channel
// exactly once when there is room, drops pokes when the buffer is full,
// and does not panic when no channel was wired (tests pass nil).
func TestRefreshRoutePokesNudge(t *testing.T) {
	nudge := make(chan struct{}, 1)
	s := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Nudge: nudge})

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

	// Buffer full: the second poke is dropped, not queued, and still 200.
	// The channel still holds the first poke — that is the debounce
	// working.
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

	// No channel wired: still 200, no panic, no poke anywhere.
	sNoNudge := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme})
	rec = httptest.NewRecorder()
	sNoNudge.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh with nil nudge = %d, want 200", rec.Code)
	}
}

// TestPageMarkupSyncWithRoutes keeps the page's fetches pointing at the
// routes that exist, in the spirit of TestAuthMarkupSyncWithPage: the
// expansion panel's XML viewer, the refresh button, the CSRF header and
// the action affordances must never drift away from the server.
func TestPageMarkupSyncWithRoutes(t *testing.T) {
	page := string(indexHTML)

	for _, want := range []string{
		`fetch("/api/refresh"`,
		"/api/vm/",
		// Built from the Go constants: if either the header name or the
		// value ever changes, this pin fails until the page matches.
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
		`id="cf-check"`,
		`dialog#edit-dialog { max-width: 570px;`,
		`id="iso-file"`,
		`#edit-dialog input[type="text"], #edit-dialog input[type="number"]`,
		`#vnc-dialog a {`,
		`id="iso-upload"`,
		`/api/iso/upload`,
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

// TestVMDisplayRoute pins the console route: the password is served
// here and nowhere else, and the route joins the token tier the moment
// a token is configured.
func TestVMDisplayRoute(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{
		Connected: true,
		VMs: []model.VM{
			{Domain: "3_win", ID: 3, Display: &model.Display{Protocol: "vnc", Port: "5900", Listen: "0.0.0.0", Password: "s3cret-console"}},
			{Domain: "7_web"}, // no display device
		},
	})

	// Open deployment (no token): the route serves the display and its
	// password, mirroring what the raw XML route already exposes.
	open := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme})
	code, _, body := doGetBody(open, "/api/vm/3_win/display", nil)
	if code != http.StatusOK {
		t.Fatalf("display = %d, want 200", code)
	}
	for _, want := range []string{`"protocol": "vnc"`, `"port": "5900"`, `"password": "s3cret-console"`} {
		if !strings.Contains(body, want) {
			t.Errorf("display body missing %s, got: %s", want, body)
		}
	}

	// A VM with no display device: display null, still 200.
	code, _, body = doGetBody(open, "/api/vm/7_web/display", nil)
	if code != http.StatusOK || !strings.Contains(body, `"display": null`) {
		t.Errorf("display for VM without a console = %d %s, want 200 with display null", code, body)
	}

	// The password never rides the VM list, but the non-secret display
	// fields do.
	_, _, body = doGetBody(open, "/api/vms", nil)
	if strings.Contains(body, "s3cret-console") {
		t.Error("/api/vms carries the VNC password; only the display route may serve it")
	}
	if !strings.Contains(body, `"protocol": "vnc"`) {
		t.Errorf("/api/vms should still carry the display's non-secret fields, got: %s", body)
	}

	// With the middleware on, the display device's web console port
	// rides along — the noVNC tab connects there.
	withPort := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme,
		VMConfig: &fakeVMConfig{devices: []truenas.VMDevice{
			{ID: 9, Dtype: "DISPLAY", Attributes: map[string]any{"type": "VNC", "port": float64(5900), "web_port": float64(5700)}},
		}}})
	code, _, body = doGetBody(withPort, "/api/vm/3_win/display", nil)
	if code != http.StatusOK || !strings.Contains(body, `"webPort": 5700`) {
		t.Errorf("display with a web console port = %d %s, want webPort 5700", code, body)
	}

	// Web access off: the port is set but nothing listens on it, so
	// the route serves 0 and the console tab asks for web access.
	webOff := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme,
		VMConfig: &fakeVMConfig{devices: []truenas.VMDevice{
			{ID: 9, Dtype: "DISPLAY", Attributes: map[string]any{"type": "VNC", "port": float64(5900), "web_port": float64(5700), "web": false}},
		}}})
	code, _, body = doGetBody(webOff, "/api/vm/3_win/display", nil)
	if code != http.StatusOK || !strings.Contains(body, `"webPort": 0`) {
		t.Errorf("display with web access off = %d %s, want webPort 0", code, body)
	}

	// VNC with web off next to SPICE with web on: the SPICE web port
	// is never the console target, and both devices are listed.
	mixed := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme,
		VMConfig: &fakeVMConfig{devices: []truenas.VMDevice{
			{ID: 9, Dtype: "DISPLAY", Attributes: map[string]any{"type": "VNC", "port": float64(5900), "web_port": float64(5907), "web": false}},
			{ID: 10, Dtype: "DISPLAY", Attributes: map[string]any{"type": "SPICE", "port": float64(5906), "web_port": float64(5955), "web": true}},
		}}})
	code, _, body = doGetBody(mixed, "/api/vm/3_win/display", nil)
	var got struct {
		WebPort  int              `json:"webPort"`
		Displays []map[string]any `json:"displays"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusOK {
		t.Fatalf("vnc off + spice on = %d %s (%v)", code, body, err)
	}
	if got.WebPort != 0 || len(got.Displays) != 2 {
		t.Errorf("vnc off + spice on: webPort %d, %d displays; want 0 and 2", got.WebPort, len(got.Displays))
	}

	// VNC with web on next to SPICE: the VNC web port wins.
	mixedOn := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme,
		VMConfig: &fakeVMConfig{devices: []truenas.VMDevice{
			{ID: 10, Dtype: "DISPLAY", Attributes: map[string]any{"type": "SPICE", "port": float64(5906), "web_port": float64(5955), "web": true}},
			{ID: 9, Dtype: "DISPLAY", Attributes: map[string]any{"type": "VNC", "port": float64(5900), "web_port": float64(5907), "web": true}},
		}}})
	_, _, body = doGetBody(mixedOn, "/api/vm/3_win/display", nil)
	got.WebPort = 0
	if err := json.Unmarshal([]byte(body), &got); err != nil || got.WebPort != 5907 {
		t.Errorf("vnc on + spice = %s (%v), want webPort 5907", body, err)
	}

	// Token configured: anonymous gets 401, Bearer gets the password.
	tok := New(Config{Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: "tok-1"})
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
