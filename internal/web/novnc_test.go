package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"sort"
	"strings"
	"testing"

	"pademelon/internal/model"
)

// TestVendoredNovncIsComplete checks the vendor copy. rfb.js and the pako
// inflate library must both be there. If not, the console tab loads a
// client that cannot connect.
func TestVendoredNovncIsComplete(t *testing.T) {
	for _, want := range []string{
		"core/rfb.js", "vendor/pako/lib/zlib/inflate.js",
		"vendor/pako/LICENSE", "LICENSE.txt", "PROVENANCE",
	} {
		if _, err := fs.Stat(novncSub, want); err != nil {
			t.Errorf("vendored noVNC tree missing %s: %v", want, err)
		}
	}
}

// TestConsolePagePins keeps the console tab connected to the routes
// that exist: the noVNC import, the display fetch, and the websocket
// composition.
func TestConsolePagePins(t *testing.T) {
	page := string(consoleHTML)
	for _, want := range []string{
		`import RFB from "/novnc/core/rfb.js"`,
		"/api/vm/${encodeURIComponent(name)}/display",
		`location.host + "/api/vm/" + encodeURIComponent(name) + "/vnc"`,
		`id="status"`,
		// The paste panel uses the vendored keysym table and the noVNC
		// key API.
		`import keysyms from "/novnc/core/input/keysymdef.js"`,
		"rfb.sendKey(",
		`id="paste-open"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("console.html missing %q", want)
		}
	}
}

// TestConsoleAndNovncRoutes serves both: the page and the vendored
// client it imports.
func TestConsoleAndNovncRoutes(t *testing.T) {
	s := New(Config{Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme})

	code, _, body := doGetBody(s, "/console", nil)
	if code != http.StatusOK || !strings.Contains(body, "<!doctype html>") {
		t.Errorf("console route = %d, want 200 with the page", code)
	}

	code, res, body := doGetBody(s, "/novnc/core/rfb.js", nil)
	if code != http.StatusOK {
		t.Fatalf("rfb.js route = %d, want 200", code)
	}
	if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Errorf("rfb.js content type = %q, want javascript", ct)
	}
	if !strings.Contains(body, "noVNC: HTML5 VNC client") {
		t.Error("rfb.js body does not look like the vendored client")
	}
}

// TestVendoredNovncMatchesProvenance calculates the hash of the vendored
// tree again, and compares it with the hash in PROVENANCE. The tree is
// upstream code with no changes. An edited or lost file must fail the
// build; if not, "no changes" is only a hope. The method is the same as
// in scripts/update-novnc.sh. Take every file except PROVENANCE, sorted
// by path. Make one sha256sum line for each file. Then hash the whole
// list again.
func TestVendoredNovncMatchesProvenance(t *testing.T) {
	provenance, err := fs.ReadFile(novncSub, "PROVENANCE")
	if err != nil {
		t.Fatalf("reading PROVENANCE: %v", err)
	}
	pinned := ""
	for _, line := range strings.Split(string(provenance), "\n") {
		if v, ok := strings.CutPrefix(line, "tree-sha256: "); ok {
			pinned = strings.TrimSpace(v)
		}
	}
	if pinned == "" {
		t.Fatal("PROVENANCE records no tree-sha256")
	}

	names := []string{}
	err = fs.WalkDir(novncSub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || path == "PROVENANCE" {
			return nil
		}
		names = append(names, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walking the vendored tree: %v", err)
	}
	sort.Strings(names)

	h := sha256.New()
	for _, name := range names {
		body, err := fs.ReadFile(novncSub, name)
		if err != nil {
			t.Fatalf("reading %s: %v", name, err)
		}
		sum := sha256.Sum256(body)
		fmt.Fprintf(h, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != pinned {
		t.Errorf("vendored tree hash = %s, PROVENANCE pins %s — a file was edited or lost; re-vendor with scripts/update-novnc.sh", got, pinned)
	}
}
