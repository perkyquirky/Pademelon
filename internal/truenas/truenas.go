// Package truenas uses the websocket API of the TrueNAS middleware:
// JSON-RPC 2.0 over wss. TrueNAS removed the REST API, so this is the only
// supported API (documentation/architecture.md). This package gives typed methods
// for the calls. The jobs that change things are in internal/actions, as
// for every other write.
//
// Live tests against 25.10.5 found these shapes, and the tests keep them:
//
//   - params is ALWAYS an array, also for methods with no arguments. A nil
//     Go slice becomes null, and the server refuses that with -32600.
//   - auth.login_ex with mechanism "API_KEY_PLAIN" takes username and
//     api_key. It answers {"response_type": "SUCCESS"} and more fields.
//   - The server can send notifications that nobody asked for, at any
//     time. The read loop reads them and continues.
//   - A refused call returns -32001 with errno 13 (EACCES). The privilege
//     of the service account sets the scope. Thus the client shows the
//     error as the server wrote it.
//
// The connection design comes from a failure in live use. One reader
// goroutine does all reads while the connection lives. It answers control
// frames, because the server closes a session with no reader. It reads
// the notifications and sends each reply to the waiting call by id. A
// call timeout limits the wait for a reply, never the read. Thus a slow
// reply costs one call, not the connection.
package truenas

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"pademelon/internal/clocks"
	"pademelon/internal/model"
)

// apiPath is the websocket endpoint. The legacy /websocket path uses the
// pre-JSON-RPC protocol; /api/current is the current one.
const apiPath = "/api/current"

// Call returns ErrNotConnected when the background loop has no live
// connection. The middleware can be down, the NAS can be in a reboot, or
// Run did not start.
var ErrNotConnected = errors.New("middleware not connected")

// Config is what New needs. Zero-value durations fall back to the clocks
// constants, the same pattern the actions store uses.
type Config struct {
	// Host is the NAS address, "nas.local" or "nas.local:444". The
	// client uses a value with a scheme with no change. Tests use that
	// for plain ws:// fakes. Production always makes wss://.
	Host string

	// Username is the service account that owns the API key
	// (auth.login_ex wants the pair).
	Username string

	// APIKey is the service account's key. Never logged.
	APIKey string

	// CAFile is an optional CA bundle that checks the middleware's
	// certificate. Empty turns the check off. That is the documented
	// choice for a NAS with a self-signed cert
	// (documentation/truenas-service-account.md, "The certificate").
	CAFile string

	// Timeout, Keepalive, Backoff and RetryFloor override the clocks
	// constants when positive. Injectable so tests do not wait on real
	// seconds.
	Timeout    time.Duration
	Keepalive  time.Duration
	Backoff    time.Duration
	RetryFloor time.Duration

	Log *slog.Logger
}

// Status is the connection state for people: the status line and
// /api/truenas show it. Version stays after a disconnect, because the
// last known release is more useful than an empty field.
type Status struct {
	Connected bool      `json:"connected"`
	Version   string    `json:"version,omitempty"`
	Error     string    `json:"error,omitempty"`
	Since     time.Time `json:"since"`

	// Host is the configured NAS address reduced to the bare host a
	// desktop console client dials. The page builds its vnc:// links
	// from it; the middleware connection dials the full address, never
	// this form.
	Host string `json:"host,omitempty"`

	// Roles are the API key's roles from auth.me, read at each login.
	// FullAdmin is true when they include FULL_ADMIN. Pademelon works
	// only with such a key, so the web layer refuses requests until
	// FullAdmin is true. It stays true while the connection is down.
	// RolesKnown is false when Pademelon cannot read the roles.
	Roles      []string `json:"roles,omitempty"`
	FullAdmin  bool     `json:"fullAdmin"`
	RolesKnown bool     `json:"rolesKnown"`
}

// callResult is what the read loop hands a waiting call.
type callResult struct {
	data json.RawMessage
	err  error
}

