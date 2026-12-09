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

func TestUploadImageStreamsAndWaits(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()

	err := c.UploadImage(context.Background(), "tank/isos", "a.ISO", 0, strings.NewReader("iso-bytes"))
	if err != nil {
		t.Fatalf("UploadImage: %v", err)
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

func TestUploadImageRejectsBadTargets(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	ctx := context.Background()

	for _, bad := range []struct{ ds, name string }{
		{"tank/../x", "a.iso"}, {"", "a.iso"}, {"tank/isos", "notafile"},
		{"tank/isos", "sub/a.iso"}, {"tank/isos", ".hidden.iso"},
	} {
		if err := c.UploadImage(ctx, bad.ds, bad.name, 0, strings.NewReader("x")); err == nil {
			t.Errorf("UploadImage(%q, %q) accepted a bad target", bad.ds, bad.name)
		}
	}
	// Nothing reached the endpoint for a refused target.
	if len(f.uploadFiles) != 0 {
		t.Errorf("a refused upload still streamed %d files", len(f.uploadFiles))
	}
}

func TestUploadImageReportsJobFailure(t *testing.T) {
	f := newFake(t, false)
	f.jobRows = []map[string]any{{"id": 7, "state": "FAILED", "error": "dataset is read-only"}}
	c, cancel := connectFake(t, f)
	defer cancel()

	err := c.UploadImage(context.Background(), "tank/isos", "a.iso", 0, strings.NewReader("iso-bytes"))
	if err == nil {
		t.Fatal("UploadImage with a failing filesystem job returned nil")
	}
	if !strings.Contains(err.Error(), "dataset is read-only") {
		t.Errorf("error %q should carry the middleware's reason", err)
	}
}

func TestValidImageName(t *testing.T) {
	for _, ok := range []string{"a.iso", "Debian 12.ISO", "disk.qcow2", "w.vhdx", "x.vmdk", "y.raw", "z.img", "v.vdi"} {
		if err := ValidImageName(ok); err != nil {
			t.Errorf("ValidImageName(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".iso", ".hidden.iso", "a/b.iso", `a\b.iso`, "a.exe", "a.iso.txt", "a\x00.iso", "a\n.iso", strings.Repeat("a", 252) + ".iso"} {
		if err := ValidImageName(bad); err == nil {
			t.Errorf("ValidImageName(%q) accepted a bad name", bad)
		}
	}
}
