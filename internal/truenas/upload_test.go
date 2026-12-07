package truenas

import (
	"context"
	"strings"
	"testing"
)

// namedFile is one file the fake /_upload endpoint received.
type namedFile struct {
	name string
	body string
}

func TestUploadISOStreamsAndWaits(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()

	err := c.UploadISO(context.Background(), "tank/isos", "a.ISO", 0, strings.NewReader("iso-bytes"))
	if err != nil {
		t.Fatalf("UploadISO: %v", err)
	}
	if !strings.Contains(f.uploadData, "filesystem.put") ||
		!strings.Contains(f.uploadData, "/mnt/tank/isos/a.ISO") ||
		!strings.Contains(f.uploadData, `"append":false`) {
		t.Errorf("upload data field = %q, want filesystem.put with the path and append false", f.uploadData)
	}
	if !strings.HasPrefix(f.uploadAuth, "Bearer ") {
		t.Errorf("upload auth = %q, want a bearer key", f.uploadAuth)
	}
	if len(f.uploadFiles) != 1 || f.uploadFiles[0].name != "a.ISO" || f.uploadFiles[0].body != "iso-bytes" {
		t.Errorf("uploaded files = %+v, want a.ISO with the streamed bytes", f.uploadFiles)
	}
}

func TestUploadISORejectsBadTargets(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	ctx := context.Background()

	for _, bad := range []struct{ ds, name string }{
		{"tank/../x", "a.iso"}, {"", "a.iso"}, {"tank/isos", "notafile"},
		{"tank/isos", "sub/a.iso"}, {"tank/isos", ".hidden.iso"},
	} {
		if err := c.UploadISO(ctx, bad.ds, bad.name, 0, strings.NewReader("x")); err == nil {
			t.Errorf("UploadISO(%q, %q) accepted a bad target", bad.ds, bad.name)
		}
	}
	// Nothing reached the endpoint for a refused target.
	if len(f.uploadFiles) != 0 {
		t.Errorf("a refused upload still streamed %d files", len(f.uploadFiles))
	}
}

func TestUploadISOReportsJobFailure(t *testing.T) {
	f := newFake(t, false)
	f.jobRows = []map[string]any{{"id": 7, "state": "FAILED", "error": "dataset is read-only"}}
	c, cancel := connectFake(t, f)
	defer cancel()

	err := c.UploadISO(context.Background(), "tank/isos", "a.iso", 0, strings.NewReader("iso-bytes"))
	if err == nil {
		t.Fatal("UploadISO with a failing filesystem job returned nil")
	}
	if !strings.Contains(err.Error(), "dataset is read-only") {
		t.Errorf("error %q should carry the middleware's reason", err)
	}
}