// Client owns the one middleware connection. The background Run loop
// dials, logs in and keeps the connection alive. Call uses that
// connection. Only one writer at a time writes to the websocket. Only the
// read loop of the connection reads from it.
type Client struct {
	cfg Config
	log *slog.Logger
	tls *tls.Config

	connMu       sync.Mutex
	conn         *websocket.Conn
	readerCancel context.CancelFunc
	pending      map[int64]chan callResult
	nextID       int64

	writeMu sync.Mutex // one writer at a time on the socket

	// dead carries one signal per lost connection; Run waits on it.
	dead chan struct{}

	// wake stops a reconnect backoff, so the next dial starts now. It
	// has one slot and does not block. The loop drops a wake that comes
	// while the connection is good, and does not queue it.
	wake chan struct{}

	// linkHost is the configured host that a desktop client dials,
	// without the scheme, the middleware port and the path.
	linkHost string

	stateMu sync.RWMutex
	state   Status

	// onReady runs after each good login. See OnReady.
	onReady func()

	// defs is the last good answer of Definitions.
	defsMu     sync.Mutex
	defs       []model.VM
	defsFailed bool
}

// New checks the configuration that it can check without a dial. A
// CAFile that it cannot read is a configuration error. Pademelon must
// refuse to start, and not wait for the first connect. New does not
// dial; Run does that.
func New(cfg Config) (*Client, error) {
	if cfg.Host == "" {
		return nil, fmt.Errorf("middleware host is empty")
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}

	var tlsCfg *tls.Config
	if cfg.CAFile == "" {
		// The documented trade (truenas-service-account.md): the NAS
		// ships a self-signed certificate; credential verification still
		// happens, certificate identity does not.
		tlsCfg = &tls.Config{InsecureSkipVerify: true}
	} else {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("reading CA file: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("CA file %s contains no certificates", cfg.CAFile)
		}
		tlsCfg = &tls.Config{RootCAs: pool}
	}

	return &Client{
		cfg:      cfg,
		log:      cfg.Log,
		tls:      tlsCfg,
		pending:  map[int64]chan callResult{},
		dead:     make(chan struct{}, 1),
		wake:     make(chan struct{}, 1),
		linkHost: linkHost(cfg.Host),
	}, nil
}

// dialURL turns the configured host into the websocket address.
func dialURL(host string) string {
	if strings.Contains(host, "://") {
		return host // test seam: a full ws:// or wss:// URL
	}
	if !strings.Contains(host, ":") {
		host += ":443"
	}
	return "wss://" + host + apiPath
}

// linkHost makes the configured address into the host that a desktop
// console client dials. It removes the scheme and path of a test URL,
// and the middleware port of a "nas.local:444" form. The middleware port
// is not the console port. A vnc:// link with that port would send RFB
// to the JSON-RPC server.
func linkHost(host string) string {
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	if i := strings.Index(host, "/"); i >= 0 {
		host = host[:i]
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	return host
}

func (c *Client) timeout() time.Duration {
	if c.cfg.Timeout > 0 {
		return c.cfg.Timeout
	}
	return clocks.MiddlewareTimeout
}

// OnReady sets a function that runs after each good login. Set it before
// Run starts.
func (c *Client) OnReady(fn func()) { c.onReady = fn }

// Status is a snapshot of the connection state for readers.
func (c *Client) Status() Status {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.state
}

// Wake asks the Run loop to stop the reconnect backoff and dial now. A
// caller that needs the middleware now uses it, for example a snapshot
// fetch after a dropout. When the connection is good, Wake does nothing.
func (c *Client) Wake() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// setState records a change of state. It keeps Version after a failure,
// because during a NAS reboot the last known release is better than none.
func (c *Client) setState(connected bool, version, errMsg string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if version == "" {
		version = c.state.Version
	}
	c.state = Status{Connected: connected, Version: version, Error: errMsg, Since: time.Now(), Host: c.linkHost,
		Roles: c.state.Roles, FullAdmin: c.state.FullAdmin, RolesKnown: c.state.RolesKnown}
}

// setRoles records the key's roles from auth.me.
func (c *Client) setRoles(roles []string, known bool) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.state.Roles = roles
	c.state.RolesKnown = known
	c.state.FullAdmin = false
	for _, r := range roles {
		if r == "FULL_ADMIN" {
			c.state.FullAdmin = true
		}
	}
}

