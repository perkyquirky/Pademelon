package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

// fakeVNC listens on 127.0.0.1 and echoes every byte back, which is
// enough to prove the proxy copies both ways.
func fakeVNC(t *testing.T) (port string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
}

func proxyServer(t *testing.T, vms ...model.VM) *httptest.Server {
	t.Helper()
	cache := model.NewCache()
	cache.Set(model.Snapshot{Connected: true, VMs: vms})
	srv := httptest.NewServer(New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: testToken}).Handler())
	t.Cleanup(srv.Close)
	return srv
}

func wsURL(srv *httptest.Server, domain string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/vm/" + domain + "/vnc"
}

// TestVNCProxyCopiesBothWays dials the route like noVNC does and checks
// that bytes reach the VNC port and come back.
func TestVNCProxyCopiesBothWays(t *testing.T) {
	port := fakeVNC(t)
	srv := proxyServer(t, model.VM{Domain: "4_alpine", ID: 4,
		Display: &model.Display{Protocol: "vnc", Port: port, Listen: "127.0.0.1"}})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL(srv, "4_alpine"), &websocket.DialOptions{Subprotocols: []string{"binary"}, HTTPHeader: bearer()})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.CloseNow()
	if ws.Subprotocol() != "binary" {
		t.Errorf("subprotocol = %q, want binary", ws.Subprotocol())
	}
	if err := ws.Write(ctx, websocket.MessageBinary, []byte("RFB 003.008\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, got, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "RFB 003.008\n" {
		t.Errorf("echo = %q, want the bytes sent", got)
	}
}

// TestVNCProxyRefuses covers the cases the route must not proxy.
func TestVNCProxyRefuses(t *testing.T) {
	port := fakeVNC(t)
	vms := []model.VM{
		{Domain: "4_alpine", Display: &model.Display{Protocol: "vnc", Port: port, Listen: "127.0.0.1"}},
		{Domain: "5_spice", Display: &model.Display{Protocol: "spice", Port: "5906", Listen: "127.0.0.1"}},
		{Domain: "6_auto", Display: &model.Display{Protocol: "vnc", Port: "-1", Listen: "127.0.0.1"}},
		{Domain: "7_nohost", Display: &model.Display{Protocol: "vnc", Port: "5900", Listen: "0.0.0.0"}},
	}
	srv := proxyServer(t, vms...)
	cases := []struct {
		domain string
		want   int
	}{
		{"9_nope", http.StatusNotFound},
		{"5_spice", http.StatusConflict},
		{"6_auto", http.StatusConflict},
		{"7_nohost", http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		req, err := http.NewRequest("GET", srv.URL+"/api/vm/"+tc.domain+"/vnc", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header = bearer()
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tc.domain, err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Errorf("%s: status %d, want %d", tc.domain, res.StatusCode, tc.want)
		}
	}

	// No cookie and no Bearer header gets 401.
	res, err := http.Get(srv.URL + "/api/vm/4_alpine/vnc")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: status %d, want 401", res.StatusCode)
	}
}

// TestDisplayPasswordFallsBackToMiddleware covers the usual libvirt
// case: the domain XML has no passwd (it needs secure info), and the
// middleware device row carries the password. The row on the same
// protocol and port wins; the SPICE row's password must not leak in.
func TestDisplayPasswordFallsBackToMiddleware(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{Connected: true, VMs: []model.VM{
		{Domain: "4_alpine", ID: 4, Display: &model.Display{Protocol: "vnc", Port: "5900", Listen: "0.0.0.0"}},
	}})
	s := New(Config{Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme, Token: testToken,
		VMConfig: &fakeVMConfig{devices: []truenas.VMDevice{
			{ID: 58, Dtype: "DISPLAY", Attributes: map[string]any{"type": "SPICE", "port": float64(5900), "password": "spice-pw"}},
			{ID: 56, Dtype: "DISPLAY", Attributes: map[string]any{"type": "VNC", "port": float64(5900), "password": "vnc-pw"}},
		}}})
	code, _, body := doGetBody(s, "/api/vm/4_alpine/display", bearer())
	if code != http.StatusOK || !strings.Contains(body, `"password": "vnc-pw"`) {
		t.Fatalf("display = %d %s, want the VNC row's password", code, body)
	}
	if strings.Count(body, `"password": "spice-pw"`) != 1 {
		t.Errorf("the SPICE password should appear in its own row only: %s", body)
	}
}

// TestVNCProxySessionCap fills every slot, then checks the next
// console is refused.
func TestVNCProxySessionCap(t *testing.T) {
	port := fakeVNC(t)
	srv := proxyServer(t, model.VM{Domain: "4_alpine",
		Display: &model.Display{Protocol: "vnc", Port: port, Listen: "127.0.0.1"}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i := 0; i < maxVNCSessions; i++ {
		ws, _, err := websocket.Dial(ctx, wsURL(srv, "4_alpine"), &websocket.DialOptions{HTTPHeader: bearer()})
		if err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
		defer ws.CloseNow()
	}
	_, res, err := websocket.Dial(ctx, wsURL(srv, "4_alpine"), &websocket.DialOptions{HTTPHeader: bearer()})
	if err == nil {
		t.Fatal("a session over the cap was accepted")
	}
	if res == nil || res.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("over the cap: response %v, want 503", res)
	}
}
