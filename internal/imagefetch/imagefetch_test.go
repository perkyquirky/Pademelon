package imagefetch

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ulikunitz/xz"
)

// fakeUploader reads the whole body, as the middleware does, and keeps
// it.
type fakeUploader struct {
	mu      sync.Mutex
	got     map[string]string
	started chan struct{}
}

func (f *fakeUploader) UploadImage(ctx context.Context, dataset, name string, _ int64, body io.Reader) error {
	if f.started != nil {
		close(f.started)
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.got == nil {
		f.got = map[string]string{}
	}
	f.got[dataset+"/"+name] = string(b)
	return ctx.Err()
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// waitEnd polls the job list until the job ends.
func waitEnd(t *testing.T, f *Fetcher, id string) Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range f.List() {
			if j.ID == id && j.State != StateRunning {
				return j
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("job %s did not end", id)
	return Job{}
}

func TestBlocked(t *testing.T) {
	cases := []struct {
		addr     string
		lan      bool
		want     bool
		contains string
	}{
		{"93.184.215.14", false, false, ""},
		{"2606:4700::1111", false, false, ""},
		{"127.0.0.1", true, true, "loopback"},
		{"::1", true, true, "loopback"},
		{"::ffff:127.0.0.1", true, true, "loopback"},
		{"169.254.169.254", true, true, "link-local"},
		{"fe80::1", true, true, "link-local"},
		{"0.0.0.0", true, true, "unspecified"},
		{"239.1.1.1", true, true, "multicast"},
		{"255.255.255.255", true, true, "broadcast"},
		{"198.18.0.1", true, true, "reserved"},
		{"192.168.1.100", false, true, "PADAMELON_IMAGE_URL_ALLOW_LAN"},
		{"10.0.0.5", false, true, "private"},
		{"172.16.0.1", false, true, "private"},
		{"fd00::1", false, true, "private"},
		{"100.100.1.1", false, true, "private"},
		{"192.168.1.100", true, false, ""},
		{"fd00::1", true, false, ""},
		{"100.100.1.1", true, false, ""},
	}
	for _, c := range cases {
		why := blocked(netip.MustParseAddr(c.addr), c.lan)
		if (why != "") != c.want || !strings.Contains(why, c.contains) {
			t.Errorf("blocked(%s, lan=%v) = %q", c.addr, c.lan, why)
		}
	}
}

// TestGuardedClientRefusesLoopback checks the guard on a real dial: the
// test server listens on loopback, so the guarded client must refuse it,
// also with LAN addresses allowed.
func TestGuardedClientRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "secret")
	}))
	defer srv.Close()
	_, err := guardedClient(true).Get(srv.URL + "/a.iso")
	if !errors.Is(err, errBlockedAddress) {
		t.Fatalf("get = %v, want errBlockedAddress", err)
	}
}

func TestCheck(t *testing.T) {
	good := Request{Dataset: "tank/isos", URL: "https://example.org/dl/alpine-virt-3.20.iso?token=x"}
	_, name, _, _, err := check(good)
	if err != nil || name != "alpine-virt-3.20.iso" {
		t.Fatalf("check = %q, %v", name, err)
	}
	for _, bad := range []Request{
		{Dataset: "", URL: good.URL},
		{Dataset: "tank/isos", URL: "ftp://example.org/a.iso"},
		{Dataset: "tank/isos", URL: "file:///etc/passwd"},
		{Dataset: "tank/isos", URL: "https:///a.iso"},
		{Dataset: "tank/isos", URL: "https://example.org/download"},
		{Dataset: "tank/isos", URL: "https://example.org/a.exe"},
		{Dataset: "tank/isos", URL: good.URL, Name: "../a.iso"},
		{Dataset: "tank/isos", URL: good.URL, Name: ".hidden.iso"},
		{Dataset: "tank/isos", URL: good.URL, SHA256: "abc"},
	} {
		if _, _, _, _, err := check(bad); !errors.Is(err, ErrBadRequest) {
			t.Errorf("check(%+v) = %v, want ErrBadRequest", bad, err)
		}
	}
	if _, name, _, _, err := check(Request{Dataset: "tank/isos", URL: "https://example.org/download", Name: "disk.qcow2"}); err != nil || name != "disk.qcow2" {
		t.Errorf("a given name = %q, %v", name, err)
	}
	// A compressed image keeps its name without the suffix. A compressed
	// file that is not an image is still refused.
	for url, want := range map[string][2]string{
		"https://example.org/os.img.xz":         {"os.raw", "xz"},
		"https://example.org/haos_ova.qcow2.XZ": {"haos_ova.qcow2", "xz"},
		"https://example.org/disk.raw.gz":       {"disk.raw", "gzip"},
	} {
		_, name, _, kind, err := check(Request{Dataset: "tank/isos", URL: url})
		if err != nil || name != want[0] || kind != want[1] {
			t.Errorf("check(%s) = %q, %q, %v; want %q, %q", url, name, kind, err, want[0], want[1])
		}
	}
	for _, url := range []string{"https://example.org/a.tar.gz", "https://example.org/a.xz"} {
		if _, _, _, _, err := check(Request{Dataset: "tank/isos", URL: url}); !errors.Is(err, ErrBadRequest) {
			t.Errorf("check(%s) = %v, want ErrBadRequest", url, err)
		}
	}
}