// parseRoles reads privilege.roles from an auth.me reply. The 25.10
// schema leaves privilege untyped. The roles arrive as a plain list or
// as a set, {"$set": [...]}; both are accepted.
func parseRoles(me json.RawMessage) ([]string, error) {
	var reply struct {
		Privilege struct {
			Roles json.RawMessage `json:"roles"`
		} `json:"privilege"`
	}
	if err := json.Unmarshal(me, &reply); err != nil {
		return nil, fmt.Errorf("decode auth.me: %w", err)
	}
	raw := reply.Privilege.Roles
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil && list != nil {
		return list, nil
	}
	var set struct {
		Set []string `json:"$set"`
	}
	if err := json.Unmarshal(raw, &set); err == nil && set.Set != nil {
		return set.Set, nil
	}
	return nil, fmt.Errorf("auth.me privilege.roles has an unknown shape: %.120s", raw)
}

// Run keeps the connection until ctx is done. It dials, logs in, sends
// keepalive pings, and connects again after a pause when the NAS is down
// or in a reboot. Run owns the life of the connection. Call borrows the
// connection, and the read loop owns its reads.
func (c *Client) Run(ctx context.Context) {
	keepalive := c.cfg.Keepalive
	if keepalive <= 0 {
		keepalive = clocks.MiddlewareKeepalive
	}
	backoff := c.cfg.Backoff
	if backoff <= 0 {
		backoff = clocks.MiddlewareReconnectBackoff
	}
	retryFloor := c.cfg.RetryFloor
	if retryFloor <= 0 {
		retryFloor = clocks.MiddlewareRetryFloor
	}

	ticker := time.NewTicker(keepalive)
	defer ticker.Stop()

	for {
		if err := c.ensureConnected(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			c.log.Warn("middleware connect failed; backing off",
				"host", c.cfg.Host, "retry_in", backoff, "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			case <-c.wake:
				// An on-demand caller wants the list now; dial
				// immediately instead of finishing the backoff.
				c.log.Info("middleware reconnect pulled forward by a wake")
			}
			continue
		}

		select {
		case <-ctx.Done():
			c.drop(errors.New("client shut down"))
			return
		case <-c.dead:
			// The read loop lost the connection. Close the dead
			// connection, so that nothing writes to it again. Then
			// connect again soon: a short outage must cost seconds,
			// not the full backoff. Keep the minimum pause, so that a
			// server that closes each connection at once cannot cause
			// a fast retry loop.
			c.drop(errors.New("connection lost"))
			c.log.Info("middleware connection lost; reconnecting")
			select {
			case <-ctx.Done():
				return
			case <-time.After(retryFloor):
			case <-c.wake:
				c.log.Info("middleware reconnect pulled forward by a wake")
			}
		case <-c.wake:
			// A wake during a healthy connection: nothing to do, the
			// next keepalive proves the socket on its own schedule.
		case <-ticker.C:
			pctx, cancel := context.WithTimeout(ctx, c.timeout())
			_, err := c.Call(pctx, "core.ping")
			cancel()
			if err != nil && ctx.Err() == nil {
				// Drop the connection only for a dead socket. A
				// timeout while the read loop is alive means a busy
				// server, not a dead socket. A drop then would stop
				// good calls that wait for replies. If the socket is
				// dead, the read loop reports it, and the dead channel
				// fires.
				if isDeadSocketErr(err) {
					c.log.Warn("middleware keepalive failed; reconnecting", "err", err)
					c.drop(err)
				} else {
					c.log.Warn("middleware keepalive timed out; retrying", "err", err)
				}
			}
		}
	}
}

