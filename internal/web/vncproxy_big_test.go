package web

import (
	"bytes"
	"context"
	"log/slog"
	"math/rand"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"pademelon/internal/model"
)

// TestVNCProxyLargeUpdate sends 1 MiB from a fake VNC server, as a large
// screen update does. The browser side must get the same bytes, in
// frames of at most the copy buffer. The close log line must have the
// byte counts.
func TestVNCProxyLargeUpdate(t *testing.T) {
	payload := make([]byte, 1<<20)
	rand.New(rand.NewSource(1)).Read(payload)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_, _ = c.Write(payload)
		c.Close()
	}()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)

	var logs syncBuf
	cache := model.NewCache()
	cache.Set(model.Snapshot{Connected: true, VMs: []model.VM{{Domain: "4_alpine", ID: 4,
		Display: &model.Display{Protocol: "vnc", Port: port, Listen: "127.0.0.1"}}}})
	log := slog.New(slog.NewTextHandler(&logs, nil))
	srv := httptest.NewServer(New(Config{Truenas: adminKey(), Cache: cache, Log: log, Theme: DefaultTheme, Token: testToken}).Handler())
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, wsURL(srv, "4_alpine"), &websocket.DialOptions{Subprotocols: []string{"binary"}, HTTPHeader: bearer()})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(16 << 20)

	var got bytes.Buffer
	for got.Len() < len(payload) {
		_, msg, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read after %d bytes: %v", got.Len(), err)
		}
		if len(msg) > vncCopyBuffer {
			t.Errorf("frame of %d bytes, want at most %d", len(msg), vncCopyBuffer)
		}
		got.Write(msg)
	}
	if !bytes.Equal(got.Bytes(), payload) {
		t.Fatal("the browser side got different bytes")
	}

	want := "bytes_out=" + strconv.Itoa(len(payload))
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(logs.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("close line has no %s:\n%s", want, logs.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}
