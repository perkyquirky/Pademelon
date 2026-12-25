package web

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"pademelon/internal/model"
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

// TestLogRequestsSkipsSuccessfulReads checks the debug lines for HTTP
// requests. The page reads /api/vms every 1.5s, so a successful read
// writes no line. A failed request and a write request do, with the
// status code.
func TestLogRequestsSkipsSuccessfulReads(t *testing.T) {
	var buf syncBuf
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: log, Theme: DefaultTheme})
	h := s.Handler()

	do := func(method, path string) {
		req := httptest.NewRequest(method, path, nil)
		h.ServeHTTP(httptest.NewRecorder(), req)
	}
	do("GET", "/api/vms")
	if strings.Contains(buf.String(), "msg=http") {
		t.Errorf("a successful read wrote a line:\n%s", buf.String())
	}

	do("GET", "/api/no-such-route")
	if !strings.Contains(buf.String(), "path=/api/no-such-route status=404") {
		t.Errorf("a failed read wrote no line with its status:\n%s", buf.String())
	}

	do("POST", "/api/actions/x/start")
	if !strings.Contains(buf.String(), "method=POST") {
		t.Errorf("a write request wrote no line:\n%s", buf.String())
	}
}

// TestStatusRecorderUnwraps checks that http.ResponseController reaches
// the real writer through the recorder.
func TestStatusRecorderUnwraps(t *testing.T) {
	inner := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: inner}
	if err := http.NewResponseController(rec).Flush(); err != nil {
		t.Errorf("Flush through the recorder: %v", err)
	}
	rec.WriteHeader(http.StatusTeapot)
	rec.WriteHeader(http.StatusOK)
	if rec.status != http.StatusTeapot {
		t.Errorf("status = %d, want the first code, 418", rec.status)
	}
}