// compressed gives body compressed with kind.
func compressed(t *testing.T, kind, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	var w io.WriteCloser
	switch kind {
	case "xz":
		xw, err := xz.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		w = xw
	case "gzip":
		w = gzip.NewWriter(&buf)
	}
	if _, err := io.WriteString(w, body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestCompressedDownload checks that an xz or gzip download reaches the
// uploader decompressed, under the name without the suffix. The hash is
// the hash of the compressed file, as the publishers give it.
func TestCompressedDownload(t *testing.T) {
	plain := strings.Repeat("disk-image-bytes ", 5000)
	for kind, suffix := range map[string]string{"xz": ".xz", "gzip": ".gz"} {
		t.Run(kind, func(t *testing.T) {
			packed := compressed(t, kind, plain)
			sum := sha256.Sum256(packed)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(len(packed)))
				_, _ = w.Write(packed)
			}))
			defer srv.Close()
			up := &fakeUploader{}
			f := New(Config{Uploader: up, Log: quiet(), Client: http.DefaultClient})

			job, err := f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/os.img" + suffix, SHA256: hex.EncodeToString(sum[:])})
			if err != nil {
				t.Fatal(err)
			}
			if job.Name != "os.raw" || job.Compression != kind {
				t.Errorf("job name %q, compression %q", job.Name, job.Compression)
			}
			end := waitEnd(t, f, job.ID)
			if end.State != StateOK || end.Bytes != int64(len(packed)) || !strings.Contains(end.Detail, "decompressed from "+kind) {
				t.Errorf("job = %+v", end)
			}
			if up.got["tank/isos/os.raw"] != plain {
				t.Error("the uploader did not get the decompressed body")
			}

			// A hash of the decompressed file is not the hash of the
			// download, so the job fails.
			plainSum := sha256.Sum256([]byte(plain))
			job, _ = f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/b.img" + suffix, SHA256: hex.EncodeToString(plainSum[:])})
			if end := waitEnd(t, f, job.ID); end.State != StateFailed || !strings.Contains(end.Detail, "SHA-256") {
				t.Errorf("wrong hash job = %+v", end)
			}
		})
	}
}

// TestCorruptCompressedDownload checks that a body that is not valid xz
// fails, and that the message tells the user about the partial file.
func TestCorruptCompressedDownload(t *testing.T) {
	packed := compressed(t, "xz", strings.Repeat("x", 100000))
	packed[len(packed)/2] ^= 0xff
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(packed)))
		_, _ = w.Write(packed)
	}))
	defer srv.Close()
	f := New(Config{Uploader: &fakeUploader{}, Log: quiet(), Client: http.DefaultClient})
	job, _ := f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/os.img.xz"})
	if end := waitEnd(t, f, job.ID); end.State != StateFailed || !strings.Contains(end.Detail, "Delete it") {
		t.Errorf("corrupt job = %+v", end)
	}
	if _, err := f.Start(Request{Dataset: "tank/isos", URL: "https://example.org/a.txt.gz"}); !errors.Is(err, ErrBadRequest) {
		t.Errorf("a .txt.gz = %v, want ErrBadRequest", err)
	}
}