// ensureConnected dials, logs in and sets the version. If that fails, it
// records the failure in the status, and the UI shows it.
func (c *Client) ensureConnected(ctx context.Context) error {
	c.connMu.Lock()
	if c.conn != nil {
		c.connMu.Unlock()
		return nil
	}
	c.connMu.Unlock()

	conn, err := c.dial(ctx)
	if err != nil {
		c.setState(false, "", err.Error())
		return err
	}

	// The read loop starts before the login, because it delivers
	// the reply of the login. Reads never have a deadline, because a
	// call timeout must not break the framing. Thus the loop uses a
	// context of the connection, which drop() cancels.
	rctx, cancel := context.WithCancel(ctx)
	c.connMu.Lock()
	c.readerCancel = cancel
	c.connMu.Unlock()
	go c.readLoop(rctx, conn)

	if err := c.login(ctx, conn); err != nil {
		c.drop(err)
		return err
	}

	c.connMu.Lock()
	c.conn = conn
	c.connMu.Unlock()
	c.log.Info("connected to TrueNAS middleware", "host", c.cfg.Host)

	// A stale loss signal from a previous connection must not delay the
	// new one.
	select {
	case <-c.dead:
	default:
	}

	// The version call is also the first proof that the session is
	// good. If it fails, the retry loop starts again.
	vctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	res, err := c.Call(vctx, "system.version")
	if err != nil {
		c.drop(err)
		return err
	}
	var version string
	_ = json.Unmarshal(res, &version)

	// Pademelon needs the roles of the key. If no answer comes, drop the
	// connection and try again. The roles of an earlier login stay until
	// a new answer comes. A refusal or an unknown shape is an answer: the
	// roles are then unknown.
	mctx, mcancel := context.WithTimeout(ctx, c.timeout())
	defer mcancel()
	var roles []string
	me, err := c.Call(mctx, "auth.me")
	var refused *rpcError
	switch {
	case err == nil:
		roles, err = parseRoles(me)
	case !errors.As(err, &refused):
		c.drop(err)
		return fmt.Errorf("auth.me: %w", err)
	}
	if err != nil {
		c.log.Warn("cannot read the roles of the API key; Pademelon stays locked", "err", err)
	}
	c.setRoles(roles, err == nil)
	c.setState(true, version, "")

	st := c.Status()
	c.log.Info("TrueNAS middleware ready", "version", version, "full_admin", st.FullAdmin)
	if st.RolesKnown && !st.FullAdmin {
		c.log.Warn("the API key does not have FULL_ADMIN; Pademelon stays locked. Since 2.0, it needs an administrator key, and TRUENAS_USER must name its account")
	}
	if c.onReady != nil {
		c.onReady()
	}
	return nil
}

// login authenticates one fresh connection: the key check happens here,
// the certificate check in dial.
func (c *Client) login(ctx context.Context, conn *websocket.Conn) error {
	lctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	res, err := c.request(lctx, conn, "auth.login_ex", map[string]any{
		"mechanism": "API_KEY_PLAIN",
		"username":  c.cfg.Username,
		"api_key":   c.cfg.APIKey,
	})
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	var auth struct {
		ResponseType string `json:"response_type"`
	}
	if err := json.Unmarshal(res, &auth); err != nil {
		return fmt.Errorf("login: decode result %.120s: %w", res, err)
	}
	if auth.ResponseType != "SUCCESS" {
		// TrueNAS refused the key, for example after a revocation. The
		// roles of an earlier login do not apply now.
		c.setRoles(nil, false)
		return fmt.Errorf("login: response_type %q", auth.ResponseType)
	}
	return nil
}

// drop closes the connection and records why. The read loop stops with
// the socket, and each call that waits for a reply gets the reason. drop
// does not try again; the loop of Run does that.
func (c *Client) drop(err error) {
	c.connMu.Lock()
	conn := c.conn
	c.conn = nil
	cancel := c.readerCancel
	c.readerCancel = nil
	c.failPendingLocked(err)
	c.connMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if conn != nil {
		conn.CloseNow()
	}
	c.setState(false, "", err.Error())
}

func (c *Client) dial(ctx context.Context) (*websocket.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()
	conn, _, err := websocket.Dial(dctx, dialURL(c.cfg.Host), &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &http.Transport{TLSClientConfig: c.tls}},
	})
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", c.cfg.Host, err)
	}
	// Reply bodies are small, but a snapshot query on a dataset with years
	// of auto-* snapshots is a few hundred KB; leave generous headroom.
	conn.SetReadLimit(8 << 20)
	return conn, nil
}

