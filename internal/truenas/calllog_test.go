package truenas

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestCallDebugLineHasNoParams checks the debug line of each middleware
// call. It names the method. It never holds the parameters, because the
// login sends the API key.
func TestCallDebugLineHasNoParams(t *testing.T) {
	f := newFake(t, false)
	var buf syncBuf
	cfg := testConfig(f)
	cfg.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	if _, err := c.Call(context.Background(), "system.version"); err != nil {
		t.Fatalf("Call: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, `msg="middleware call" method=system.version`) {
		t.Errorf("no debug line for the call:\n%s", out)
	}
	if !strings.Contains(out, "method=auth.login_ex") {
		t.Errorf("no debug line for the login:\n%s", out)
	}
	if strings.Contains(out, cfg.APIKey) {
		t.Errorf("the API key is in the log:\n%s", out)
	}
}
