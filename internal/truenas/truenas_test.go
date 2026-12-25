package truenas

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeMiddleware is a TrueNAS middleware in the test process. It has the
// JSON-RPC that the client tests need, and switches for the failures that
// the live tests found.
type fakeMiddleware struct {
	srv *httptest.Server
	url string // what a client dials

	mu              sync.Mutex
	accepted        int              // websocket connections taken
	versionReplies  int              // system.version answers so far
	logins          []map[string]any // captured login params
	paramViolations []string         // requests whose params was not an array

	snapshots   map[string][]Snapshot // dataset -> canned list for pool.snapshot.query
	created     map[string]string     // ids this fake accepted via pool.snapshot.create
	datasetRows []map[string]any      // canned rows for pool.dataset.query
	// datasetMode acts out a middleware that does not know the options
	// of the short dataset query: "refuse" answers it with an error,
	// "untyped" drops the type of each row. The plain query always works.
	datasetMode   string
	datasetParams []string                    // the params of each pool.dataset.query
	meReply       json.RawMessage             // canned auth.me reply; nil refuses the call
	vmRows        []map[string]any            // canned rows for vm.query
	vmCreates     []map[string]any            // captured vm.create payloads
	nextVMID      int                         // id vm.create hands back; 0 means derive
	version       string                      // the system.version reply; empty is 25.10
	snapshotOpts  []string                    // the options of each pool.snapshot.query
	vmDeletes     []int                       // ids captured via vm.delete
	vmStarts      [][]any                     // params captured via vm.start
	deleteZvols   []bool                      // the zvols flag each delete carried
	vmUpdates     []map[string]any            // captured vm.update payload maps
	cloneNames    []string                    // [id, name] flattened from vm.clone
	devices       []map[string]any            // captured vm.device.create attribute maps
	failDevice    string                      // a dtype whose attach the fake refuses
	nicChoices    json.RawMessage             // canned vm.device.nic_attach_choices reply
	listdir       map[string][]map[string]any // path -> canned rows for filesystem.listdir
	vmInstances   map[int]map[string]any      // canned rows for vm.get_instance
	vmDevices     map[int][]map[string]any    // vm id -> canned rows for vm.device.query
	vmUpdateIDs   []int                       // ids captured via vm.update, parallel to vmUpdates
	devUpdates    []map[string]any            // {id, fields} captured via vm.device.update
	devDeletes    []map[string]any            // {id, zvols, raw_file, force} via vm.device.delete
	uploadData    string                      // the data field the /_upload POST carried
	uploadAuth    string                      // its Authorization header
	uploadFiles   []namedFile                 // the files the /_upload POST streamed
	jobRows       []map[string]any            // canned rows for core.get_jobs
	converts      []string                    // the params of each vm.device.convert

	conns []*websocket.Conn // every accepted connection, for test-side kills

	failLogin      bool
	notifications  int           // unsolicited messages sent before the version reply
	closeAfterPing bool          // drop the connection after the first keepalive
	delay          time.Duration // post-login calls stall this long before replying
}