// Call sends one request on the maintained connection and waits for the
// matching reply. The timeout bounds the wait; the read loop continues
// regardless, so a slow reply costs one failed call and never the
// connection.
func (c *Client) Call(ctx context.Context, method string, params ...any) (json.RawMessage, error) {
	c.connMu.Lock()
	conn := c.conn
	c.connMu.Unlock()
	if conn == nil {
		return nil, ErrNotConnected
	}
	return c.request(ctx, conn, method, params...)
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	// The live server puts most failures in a data object. Its "reason"
	// is the part for people. The trace block is debug data and must not
	// go into a status line or into a log at info level.
	var d struct {
		Errname string `json:"errname"`
		Reason  string `json:"reason"`
	}
	if json.Unmarshal(e.Data, &d) == nil && d.Reason != "" {
		if d.Errname != "" && !strings.Contains(d.Reason, d.Errname) {
			return d.Errname + " " + d.Reason
		}
		return d.Reason
	}
	if len(e.Data) > 0 {
		return fmt.Sprintf("%d %s | %.200s", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("%d %s", e.Code, e.Message)
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

// request writes one request on the given connection and waits for the
// reply the read loop delivers. Pending calls are registered under the
// connection lock and dispatched by numeric id.
func (c *Client) request(ctx context.Context, conn *websocket.Conn, method string, params ...any) (res json.RawMessage, err error) {
	// One debug line for each call: the method, the time and the error.
	// The parameters are not in the line. auth.login_ex sends
	// the API key, and other calls can send a password.
	start := time.Now()
	defer func() {
		if err != nil {
			c.log.Debug("middleware call", "method", method,
				"took", time.Since(start).Round(time.Millisecond), "err", err)
			return
		}
		c.log.Debug("middleware call", "method", method,
			"took", time.Since(start).Round(time.Millisecond), "bytes", len(res))
	}()
	if params == nil {
		params = []any{} // nil marshals to null; the server demands an array
	}
	c.connMu.Lock()
	c.nextID++
	id := c.nextID
	wait := make(chan callResult, 1)
	c.pending[id] = wait
	c.connMu.Unlock()
	defer c.removePending(id)

	req, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})

	cctx, cancel := context.WithTimeout(ctx, c.timeout())
	defer cancel()

	c.writeMu.Lock()
	err = conn.Write(cctx, websocket.MessageText, req)
	c.writeMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("write %s: %w", method, err)
	}

	select {
	case r := <-wait:
		if r.err != nil {
			return nil, fmt.Errorf("%s: %w", method, r.err)
		}
		return r.data, nil
	case <-cctx.Done():
		return nil, fmt.Errorf("%s: %w", method, cctx.Err())
	}
}

// readLoop owns the reads of the connection until the context ends or
// the socket dies. It answers control frames, because the server closes
// a session that never reads. It reads the notifications and sends each
// reply to the waiting call by id.
func (c *Client) readLoop(ctx context.Context, conn *websocket.Conn) {
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			c.failPending(fmt.Errorf("connection lost: %w", err))
			select {
			case c.dead <- struct{}{}:
			default:
			}
			return
		}
		var r rpcResponse
		if json.Unmarshal(data, &r) != nil {
			c.log.Debug("middleware sent undecodable message", "payload", string(data))
			continue
		}
		if len(r.ID) == 0 {
			c.log.Debug("middleware notification", "payload", string(data))
			continue
		}
		var id int64
		if json.Unmarshal(r.ID, &id) != nil {
			c.log.Debug("middleware reply with unreadable id", "payload", string(data))
			continue
		}
		c.connMu.Lock()
		wait, ok := c.pending[id]
		if ok {
			delete(c.pending, id)
		}
		c.connMu.Unlock()
		if !ok {
			// A reply for a call that timed out. The connection is
			// good; the caller stopped its wait.
			c.log.Debug("late middleware reply, no caller waiting", "id", id)
			continue
		}
		if r.Error != nil {
			wait <- callResult{err: r.Error}
		} else {
			wait <- callResult{data: r.Result}
		}
	}
}

// removePending forgets a call whose caller stopped waiting (timeout,
// cancelled context). The read loop skips its late reply when it arrives.
func (c *Client) removePending(id int64) {
	c.connMu.Lock()
	delete(c.pending, id)
	c.connMu.Unlock()
}

// failPending gives every waiting call the reason of the connection.
// The client calls it when the read loop dies or the connection drops.
func (c *Client) failPending(err error) {
	c.connMu.Lock()
	c.failPendingLocked(err)
	c.connMu.Unlock()
}

func (c *Client) failPendingLocked(err error) {
	for id, wait := range c.pending {
		delete(c.pending, id)
		wait <- callResult{err: err}
	}
}

