// vncproxy.go carries the browser console. TrueNAS 25.10 runs a web
// display (websockify) only for SPICE devices, and refuses web access on
// a VNC device. noVNC needs a websocket that carries the raw VNC stream.
// Thus Pademelon gives that websocket itself. The route accepts a
// websocket on its own origin, and copies the bytes to the VNC port of
// the VM over TCP. The target always comes from the poller's cache,
// never from the request, so the route is not an open proxy.

package web

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/coder/websocket"
)

const (
	// maxVNCSessions caps the open console proxies. A console is a
	// long-lived stream, and a dashboard needs only a few at a time.
	maxVNCSessions = 8
	// vncDialTimeout bounds the TCP connect to the VNC port.
	vncDialTimeout = 5 * time.Second
	// vncCopyBuffer is the buffer for the copy from the VNC port to the
	// browser. One read becomes one websocket frame. A large buffer
	// sends a large screen update in fewer frames.
	vncCopyBuffer = 256 << 10
)

// vncTarget finds the host:port of a VM's VNC console. It returns an
// HTTP status and a reason when the VM has no usable VNC console.
func (s *Server) vncTarget(name string) (string, int, string) {
	for _, vm := range s.cache.Get().VMs {
		if vm.Domain != name {
			continue
		}
		d := vm.Display
		if d == nil || d.Protocol != "vnc" {
			return "", http.StatusConflict, "this VM has no VNC display"
		}
		port, err := strconv.Atoi(d.Port)
		if err != nil || port <= 0 {
			return "", http.StatusConflict, "this VM's VNC port is not fixed; set a port on its display device"
		}
		host := ""
		if s.truenas != nil {
			host = s.truenas.Status().Host
		}
		// Without a middleware host, the XML listen address is the next
		// best answer. 0.0.0.0 is a bind address, not a place to dial.
		if host == "" && d.Listen != "" && d.Listen != "0.0.0.0" && d.Listen != "::" {
			host = d.Listen
		}
		if host == "" {
			return "", http.StatusServiceUnavailable, "no host to reach the VNC port; set -truenas-host"
		}
		return net.JoinHostPort(host, strconv.Itoa(port)), 0, ""
	}
	return "", http.StatusNotFound, "no such VM"
}

// handleVNCProxy upgrades to a websocket and copies bytes between it
// and the VM's VNC port until one side closes.
func (s *Server) handleVNCProxy(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	target, code, why := s.vncTarget(name)
	if code != 0 {
		http.Error(w, why, code)
		return
	}
	if n := s.vncSessions.Add(1); n > maxVNCSessions {
		s.vncSessions.Add(-1)
		http.Error(w, "too many open consoles", http.StatusServiceUnavailable)
		return
	}
	defer s.vncSessions.Add(-1)

	// Dial before the upgrade, so a closed port answers with an HTTP
	// error the page can show, not a bare websocket close.
	dialer := net.Dialer{Timeout: vncDialTimeout}
	tcp, err := dialer.DialContext(r.Context(), "tcp", target)
	if err != nil {
		s.log.Warn("vnc proxy: dial failed", "domain", name, "target", target, "err", err)
		http.Error(w, "can't reach the VNC port at "+target, http.StatusBadGateway)
		return
	}
	defer tcp.Close()

	// The default origin check stays on: only pages on this origin may
	// open a console. noVNC offers the "binary" subprotocol.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}})
	if err != nil {
		s.log.Warn("vnc proxy: upgrade failed", "domain", name, "err", err)
		return
	}
	defer ws.CloseNow()
	// A VNC frame can be large; the library default of 32 KiB is too small.
	ws.SetReadLimit(16 << 20)

	ip := remoteIP(r)
	start := time.Now()
	var out, in int64
	s.log.Info("vnc proxy: open", "domain", name, "target", target, "remote", ip)
	// The byte counts show if a stream stopped (few bytes out) or ended.
	// The copies are done when this runs, so the counts need no lock.
	defer func() {
		s.log.Info("vnc proxy: closed", "domain", name, "remote", ip,
			"bytes_out", out, "bytes_in", in,
			"duration", time.Since(start).Round(time.Second))
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	done := make(chan struct{}, 2)
	go func() {
		// The wrapper hides TCPConn.WriteTo. If not, io.CopyBuffer
		// calls it, and it copies with its own 32 KiB buffer.
		out, _ = io.CopyBuffer(conn, struct{ io.Reader }{tcp}, make([]byte, vncCopyBuffer))
		done <- struct{}{}
	}()
	go func() { in, _ = io.Copy(tcp, conn); done <- struct{}{} }()
	// When one direction ends, close both sides so the other copy ends too.
	<-done
	cancel()
	_ = tcp.Close()
	if err := ws.Close(websocket.StatusNormalClosure, ""); err != nil && !errors.Is(err, net.ErrClosed) {
		ws.CloseNow()
	}
	<-done
}
