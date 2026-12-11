package web

// auth.go is the static-token layer from IDEAS-EXPLORED.md §5. There is
// one shared secret, and crypto/subtle compares it on every request. There
// are no sessions, no accounts and no database. In the browser, the login
// form sends the token one time as an Authorization: Bearer header. The
// server answers with a session cookie. After that, the browser sends the
// cookie with every fetch.
//
// The value of the cookie is the token. That is on purpose. The design
// keeps no state, so a restart never logs anybody out. To revoke all
// sessions, change the token: every cookie stops working at once.
// HttpOnly keeps the value away from page JavaScript. SameSite Lax keeps
// it off cross-site requests, so the cookie does not open a CSRF hole.

import (
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"pademelon/internal/clocks"
)

// sessionCookieName is the cookie that holds the token in the browser. The
// server sets it on the first good request with a Bearer header, and
// never refreshes it. Its MaxAge starts at login.
const sessionCookieName = "pademelon_session"

// authState holds the private-tier gate. token == "" means auth is off and
// requireToken is never registered; the default path stays exactly the
// pre-auth server.
type authState struct {
	token string

	mu       sync.Mutex
	failures map[string]*authFailure // keyed by remote IP
}

// authFailure tracks consecutive failed attempts from one source. The count
// drives exponential backoff; resetAt is what pruning uses to forget
// sources that stopped trying.
type authFailure struct {
	count       int
	resetAt     time.Time
	blockedDown time.Time // failed attempts wait until this before the 401 goes out
}

// backoffFor is the delay after count consecutive failures: base, 2×, 4×
// and so on capped at AuthBackoffMax. Pure so the sequence is testable
// without sleeping.
func backoffFor(count int) time.Duration {
	d := clocks.AuthBackoffBase << min(count-1, 10)
	if d > clocks.AuthBackoffMax {
		d = clocks.AuthBackoffMax
	}
	return d
}

// throttleFailed records a failed attempt from ip. The caller then waits
// before it sends the 401. The delay increases: base, 2×, 4× and so on, to
// AuthBackoffMax. A success clears the counter (clearFailures), so one
// wrong attempt never makes a person wait for minutes. The pass removes
// old entries, so the map cannot grow without a limit.
func (a *authState) throttleFailed(ip string, now time.Time) time.Duration {
	a.mu.Lock()
	for key, f := range a.failures {
		if now.After(f.resetAt) {
			delete(a.failures, key)
		}
	}
	f := a.failures[ip]
	if f == nil {
		f = &authFailure{}
		a.failures[ip] = f
	}
	f.count++
	f.resetAt = now.Add(time.Hour)
	d := backoffFor(f.count)
	f.blockedDown = now.Add(d)
	a.mu.Unlock()

	time.Sleep(d)
	return d
}

// clearFailures forgets a source after a success.
func (a *authState) clearFailures(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.failures, ip)
}

// tokenEqual compares candidate against the configured token in constant
// time. Empty-token servers never call this.
func (a *authState) tokenEqual(candidate string) bool {
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(a.token)) == 1
}

// bearerToken extracts the value of an "Authorization: Bearer <token>"
// header, or "" if the header is absent or malformed.
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const scheme = "Bearer "
	if len(h) <= len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return ""
	}
	return strings.TrimSpace(h[len(scheme):])
}

// validBearer reports whether the request presented the correct token in
// the Authorization header.
func (s *Server) validBearer(r *http.Request) bool {
	t := bearerToken(r)
	return t != "" && s.auth.tokenEqual(t)
}

// validCookie reports whether the request carried the session cookie with
// the correct value. A token rotation invalidates every issued cookie
// immediately, because this compares against the current token.
func (s *Server) validCookie(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	return c.Value != "" && s.auth.tokenEqual(c.Value)
}