// Snapshot is one zvol snapshot as the middleware reports it. It has only
// the fields that the dashboard shows. Created is in epoch seconds. Used is
// the copy-on-write difference, which is usually small. Referenced is the
// size after a restore of the snapshot.
type Snapshot struct {
	ID         string
	Dataset    string
	Name       string // the snapshot name alone, e.g. pademelon-alpine_test-2026-09-07_13-08
	Created    int64
	Used       uint64
	Referenced uint64
}

// zfsProp is the shape of one ZFS property in a snapshot query reply.
// The value humans read lives in rawvalue; parsed carries typed variants
// the dashboard does not need.
type zfsProp struct {
	Rawvalue string `json:"rawvalue"`
}

// Snapshots lists the snapshots of one dataset with a filter on the
// server. It makes one call for each dataset, never one query for the
// whole pool.
func (c *Client) Snapshots(ctx context.Context, dataset string) ([]Snapshot, error) {
	res, err := c.Call(ctx, "pool.snapshot.query", [][]any{{"dataset", "=", dataset}}, snapshotListOptions)
	if err != nil {
		return nil, err
	}
	var items []struct {
		ID           string             `json:"id"`
		Dataset      string             `json:"dataset"`
		SnapshotName string             `json:"snapshot_name"`
		Properties   map[string]zfsProp `json:"properties"`
	}
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode snapshot query for %s: %w", dataset, err)
	}
	out := make([]Snapshot, 0, len(items))
	for _, it := range items {
		s := Snapshot{ID: it.ID, Dataset: it.Dataset, Name: it.SnapshotName}
		// ZFS gives the creation time as a string of epoch seconds, and
		// the space as a byte count. Both are in rawvalue. If a property
		// is missing, zero is correct for both.
		if p, ok := it.Properties["creation"]; ok {
			s.Created, _ = strconv.ParseInt(p.Rawvalue, 10, 64)
		}
		if p, ok := it.Properties["used"]; ok {
			s.Used, _ = strconv.ParseUint(p.Rawvalue, 10, 64)
		}
		if p, ok := it.Properties["referenced"]; ok {
			s.Referenced, _ = strconv.ParseUint(p.Rawvalue, 10, 64)
		}
		out = append(out, s)
	}
	return out, nil
}

// snapshotListOptions are the query options for Snapshots. TrueNAS 27
// sends no ZFS property unless the query asks for it. 25.10 sends all
// properties by default, and this list makes its reply smaller.
var snapshotListOptions = map[string]any{
	"extra": map[string]any{
		"properties": []string{"creation", "used", "referenced"},
	},
}

// Datasets lists the pool datasets that the settings dialog offers for
// ISO storage and new zvols. It queries all datasets with no filter, and
// drops the rows that TrueNAS manages, so they never reach the page.
// A saved setting with ".system" or ".ix-virt" would cause a middleware
// refusal later, in the wizard. It drops zvols for the same reason: a
// zvol is a disk, not a place for files.
//
// The first query asks only for the name and the type. Without these
// options, the middleware reads every ZFS property of every dataset. On a
// large pool, that read takes many seconds and can hit the middleware
// timeout. If the middleware does not accept the short query, a second
// query without options follows (see TestDatasetsFallBack).
func (c *Client) Datasets(ctx context.Context) ([]string, error) {
	items, err := c.datasetRows(ctx, [][]any{}, datasetListOptions)
	// The short query is a speed-up. If the middleware refuses its
	// options, or gives rows without a type, the plain query gives the
	// full rows. A connection error or a timeout is not a refusal: it goes
	// to the caller, and a second slow query does not follow it.
	var refused *rpcError
	if errors.As(err, &refused) || (err == nil && untypedRows(items)) {
		items, err = c.datasetRows(ctx)
	}
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		if it.Type != "FILESYSTEM" || isManagedDataset(it.Name) {
			continue
		}
		out = append(out, it.Name)
	}
	return out, nil
}

// datasetRow is the part of a pool.dataset.query row that Datasets uses.
type datasetRow struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// datasetRows runs pool.dataset.query with params and decodes the rows.
func (c *Client) datasetRows(ctx context.Context, params ...any) ([]datasetRow, error) {
	res, err := c.Call(ctx, "pool.dataset.query", params...)
	if err != nil {
		return nil, err
	}
	var items []datasetRow
	if err := json.Unmarshal(res, &items); err != nil {
		return nil, fmt.Errorf("decode dataset query: %w", err)
	}
	return items, nil
}