func newFake(t *testing.T, tls bool) *fakeMiddleware {
	t.Helper()
	f := &fakeMiddleware{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The /_upload HTTP face: multipart with data first, then the
		// file, authenticated by the bearer key. Same server as the
		// websocket, so the upload test covers the whole client.
		if r.URL.Path == "/_upload" {
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, "bad multipart", http.StatusBadRequest)
				return
			}
			for {
				part, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					http.Error(w, "multipart broke", http.StatusBadRequest)
					return
				}
				switch part.FormName() {
				case "data":
					b, _ := io.ReadAll(io.LimitReader(part, 4096))
					f.mu.Lock()
					f.uploadData = string(b)
					f.uploadAuth = r.Header.Get("Authorization")
					f.mu.Unlock()
				case "file":
					b, _ := io.ReadAll(io.LimitReader(part, 1<<20))
					f.mu.Lock()
					f.uploadFiles = append(f.uploadFiles, namedFile{name: part.FileName(), body: string(b)})
					f.mu.Unlock()
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"job_id": 7}`))
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()

		f.mu.Lock()
		f.accepted++
		f.conns = append(f.conns, conn)
		f.mu.Unlock()

		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(data, &req); err != nil {
				return
			}

			// The rule under test: params is always a JSON array, and an
			// empty one for known methods with no arguments. The live
			// server found a bug with params inside params. A simple
			// "starts with [" check would not find that bug.
			p := strings.TrimSpace(string(req.Params))
			f.mu.Lock()
			if p == "" || p[0] != '[' {
				f.paramViolations = append(f.paramViolations, req.Method+": not an array: "+p)
			}
			if req.Method == "system.version" || req.Method == "core.ping" {
				if p != "[]" {
					f.paramViolations = append(f.paramViolations, req.Method+": zero-arg method got "+p)
				}
			}
			f.mu.Unlock()

			var result any
			switch req.Method {
			case "auth.login_ex":
				// params is [{mechanism, username, api_key}]: an array
				// with the login object, as the login_ex schema says.
				var logins []map[string]any
				_ = json.Unmarshal(req.Params, &logins)
				if len(logins) > 0 {
					f.mu.Lock()
					f.logins = append(f.logins, logins[0])
					f.mu.Unlock()
				}
				if f.failLogin {
					result = map[string]any{"response_type": "AUTH_ERR"}
				} else {
					result = map[string]any{"response_type": "SUCCESS"}
				}
			case "system.version":
				// The timeout test can make calls after the login stall.
				// The version call of the handshake never stalls, because
				// the client must reach Connected first.
				f.mu.Lock()
				f.versionReplies++
				d := f.delay
				if f.versionReplies <= 1 {
					d = 0
				}
				f.mu.Unlock()
				if d > 0 {
					time.Sleep(d)
				}
				// Unsolicited traffic must never break the pending call.
				for i := 0; i < f.notifications; i++ {
					note, _ := json.Marshal(map[string]any{
						"jsonrpc": "2.0", "method": "job.progress", "params": map[string]any{"percent": i},
					})
					_ = conn.Write(ctx, websocket.MessageText, note)
				}
				result = "TrueNAS-TEST-25.10.5"
				f.mu.Lock()
				if f.version != "" {
					result = f.version
				}
				f.mu.Unlock()
			case "core.ping":
				result = nil
				f.reply(conn, req.ID, result)
				f.mu.Lock()
				drop := f.closeAfterPing
				f.mu.Unlock()
				if drop {
					conn.CloseNow()
					return
				}
				continue
			case "pool.snapshot.query":
				// params: [[[dataset, =, name]], {options}]. This is the query shape
				// that the middleware documents and Pademelon sends.
				var wrapper []json.RawMessage
				_ = json.Unmarshal(req.Params, &wrapper)
				var filters [][]any
				_ = json.Unmarshal(wrapper[0], &filters)
				ds, _ := filters[0][2].(string)
				f.mu.Lock()
				f.snapshotOpts = append(f.snapshotOpts, string(wrapper[1]))
				canned := f.snapshots[ds]
				f.mu.Unlock()
				items := []map[string]any{}
				for _, s := range canned {
					items = append(items, map[string]any{
						"id": s.ID, "dataset": s.Dataset, "snapshot_name": s.Name, "pool": "nvme",
						"properties": map[string]any{
							"creation":   map[string]any{"rawvalue": strconv.FormatInt(s.Created, 10)},
							"used":       map[string]any{"rawvalue": strconv.FormatUint(s.Used, 10)},
							"referenced": map[string]any{"rawvalue": strconv.FormatUint(s.Referenced, 10)},
						},
					})
				}
				result = items
			case "pool.snapshot.create":
				// params: [{dataset, name}], the shape from the live tests.
				var creates []struct {
					Dataset string `json:"dataset"`
					Name    string `json:"name"`
				}
				_ = json.Unmarshal(req.Params, &creates)
				if len(creates) == 0 {
					f.replyError(conn, req.ID)
					continue
				}
				id := creates[0].Dataset + "@" + creates[0].Name
				f.mu.Lock()
				if f.created == nil {
					f.created = map[string]string{}
				}
				f.created[id] = id
				f.mu.Unlock()
				result = map[string]any{"id": id, "dataset": creates[0].Dataset, "snapshot_name": creates[0].Name}
			case "pool.dataset.query":
				f.mu.Lock()
				rows := f.datasetRows
				mode := f.datasetMode
				f.datasetParams = append(f.datasetParams, p)
				f.mu.Unlock()
				short := strings.Contains(p, `"select"`)
				if short && mode == "refuse" {
					f.replyError(conn, req.ID)
					continue
				}
				if short && mode == "untyped" {
					var bare []map[string]any
					for _, r := range rows {
						bare = append(bare, map[string]any{"name": r["name"]})
					}
					rows = bare
				}
				result = rows
			case "vm.query":
				f.mu.Lock()
				rows := f.vmRows
				f.mu.Unlock()
				result = rows
			case "vm.create":
				var creates []map[string]any
				_ = json.Unmarshal(req.Params, &creates)
				f.mu.Lock()
				if len(creates) > 0 {
					f.vmCreates = append(f.vmCreates, creates[0])
				}
				id := f.nextVMID
				if id == 0 {
					id = 10 + len(f.vmCreates)
				}
				f.mu.Unlock()
				result = map[string]any{"id": id}
			case "vm.clone":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				f.mu.Lock()
				for _, a := range args {
					f.cloneNames = append(f.cloneNames, fmt.Sprint(a))
				}
				f.mu.Unlock()
				result = true
			case "vm.start":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				f.mu.Lock()
				f.vmStarts = append(f.vmStarts, args)
				f.mu.Unlock()
				result = nil
			case "vm.delete":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				f.mu.Lock()
				if len(args) > 0 {
					if id, ok := args[0].(float64); ok {
						f.vmDeletes = append(f.vmDeletes, int(id))
					}
				}
				if len(args) > 1 {
					if m, ok := args[1].(map[string]any); ok {
						f.deleteZvols = append(f.deleteZvols, m["zvols"] == true)
					}
				}
				f.mu.Unlock()
				result = true
			case "vm.update":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				f.mu.Lock()
				if len(args) > 1 {
					if id, ok := args[0].(float64); ok {
						f.vmUpdateIDs = append(f.vmUpdateIDs, int(id))
					}
					if m, ok := args[1].(map[string]any); ok {
						f.vmUpdates = append(f.vmUpdates, m)
					}
				}
				f.mu.Unlock()
				result = true
			case "vm.device.create":
				var creates []struct {
					VM         int            `json:"vm"`
					Order      int            `json:"order"`
					Attributes map[string]any `json:"attributes"`
				}
				_ = json.Unmarshal(req.Params, &creates)
				f.mu.Lock()
				var fail bool
				if len(creates) > 0 {
					f.devices = append(f.devices, creates[0].Attributes)
					fail = f.failDevice != "" && creates[0].Attributes["dtype"] == f.failDevice
				}
				f.mu.Unlock()
				if fail {
					f.replyError(conn, req.ID)
					continue
				}
				result = true
			case "vm.device.nic_attach_choices":
				f.mu.Lock()
				raw := f.nicChoices
				f.mu.Unlock()
				if raw == nil {
					raw = json.RawMessage(`{}`)
				}
				result = raw
			case "filesystem.listdir":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				path := ""
				if len(args) > 0 {
					path, _ = args[0].(string)
				}
				// Refuse a non-list query_filters, as the middleware does.
				if len(args) > 1 {
					if _, ok := args[1].([]any); !ok {
						f.replyError(conn, req.ID)
						continue
					}
				}
				f.mu.Lock()
				rows := f.listdir[path]
				f.mu.Unlock()
				if rows == nil {
					rows = []map[string]any{}
				}
				result = rows
			case "vm.get_instance":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				id := 0
				if len(args) > 0 {
					if v, ok := args[0].(float64); ok {
						id = int(v)
					}
				}
				f.mu.Lock()
				row := f.vmInstances[id]
				f.mu.Unlock()
				if row == nil {
					f.replyError(conn, req.ID)
					continue
				}
				result = row
			case "vm.device.query":
				var wrapper []json.RawMessage
				_ = json.Unmarshal(req.Params, &wrapper)
				var filters [][]any
				if len(wrapper) > 0 {
					_ = json.Unmarshal(wrapper[0], &filters)
				}
				id := 0
				if len(filters) > 0 {
					if v, ok := filters[0][2].(float64); ok {
						id = int(v)
					}
				}
				f.mu.Lock()
				rows := f.vmDevices[id]
				f.mu.Unlock()
				if rows == nil {
					rows = []map[string]any{}
				}
				result = rows
			case "vm.device.update":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				f.mu.Lock()
				if len(args) > 1 {
					id, _ := args[0].(float64)
					fields, _ := args[1].(map[string]any)
					f.devUpdates = append(f.devUpdates, map[string]any{"id": int(id), "fields": fields})
				}
				f.mu.Unlock()
				result = true
			case "vm.device.delete":
				var args []any
				_ = json.Unmarshal(req.Params, &args)
				f.mu.Lock()
				if len(args) > 1 {
					id, _ := args[0].(float64)
					opts, _ := args[1].(map[string]any)
					// Refuse unknown options, as the middleware does.
					bad := false
					for k := range opts {
						if k != "zvol" && k != "raw_file" && k != "force" {
							bad = true
						}
					}
					if bad {
						f.mu.Unlock()
						f.replyError(conn, req.ID)
						continue
					}
					entry := map[string]any{"id": int(id), "zvol": opts["zvol"] == true,
						"raw_file": opts["raw_file"] == true, "force": opts["force"] == true}
					f.devDeletes = append(f.devDeletes, entry)
				}
				f.mu.Unlock()
				result = true
			case "core.job_wait":
				result = true
			case "vm.device.virtual_size":
				// 20 GiB, the disk of a small qcow2 file.
				result = int64(20 << 30)
			case "vm.device.convert":
				// The middleware runs the convert as a job: the reply is
				// the job id, and core.get_jobs gives its end.
				f.mu.Lock()
				f.converts = append(f.converts, p)
				f.mu.Unlock()
				result = 7
			case "core.get_jobs":
				f.mu.Lock()
				rows := f.jobRows
				f.mu.Unlock()
				if rows == nil {
					rows = []map[string]any{{"id": 7, "state": "SUCCESS", "error": nil}}
				}
				result = rows
			case "auth.me":
				f.mu.Lock()
				me := f.meReply
				f.mu.Unlock()
				if me == nil {
					f.replyError(conn, req.ID)
					continue
				}
				result = me
			default:
				f.replyError(conn, req.ID)
				continue
			}
			f.reply(conn, req.ID, result)
		}
	})

	if tls {
		f.srv = httptest.NewTLSServer(handler)
		f.url = "wss://" + strings.TrimPrefix(f.srv.URL, "https://") + apiPath
	} else {
		f.srv = httptest.NewServer(handler)
		f.url = "ws://" + strings.TrimPrefix(f.srv.URL, "http://") + apiPath
	}
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMiddleware) reply(conn *websocket.Conn, id json.RawMessage, result any) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "result": result,
	})
	_ = conn.Write(context.Background(), websocket.MessageText, body)
}

func (f *fakeMiddleware) replyError(conn *websocket.Conn, id json.RawMessage) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32001, "message": "Method call error", "data": map[string]any{"errname": "EACCES"}},
	})
	_ = conn.Write(context.Background(), websocket.MessageText, body)
}

// dropConnections closes every live fake connection directly. The
// CloseClientConnections of httptest does not reach hijacked websocket
// sockets. Thus the tests that act out a NAS restart call this.
func (f *fakeMiddleware) dropConnections() {
	f.mu.Lock()
	conns := f.conns
	f.conns = nil
	f.mu.Unlock()
	for _, conn := range conns {
		conn.CloseNow()
	}
}

func (f *fakeMiddleware) count() (conns int, violations []string, logins []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.accepted, f.paramViolations, f.logins
}

// testConfig is the fast-forward config every client test uses: tiny
// timers so the reconnect, keepalive and retry-floor paths run in
// milliseconds.
func testConfig(f *fakeMiddleware) Config {
	return Config{
		Host:       f.url,
		Username:   "pademelon",
		APIKey:     "test-key",
		Timeout:    500 * time.Millisecond,
		Keepalive:  50 * time.Millisecond,
		Backoff:    10 * time.Millisecond,
		RetryFloor: 10 * time.Millisecond,
		Log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

// waitFor polls the status until cond holds, failing with the last state
// if the deadline passes.
func waitFor(t *testing.T, c *Client, cond func(Status) bool) Status {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := c.Status(); cond(st) {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("status condition not met in time; last: %+v", c.Status())
	return Status{}
}

func TestConnectLoginAndStatus(t *testing.T) {
	f := newFake(t, false)
	c, err := New(testConfig(f))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	st := waitFor(t, c, func(s Status) bool { return s.Connected })
	if st.Version != "TrueNAS-TEST-25.10.5" {
		t.Errorf("version = %q, want the fake's", st.Version)
	}
	if _, violations, logins := f.count(); len(violations) != 0 {
		t.Errorf("params contract violated: %v", violations)
	} else if len(logins) == 0 {
		t.Error("no login reached the fake")
	} else if logins[0]["mechanism"] != "API_KEY_PLAIN" || logins[0]["username"] != "pademelon" {
		t.Errorf("login params = %v", logins[0])
	}

	// A direct call uses the connection that Run keeps.
	res, err := c.Call(context.Background(), "system.version")
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var v string
	if json.Unmarshal(res, &v) != nil || v != "TrueNAS-TEST-25.10.5" {
		t.Errorf("Call result = %s", res)
	}
}

func TestCallAlwaysSendsParamsArray(t *testing.T) {
	// The trap from the live tests: a Go nil slice marshals to null and the
	// server rejects it. Call with no params must still send [].
	f := newFake(t, false)
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	if _, err := c.Call(context.Background(), "core.ping"); err != nil {
		t.Fatalf("zero-param call: %v", err)
	}
	if _, violations, _ := f.count(); len(violations) != 0 {
		t.Errorf("params contract violated: %v", violations)
	}
}

func TestSkipsUnsolicitedMessages(t *testing.T) {
	f := newFake(t, false)
	f.notifications = 3
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	st := waitFor(t, c, func(s Status) bool { return s.Connected })
	if st.Version != "TrueNAS-TEST-25.10.5" {
		t.Errorf("version = %q — the unsolicited messages broke the reply match", st.Version)
	}
}

func TestCallTimesOut(t *testing.T) {
	// A stuck middleware must cost the caller one limited wait, not a
	// hang. This is why the actions became jobs in phase 2.
	f := newFake(t, false)
	f.delay = 2 * time.Second
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	start := time.Now()
	_, err := c.Call(context.Background(), "system.version")
	if err == nil {
		t.Fatal("call against a silent middleware succeeded")
	}
	if time.Since(start) > time.Second {
		t.Errorf("call took %s, the configured bound should have cut it sooner", time.Since(start))
	}
}

func TestReconnectsAfterDrop(t *testing.T) {
	// The NAS reboots. The client must see that at the next keepalive,
	// dial again and connect, with no nudge.
	f := newFake(t, false)
	f.closeAfterPing = true
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	waitFor(t, c, func(s Status) bool { return s.Connected })
	// The keepalive drop plus reconnect is fast; wait for a second accept.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if conns, _, _ := f.count(); conns >= 2 {
			waitFor(t, c, func(s Status) bool { return s.Connected })
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("client never reconnected after the connection was dropped")
}

func TestLoginFailureRecordsError(t *testing.T) {
	f := newFake(t, false)
	f.failLogin = true
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	st := waitFor(t, c, func(s Status) bool { return !s.Connected && s.Error != "" })
	if !strings.Contains(st.Error, "AUTH_ERR") {
		t.Errorf("status error = %q, want the response_type in there", st.Error)
	}
}

func TestTLSWithSkipVerify(t *testing.T) {
	// The production path: wss with a self-signed cert. The TLS server of
	// httptest is that, so the default configuration, with no certificate
	// check, must connect to it.
	f := newFake(t, true)
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })
}

func TestNewRejectsBadCAFile(t *testing.T) {
	cfg := testConfig(newFake(t, false))
	cfg.CAFile = "/nonexistent/ca.pem"
	if _, err := New(cfg); err == nil {
		t.Fatal("New accepted an unreadable CA file; it must be a config error")
	}
}

func TestDialURL(t *testing.T) {
	tests := []struct{ host, want string }{
		{"192.168.1.100", "wss://192.168.1.100:443/api/current"},
		{"nas.local:444", "wss://nas.local:444/api/current"},
		{"ws://127.0.0.1:1234/api/current", "ws://127.0.0.1:1234/api/current"},
	}
	for _, tc := range tests {
		if got := dialURL(tc.host); got != tc.want {
			t.Errorf("dialURL(%q) = %q, want %q", tc.host, got, tc.want)
		}
	}
}

func TestLinkHost(t *testing.T) {
	// The shapes the client is configured with, and the bare host each
	// must reduce to for the console link.
	cases := []struct{ in, want string }{
		{"192.168.1.100", "192.168.1.100"},
		{"nas.local:444", "nas.local"},
		{"nas.local", "nas.local"},
		{"wss://nas.local/api/current", "nas.local"},
		{"ws://127.0.0.1:9999/api/current", "127.0.0.1"},
	}
	for _, tc := range cases {
		if got := linkHost(tc.in); got != tc.want {
			t.Errorf("linkHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDatasetFromDiskSource(t *testing.T) {
	tests := []struct {
		source string
		want   string
		ok     bool
	}{
		{source: "/dev/zvol/nvme/vms/alpine_test-bxuwle", want: "nvme/vms/alpine_test-bxuwle", ok: true},
		{source: "/dev/zvol/tank", want: "tank", ok: true},
		{source: "/mnt/pool/disks/file.qcow2", want: "", ok: false},
		{source: "/dev/zvol/", want: "", ok: false},
		{source: "", want: "", ok: false},
	}
	for _, tc := range tests {
		got, ok := DatasetFromDiskSource(tc.source)
		if got != tc.want || ok != tc.ok {
			t.Errorf("DatasetFromDiskSource(%q) = %q, %v; want %q, %v", tc.source, got, ok, tc.want, tc.ok)
		}
	}
}

func TestSnapshotsQueryAndParsing(t *testing.T) {
	// The shapes from the live tests, as set answers: one filtered call per
	// dataset, ZFS properties in rawvalue, and nothing else needed.
	f := newFake(t, false)
	f.snapshots = map[string][]Snapshot{
		"nvme/vms/alpine_test-bxuwle": {
			{ID: "nvme/vms/alpine_test-bxuwle@pademelon-alpine_test-2026-09-07_13-08", Dataset: "nvme/vms/alpine_test-bxuwle", Name: "pademelon-alpine_test-2026-09-07_13-08", Created: 1788749817, Used: 225280, Referenced: 122425344},
			{ID: "nvme/vms/alpine_test-bxuwle@auto-2026-09-07_12-30", Dataset: "nvme/vms/alpine_test-bxuwle", Name: "auto-2026-09-07_12-30", Created: 1788748200, Used: 112640, Referenced: 122425344},
		},
	}
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	list, err := c.Snapshots(ctx, "nvme/vms/alpine_test-bxuwle")
	if err != nil {
		t.Fatalf("Snapshots: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("got %d snapshots, want 2", len(list))
	}
	if list[0].Name != "pademelon-alpine_test-2026-09-07_13-08" || list[0].Created != 1788749817 || list[0].Used != 225280 {
		t.Errorf("snapshot parse = %+v", list[0])
	}

	// A dataset with no snapshots: empty list, not an error.
	empty, err := c.Snapshots(ctx, "nvme/vms/nothing-here")
	if err != nil || len(empty) != 0 {
		t.Errorf("empty dataset = %v, %v; want empty, no error", empty, err)
	}
}

func TestDatasetsQueryAndFilter(t *testing.T) {
	// Rows in the shapes that the live tests reported: plain filesystems,
	// one zvol (VOLUME) and two dot-prefixed bookkeeping datasets. Only the
	// plain filesystems may come back, in the reply's order.
	f := newFake(t, false)
	f.datasetRows = []map[string]any{
		{"name": "nvme", "type": "FILESYSTEM"},
		{"name": "nvme/vms", "type": "FILESYSTEM"},
		{"name": "nvme/vms/alpine_test-bxuwle", "type": "VOLUME"},
		{"name": "nvme/.system", "type": "FILESYSTEM"},
		{"name": "nvme/vms/.ix-virt", "type": "FILESYSTEM"},
	}
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	list, err := c.Datasets(ctx)
	if err != nil {
		t.Fatalf("Datasets: %v", err)
	}
	want := []string{"nvme", "nvme/vms"}
	if len(list) != len(want) {
		t.Fatalf("got %d datasets %v, want %v", len(list), list, want)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Errorf("dataset %d = %q, want %q", i, list[i], want[i])
		}
	}
}

// TestDatasetsFallBack checks the plain query that follows a short query
// that the middleware does not accept: a refusal, or rows with no type.
// In each case the list is the same as with a middleware that accepts the
// short query, and the short query goes first.
func TestDatasetsFallBack(t *testing.T) {
	for _, mode := range []string{"", "refuse", "untyped"} {
		t.Run("mode="+mode, func(t *testing.T) {
			f := newFake(t, false)
			f.datasetMode = mode
			f.datasetRows = []map[string]any{
				{"name": "nvme", "type": "FILESYSTEM"},
				{"name": "nvme/vms", "type": "FILESYSTEM"},
				{"name": "nvme/vms/alpine-disk1", "type": "VOLUME"},
			}
			c, _ := New(testConfig(f))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go c.Run(ctx)
			waitFor(t, c, func(s Status) bool { return s.Connected })

			list, err := c.Datasets(ctx)
			if err != nil {
				t.Fatalf("Datasets: %v", err)
			}
			if strings.Join(list, ",") != "nvme,nvme/vms" {
				t.Errorf("got %v, want [nvme nvme/vms]", list)
			}
			f.mu.Lock()
			params := f.datasetParams
			f.mu.Unlock()
			wantCalls := 2
			if mode == "" {
				wantCalls = 1
			}
			if len(params) != wantCalls {
				t.Fatalf("got %d dataset queries %v, want %d", len(params), params, wantCalls)
			}
			if !strings.Contains(params[0], `"select"`) {
				t.Errorf("first query %s is not the short query", params[0])
			}
			if mode != "" && params[1] != "[]" {
				t.Errorf("fallback query has params %s, want []", params[1])
			}
		})
	}
}

func TestCreateSnapshot(t *testing.T) {
	// The middleware answers pool.snapshot.create with the serialized
	// snapshot; its id is the handle the job reports.
	f := newFake(t, false)
	f.created = map[string]string{} // dataset@name -> echo
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	id, err := c.CreateSnapshot(ctx, "nvme/vms/alpine_test-bxuwle", "pademelon-alpine_test-2026-09-07_14-32-05")
	if err != nil {
		t.Fatalf("CreateSnapshot: %v", err)
	}
	want := "nvme/vms/alpine_test-bxuwle@pademelon-alpine_test-2026-09-07_14-32-05"
	if id != want {
		t.Errorf("id = %q, want %q", id, want)
	}
}

// TestConnectionSurvivesSlowReply is the regression test for the live
// failure of 2026-09-07 ("use of closed network connection"). Before the
// fix, a reply slower than the call limit stopped the read and closed the
// connection. Now the timeout limits only the wait. The next call on the
// same connection works, and the client safely skips the late reply.
func TestConnectionSurvivesSlowReply(t *testing.T) {
	f := newFake(t, false)
	f.delay = 2 * time.Second // slower than the 500ms call bound
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	// The handshake's own version call was the fast first one; this one
	// hits the delay and times out.
	if _, err := c.Call(context.Background(), "system.version"); err == nil {
		t.Fatal("a slower-than-bound reply should time the call out")
	}

	// The connection must survive the timeout. Clear the delay and keep
	// calling: the fake finishes its one long sleep, after which replies
	// are instant. The next call in the retry then uses the same
	// session.
	f.mu.Lock()
	f.delay = 0
	f.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		res, err := c.Call(context.Background(), "system.version")
		if err == nil {
			if !strings.Contains(string(res), "TrueNAS-TEST") {
				t.Errorf("unexpected result: %s", res)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("call after a timed-out call: %v — the connection did not survive", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestPendingFailedWhenConnectionDies: a call that waits when the socket
// dies gets "connection lost" quickly. No caller waits for its full
// timeout on a dead connection.
func TestPendingFailedWhenConnectionDies(t *testing.T) {
	f := newFake(t, false)
	f.delay = 2 * time.Second
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	errCh := make(chan error, 1)
	go func() {
		_, err := c.Call(context.Background(), "system.version")
		errCh <- err
	}()

	// The call is now in flight against a stalling fake. Kill the socket
	// the way a NAS restart would.
	time.Sleep(50 * time.Millisecond)
	f.dropConnections()
	// The stall did its work. The waiting call gets "connection lost"
	// when the read loop of the client stops, never from a reply of this
	// fake. Without a reset, the version call of every reconnect also
	// stalls, and the client could not connect within the test's wait.
	f.mu.Lock()
	f.delay = 0
	f.mu.Unlock()

	select {
	case err := <-errCh:
		if !strings.Contains(err.Error(), "connection lost") {
			t.Errorf("in-flight call error = %v, want the connection-lost reason", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight call never learned the connection died")
	}

	// The client recovers on its own.
	waitFor(t, c, func(s Status) bool { return s.Connected })
}

// TestWakeInterruptsReconnectBackoff: a client that cannot reach the NAS
// tries again after the backoff. A wake starts the next attempt sooner.
// The test sees a second failure long before the end of the backoff.
// Thus a snapshot fetch can start the reconnect, and does not wait.
func TestWakeInterruptsReconnectBackoff(t *testing.T) {
	c, err := New(Config{
		Host:     "wss://127.0.0.1:1/api/current", // nothing listens: instant refusal
		Username: "pademelon",
		APIKey:   "test-key",
		Timeout:  200 * time.Millisecond,
		Backoff:  50 * time.Second, // without a wake, the second attempt is 50s away
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	// The first failed attempt records itself; waitFor would time out at
	// 3s if the wake did not pull the second attempt forward.
	first := waitFor(t, c, func(s Status) bool { return !s.Connected && s.Error != "" })
	c.Wake()
	waitFor(t, c, func(s Status) bool { return s.Since.After(first.Since) && s.Error != "" })
}

// TestWakeDuringHealthyConnectionIsHarmless: the wake channel is a hint,
// never an interruption. A good connection ignores it and stays up.
func TestWakeDuringHealthyConnectionIsHarmless(t *testing.T) {
	f := newFake(t, false)
	c, _ := New(testConfig(f))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitFor(t, c, func(s Status) bool { return s.Connected })

	c.Wake()
	c.Wake()
	c.Wake()

	// The connection answers calls as if nothing happened.
	waitFor(t, c, func(s Status) bool { return s.Connected })
	if _, err := c.Call(context.Background(), "core.ping"); err != nil {
		t.Errorf("call after wakes: %v — the wake must not disturb a healthy connection", err)
	}
}