func TestSourceDropsSecrets(t *testing.T) {
	f := New(Config{Uploader: &fakeUploader{}, Log: quiet(), Client: http.DefaultClient})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	u := strings.Replace(srv.URL, "http://", "http://user:pass@", 1) + "/a.iso?sig=secret"
	job, err := f.Start(Request{Dataset: "tank/isos", URL: u})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(job.Source, "pass") || strings.Contains(job.Source, "secret") {
		t.Errorf("source = %q, has a secret", job.Source)
	}
	waitEnd(t, f, job.ID)
}

func TestDownloadWithHash(t *testing.T) {
	body := strings.Repeat("iso-bytes ", 1000)
	sum := sha256.Sum256([]byte(body))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	up := &fakeUploader{}
	f := New(Config{Uploader: up, Log: quiet(), Client: http.DefaultClient})

	job, err := f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/a.iso", SHA256: strings.ToUpper(hex.EncodeToString(sum[:]))})
	if err != nil {
		t.Fatal(err)
	}
	end := waitEnd(t, f, job.ID)
	if end.State != StateOK || end.Bytes != int64(len(body)) || end.Total != int64(len(body)) {
		t.Errorf("job = %+v", end)
	}
	if up.got["tank/isos/a.iso"] != body {
		t.Error("the uploader did not get the body")
	}

	bad := strings.Repeat("0", 64)
	job, _ = f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/b.iso", SHA256: bad})
	end = waitEnd(t, f, job.ID)
	if end.State != StateFailed || !strings.Contains(end.Detail, "SHA-256") || !strings.Contains(end.Detail, "Delete it") {
		t.Errorf("bad hash job = %+v", end)
	}
}

func TestShortBodyFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "short")
	}))
	defer srv.Close()
	f := New(Config{Uploader: &fakeUploader{}, Log: quiet(), Client: http.DefaultClient})
	job, _ := f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/a.iso"})
	if end := waitEnd(t, f, job.ID); end.State != StateFailed {
		t.Errorf("short body = %+v, want failed", end)
	}
}

func TestHTTPErrorFails(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	f := New(Config{Uploader: &fakeUploader{}, Log: quiet(), Client: http.DefaultClient})
	job, _ := f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/a.iso"})
	if end := waitEnd(t, f, job.ID); end.State != StateFailed || !strings.Contains(end.Detail, "404") {
		t.Errorf("404 = %+v", end)
	}
}

func TestBusyAndCancel(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = io.WriteString(w, "12345")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	up := &fakeUploader{started: make(chan struct{})}
	f := New(Config{Uploader: up, Log: quiet(), Client: http.DefaultClient})

	job, err := f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/a.iso"})
	if err != nil {
		t.Fatal(err)
	}
	<-up.started
	if _, err := f.Start(Request{Dataset: "tank/isos", URL: srv.URL + "/a.iso"}); !errors.Is(err, ErrBusy) {
		t.Errorf("same file again = %v, want ErrBusy", err)
	}
	if err := f.Cancel("nope"); !errors.Is(err, ErrUnknownJob) {
		t.Errorf("cancel unknown = %v", err)
	}
	if err := f.Cancel(job.ID); err != nil {
		t.Fatal(err)
	}
	if end := waitEnd(t, f, job.ID); end.State != StateCanceled {
		t.Errorf("canceled job = %+v", end)
	}
}

func TestRedirectLimit(t *testing.T) {
	c := guardedClient(true)
	via := make([]*http.Request, maxRedirects)
	req := httptest.NewRequest("GET", "https://example.org/a.iso", nil)
	if err := c.CheckRedirect(req, via); err == nil {
		t.Error("the redirect limit did not stop the request")
	}
	req = httptest.NewRequest("GET", "https://example.org/a.iso", nil)
	req.URL.Scheme = "ftp"
	if err := c.CheckRedirect(req, via[:1]); err == nil {
		t.Error("a redirect to ftp was allowed")
	}
}

func TestNameFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://example.org/a/b/debian%2012.iso": "debian 12.iso",
		"https://example.org/":                    "",
		"https://example.org":                     "",
		"https://example.org/x.qcow2?v=1":         "x.qcow2",
	} {
		if got := NameFromURL(in); got != want {
			t.Errorf("NameFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}