// untypedRows tells if the rows have no type at all. Then the middleware
// did not apply the select option as expected, and the filter on the
// type would drop every row.
func untypedRows(items []datasetRow) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if it.Type != "" {
			return false
		}
	}
	return true
}

// datasetListOptions are the query options for Datasets. "select" keeps
// only the two fields that Datasets decodes. "extra" stops the read of
// ZFS properties and user properties, which are the slow part.
var datasetListOptions = map[string]any{
	"select": []string{"name", "type"},
	"extra": map[string]any{
		"flat":            true,
		"properties":      []string{},
		"user_properties": false,
	},
}

// isManagedDataset tells if a dataset name has a part that starts with a
// dot. These are the middleware's own datasets (".system", ".ix-virt"),
// and the middleware does not let a caller write into them.
func isManagedDataset(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// CreateSnapshot takes one snapshot on one dataset. The middleware call is
// fast, because of copy-on-write. The caller controls the sequence. This
// method knows nothing about the guest freeze, on purpose. The returned id
// is the full "dataset@name" name.
func (c *Client) CreateSnapshot(ctx context.Context, dataset, name string) (string, error) {
	res, err := c.Call(ctx, "pool.snapshot.create", map[string]any{
		"dataset": dataset,
		"name":    name,
	})
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return "", fmt.Errorf("decode create result: %w (%.120s)", err, res)
	}
	if r.ID == "" {
		return "", fmt.Errorf("create succeeded but the middleware sent no snapshot id")
	}
	return r.ID, nil
}

// RollbackSnapshot rolls one dataset back to one snapshot. When recursive
// is true, the middleware also destroys all newer snapshots. The caller
// sets that flag to accept this. It is never a silent default.
func (c *Client) RollbackSnapshot(ctx context.Context, dataset, name string, recursive bool) error {
	opts := map[string]any{}
	if recursive {
		opts["recursive"] = true
	}
	_, err := c.Call(ctx, "pool.snapshot.rollback", dataset+"@"+name, opts)
	if err != nil {
		return fmt.Errorf("rollback %s@%s: %w", dataset, name, err)
	}
	return nil
}

// DeleteSnapshot removes one snapshot. A snapshot that does not exist is
// not an error. The bool tells if this call deleted a snapshot. False
// with a nil error means that the snapshot did not exist.
func (c *Client) DeleteSnapshot(ctx context.Context, dataset, name string) (bool, error) {
	id := dataset + "@" + name
	_, err := c.Call(ctx, "pool.snapshot.delete", id)
	if err == nil {
		return true, nil
	}
	if isNotFoundErr(err) {
		return false, nil
	}
	return false, fmt.Errorf("delete %s: %w", id, err)
}

// isNotFoundErr recognises the middleware's "no such snapshot" answer:
// a -32602 carrying InstanceNotFound and reason "[ENOENT] ... not found"
// (captured in the live tests and checked in the error-shape tests).
func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "ENOENT") || strings.Contains(msg, "not found")
}

// isDeadSocketErr separates "the socket is gone" from "the server is
// slow". Only the first drops the connection; a timeout with the read
// loop still alive gets a retry, not a drop.
func isDeadSocketErr(err error) bool {
	if errors.Is(err, ErrNotConnected) {
		return true
	}
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "use of closed network connection") ||
		strings.Contains(msg, "connection lost") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset by peer")
}

// DatasetFromDiskSource changes a domain XML disk source to the
// middleware's dataset name: "/dev/zvol/pool/vms/x" → "pool/vms/x".
// ok is false for a source that is not a zvol. A file disk, an ISO or a
// qcow2 image has no zvol to snapshot. A dataset name for it would not
// exist on the middleware.
func DatasetFromDiskSource(source string) (string, bool) {
	const prefix = "/dev/zvol/"
	if !strings.HasPrefix(source, prefix) {
		return "", false
	}
	ds := strings.TrimPrefix(source, prefix)
	if ds == "" {
		return "", false
	}
	return ds, true
}
