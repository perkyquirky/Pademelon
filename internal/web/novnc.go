// novnc.go embeds the vendored noVNC client and serves the console page.
// noVNC is MPL-2.0. The LICENSE.txt and PROVENANCE files of the tree give
// the terms and the exact source. This is the one change to the "one
// embedded page" rule, approved with the noVNC integration. index.html
// stays the dashboard, and console.html is the second tab that a browser
// opens. The novnc/ tree is upstream code with no changes. Never edit it.
// Replace all of it with a newer release.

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

// handleConsole serves the console page. It does not use the theme
// system, on purpose. The tab shows one canvas and a status line. The
// palettes of the dashboard would give it no advantage.
func (s *Server) handleConsole(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Vary", "Cookie, Accept-Language")
	_, _ = w.Write(localize(consoleHTML, requestLanguage(r)))
}
