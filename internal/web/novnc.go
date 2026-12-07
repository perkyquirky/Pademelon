// novnc.go embeds the vendored noVNC client (MPL-2.0 — the tree's
// LICENSE.txt and PROVENANCE note carry the terms and the exact source)
// and serves the standalone console page. This is the one deliberate
// widening of the "one embedded page" contract, approved with the noVNC
// integration: index.html stays the dashboard, console.html is the
// second tab a browser opens, and the novnc/ tree is upstream code kept
// verbatim — never edited in place, only replaced wholesale with a
// newer release.

package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:novnc
var novncFS embed.FS

// novncSub is the vendored tree with its own directory name
// stripped, so /novnc/core/rfb.js maps straight onto core/rfb.js.
// The Sub cannot fail on a name the embed directive guarantees;
// a panic here is a broken build, not a runtime condition.
var novncSub = func() fs.FS {
	sub, err := fs.Sub(novncFS, "novnc")
	if err != nil {
		panic("embed of the novnc tree is broken: " + err.Error())
	}
	return sub
}()

//go:embed console.html
var consoleHTML []byte

// handleConsole serves the console page. It is deliberately outside
// the theme system: the tab renders one canvas and a status line, and
// coupling a standalone page to the dashboard's palettes would buy
// nothing.
func (s *Server) handleConsole(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(consoleHTML)
}