// sessionCookie makes the Set-Cookie for a good Bearer login. It sets
// Secure only when the request came over TLS. On plain HTTP, Secure would
// stop the browser from keeping the cookie.
func (s *Server) sessionCookie(r *http.Request) *http.Cookie {
	c := &http.Cookie{
		Name:     sessionCookieName,
		Value:    s.auth.token,
		Path:     "/",
		MaxAge:   int(clocks.SessionCookieMaxAge / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
	if r.TLS != nil {
		c.Secure = true
	}
	return c
}

// requireToken is the guard of the private tier. A request with a good
// cookie or Bearer header passes. A Bearer request also gets the cookie.
// Thus the login form turns one header into a browser session that stays.
// The guard delays and refuses all other requests.
func (s *Server) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookieOK := s.validCookie(r)
		bearerOK := s.validBearer(r)

		if bearerOK {
			if !cookieOK {
				http.SetCookie(w, s.sessionCookie(r))
				// A new login, not a request with a cookie. Requests
				// with a cookie are not logged, because the page fetches
				// every 1.5s and would fill the logs.
				s.log.Info("auth: login succeeded, session cookie issued", "remote", remoteIP(r))
			}
			s.auth.clearFailures(remoteIP(r))
			next.ServeHTTP(w, r)
			return
		}
		if cookieOK {
			next.ServeHTTP(w, r)
			return
		}

		ip := remoteIP(r)
		delay := s.auth.throttleFailed(ip, time.Now())
		s.log.Warn("failed auth attempt", "remote", ip, "path", r.URL.Path, "backoff", delay.Round(time.Millisecond))
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

// handleCapabilities tells the page what this instance offers, so the UI
// and the server can never disagree (IDEAS-EXPLORED.md §6.2). It is
// public on purpose: the page needs it before it can know whether to
// show the login button at all.
func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	tier, tierNote := s.tier()
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"actions":      s.actions != nil,
		"authRequired": s.auth.token != "",
		"exec":         false, // permanently false for now; see §4
		"truenas":      s.truenas != nil,
		"tier":         tier,
		"tierNote":     tierNote,
		// How often an open panel refetches its snapshot list, in ms.
		// 0 means the timer is off: panels fetch on open and on the
		// refresh button only.
		"snapshotAutoRefreshMs": s.snapRF.Milliseconds(),
		// guest is true when the password and SSH key routes exist.
		// They answer only at tier 3.
		"guest": s.guest != nil && s.auth.token != "",
		// trimSchedule describes the global trim schedule. Empty means
		// that the schedule is off.
		"trimSchedule": s.trimText(),
		// trimScheduleFields holds the same schedule as fields, or null.
		"trimScheduleFields": s.trimSchedule(),
		// imageDownload is true when the download routes exist. They
		// answer only at tier 3.
		"imageDownload": s.images != nil && s.auth.token != "",
	})
}

// handleAuthCheck is the route that the login form fetches. The read tier
// is public, so the form needs a route that always needs the token. Without
// it, the form could not check the token. requireToken checks the request
// before this handler runs.
func (s *Server) handleAuthCheck(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("{\"authenticated\":true}\n"))
}

// clearSessionCookie makes the Set-Cookie that deletes the session cookie
// in the browser: the same attributes, Max-Age 0 and an empty value. The
// server keeps no session state, so a logout only clears the browser. The
// token does not change, and a stolen token still works. To revoke it,
// change the token.
func (s *Server) clearSessionCookie(r *http.Request) *http.Cookie {
	c := s.sessionCookie(r)
	c.Value = ""
	c.MaxAge = -1 // delete now
	return c
}

// handleAuthLogout clears the session cookie and so logs the browser out.
// It is a GET, to keep the GET-only rule of the read tier. A cross-site
// navigation can at worst log the browser out, and SameSite=Lax needs a
// real navigation for that. That is a nuisance, not a security risk.
func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, s.clearSessionCookie(r))
	s.log.Info("auth: logged out", "remote", remoteIP(r))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte("{\"loggedOut\":true}\n"))
}

// remoteIP is the key for the backoff. Behind a reverse proxy, every
// request has the address of the proxy. The throttle then covers all
// clients together. That is coarse, but correct for a home lab.
func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
