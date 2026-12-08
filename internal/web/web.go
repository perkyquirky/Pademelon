// Package web serves the dashboard.
//
// The read tier is GET-only and anonymous: every read handler reads from
// the cache, and nothing a request carries ever reaches libvirt — the
// poller gathers, handlers pour. /api/vm/{name}/xml and
// /api/vm/{name}/display are the routes with a domain name in the URL;
// both serve the poller's cached copy — the raw XML, the parsed console
// — and 404 for any name the poller did not report, so the old "domain
// names never come from a URL" rule still holds where it matters. POST
// /api/refresh asks the poll loop for an early poll through a debounced
// channel; the loop, not the request, decides when libvirt is polled.
//
// The middleware snapshot list is the deliberate exception: it is far too
// expensive to gather on a timer, so /api/vm/{name}/snapshots?force=1
// starts a on-demand fetch (internal/snapshots) and POST
// /api/refresh-snapshots sweeps every VM, one at a time. The handler
// itself still never blocks on the middleware — it returns what is held
// and says "fetching" until the fetch lands.
//
// A private tier (see auth.go) sits behind a static token; it is only
// registered when a token is configured.
package web

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/snapshots"
	"pademelon/internal/truenas"
)

//go:embed index.html
var indexHTML []byte

// themePlaceholder is the attribute value in index.html's <html> tag that
// gets swapped for the configured default theme. It is quoted, which CSS
// selectors in the page deliberately are not, so this string matches the
// tag and nothing else.
const themePlaceholder = `data-theme="` + DefaultTheme + `"`

// Server wires the cache to HTTP.
type Server struct {
	cache    *model.Cache
	log      *slog.Logger
	theme    string
	auth     authState
	nudge    chan<- struct{}
	actions  ActionSubmitter
	truenas  TruenasStatusProvider
	snaps    SnapshotProvider
	snapRF   time.Duration // the -snapshot-auto-refresh interval, 0 = off
	datasets DatasetLister
	wizard   WizardInventory
	vms      VMSubmitter
	vmcfg    VMConfigSource
	isos     ISOUploader
	tasks    TasksSource
	taskJobs TaskSubmitter
	taskRuns TaskScheduler
	zvols    ZvolSubmitter

	vncSessions atomic.Int32 // open browser-console proxies
}

// ActionSubmitter is the slice of the actions store the web layer uses.
// An interface, so route handlers test without a hypervisor. The context
// bounds the restore/delete id check, never the job.
type ActionSubmitter interface {
	Submit(domain string, action actions.Action) (*actions.Job, error)
	List() []actions.Job
	ShutdownAll() (planned []string, skipped []string)
	SubmitRestore(ctx context.Context, domain string, opts actions.RestoreOpts) (*actions.Job, error)
	SubmitDelete(ctx context.Context, domain, snapshotID string) (*actions.Job, error)
}

// TruenasStatusProvider is the slice of the middleware client the web
// layer uses: its status, and nothing else. Nil means the integration is
// off, which the capabilities endpoint advertises and the UI believes.
type TruenasStatusProvider interface {
	Status() truenas.Status
}

// SnapshotProvider is the slice of the snapshot service the web layer
// uses: on-demand requests for one VM's list, and the refresh-everything
// sweep. Nil means the middleware integration is off. This is the one
// deliberate exception to "handlers never trigger work": a snapshot
// request starts a middleware fetch, because the list is far too
// expensive to gather on a timer (README2, "TrueNAS middleware").
type SnapshotProvider interface {
	Request(domain string, force bool) snapshots.State
	RefreshAll() int
}

// DatasetLister is the slice of the middleware client the settings
// dialog uses: the dataset names offered as default locations for ISO
// storage and new zvols. Nil means the middleware integration is off,
// and the route answers 503 instead.
type DatasetLister interface {
	Datasets(context.Context) ([]string, error)
}

// WizardInventory is the middleware read surface the create
// wizard's opening fetch needs: existing VMs (the clone list), the
// bridge choices, and the ISO files in the settings' image
// location. Nil means the middleware integration is off.
type WizardInventory interface {
	VMs(ctx context.Context) ([]truenas.VMRow, error)
	NicAttachChoices(ctx context.Context) ([]string, error)
	ISOs(ctx context.Context, dataset string) ([]string, error)
}

// VMSubmitter is the create/clone slice of the actions store,
// behind the same token and CSRF locks as every other write. Nil
// keeps the create route unregistered.
type VMSubmitter interface {
	SubmitCreateVM(opts actions.CreateVMOpts) (*actions.Job, error)
	SubmitCloneVM(sourceID int, name string) (*actions.Job, error)
	SubmitVMUpdate(opts actions.UpdateVMOpts) (*actions.Job, error)
	SubmitDeviceUpdate(ctx context.Context, opts actions.DeviceUpdateOpts) (*actions.Job, error)
	SubmitDeviceDelete(ctx context.Context, opts actions.DeviceDeleteOpts) (*actions.Job, error)
	SubmitDeviceAdd(ctx context.Context, opts actions.DeviceAddOpts) (*actions.Job, error)
	SubmitVMDelete(ctx context.Context, opts actions.VMDeleteOpts) (*actions.Job, error)
}

// ZvolSubmitter is the actions store's zvol move and destroy jobs.
type ZvolSubmitter interface {
	SubmitZvolMove(ctx context.Context, opts actions.MoveOpts) (*actions.Job, error)
	SubmitZvolDestroy(ctx context.Context, domain, dataset string) (*actions.Job, error)
}

// VMConfigSource is the middleware read surface the edit dialog
// needs beyond the wizard's lists: one VM's config and its device
// rows. Nil keeps the config route's "integration off" answer.
type VMConfigSource interface {
	VMGet(ctx context.Context, id int) (truenas.VMInstance, error)
	VMDevices(ctx context.Context, id int) ([]truenas.VMDevice, error)
}

// ISOUploader streams one ISO file into the settings' image
// location. Nil keeps the upload route unregistered.
type ISOUploader interface {
	UploadISO(ctx context.Context, dataset, name string, size int64, body io.Reader) error
}

// Config is everything New needs. Zero-value fields have safe defaults:
// an empty theme falls back to the default, an empty token disables auth,
// a nil Actions disables every action route, a nil Truenas means the
// middleware integration is off, and a zero SnapshotAutoRefresh disables
// the open-panel auto refresh.
type Config struct {
	Cache    *model.Cache
	Log      *slog.Logger
	Theme    string
	Token    string
	Nudge    chan<- struct{}
	Actions  ActionSubmitter
	Truenas  TruenasStatusProvider
	Snaps    SnapshotProvider
	Datasets DatasetLister
	Wizard   WizardInventory
	VMs      VMSubmitter
	VMConfig VMConfigSource
	ISOs     ISOUploader
	Tasks    TasksSource
	TaskJobs TaskSubmitter
	TaskRuns TaskScheduler
	Zvols    ZvolSubmitter

	// SnapshotAutoRefresh is how often an open panel refetches its
	// snapshot list, advertised to the page via capabilities. Zero
	// disables the timer; the panel still fetches on open and on the
	// refresh button.
	SnapshotAutoRefresh time.Duration
}

// New returns a Server reading from cache. The theme is the default
// colour theme sent to browsers that have not picked one themselves;
// validate it with ValidTheme before calling. An empty token disables
// auth entirely — the private tier is not even registered without one.
// Nudge is the channel the refresh route pokes; nil disables the poke.
// Actions is the action job store; nil keeps every action route
// unregistered, which is how a read-only deployment stays verifiably
// read-only at runtime.
func New(cfg Config) *Server {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Theme == "" {
		cfg.Theme = DefaultTheme
	}
	// A typed-nil pointer (a nil *Store inside the interface) is the
	// classic Go trap: the interface is not nil, so the routes register,
	// and calling through them panics. Seen live in production — treat
	// any nil-backed submitter as disabled. The same guard covers the
	// middleware client, whose main-side variable is a *truenas.Client.
	if cfg.Actions != nil {
		if v := reflect.ValueOf(cfg.Actions); v.Kind() == reflect.Ptr && v.IsNil() {
			cfg.Actions = nil
		}
	}
	if cfg.Truenas != nil {
		if v := reflect.ValueOf(cfg.Truenas); v.Kind() == reflect.Ptr && v.IsNil() {
			cfg.Truenas = nil
		}
	}
	if cfg.Snaps != nil {
		if v := reflect.ValueOf(cfg.Snaps); v.Kind() == reflect.Ptr && v.IsNil() {
			cfg.Snaps = nil
		}
	}
	return &Server{
		cache:    cfg.Cache,
		log:      cfg.Log,
		theme:    cfg.Theme,
		auth:     authState{token: cfg.Token, failures: make(map[string]*authFailure)},
		nudge:    cfg.Nudge,
		actions:  cfg.Actions,
		truenas:  cfg.Truenas,
		tasks:    cfg.Tasks,
		taskRuns: cfg.TaskRuns,
		taskJobs: cfg.TaskJobs,
		zvols:    cfg.Zvols,
		snaps:    cfg.Snaps,
		datasets: cfg.Datasets,
		snapRF:   cfg.SnapshotAutoRefresh,
		wizard:   cfg.Wizard,
		vms:      cfg.VMs,
		vmcfg:    cfg.VMConfig,
		isos:     cfg.ISOs,
	}
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/vms", s.handleVMs)
	mux.HandleFunc("GET /api/vm/{name}/xml", s.handleVMXML)
	mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/capabilities", s.handleCapabilities)
	mux.HandleFunc("GET /api/truenas", s.handleTruenasStatus)
	mux.HandleFunc("GET /api/vm/{name}/snapshots", s.handleVMSnapshots)
	mux.HandleFunc("POST /api/refresh-snapshots", s.handleRefreshSnapshots)
	// Tier-3 routes go through fullAdmin: they need a FULL_ADMIN key.
	mux.Handle("GET /api/datasets", s.fullAdmin(http.HandlerFunc(s.handleDatasets)))
	mux.Handle("GET /api/wizard", s.fullAdmin(http.HandlerFunc(s.handleWizard)))
	mux.Handle("GET /api/tasks", s.fullAdmin(http.HandlerFunc(s.handleTasks)))
	mux.HandleFunc("GET /console", s.handleConsole)
	mux.Handle("GET /novnc/", http.StripPrefix("/novnc/", http.FileServer(http.FS(novncSub))))
	if s.isos != nil {
		if s.auth.token != "" {
			mux.Handle("POST /api/iso/upload", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleISOUpload)))))
		} else {
			mux.Handle("POST /api/iso/upload", csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleISOUpload))))
		}
	}
	// The display route carries the VNC password, so it joins the token
	// tier when one is configured. Without a token the deployment is
	// open by design (LAN-facing, per the README), and the raw XML route
	// already carries the same password to the same audience.
	// The console proxy reaches the same VNC port the display route
	// describes, so it joins the same tier.
	if s.auth.token != "" {
		mux.Handle("GET /api/vm/{name}/display", s.requireToken(s.fullAdmin(http.HandlerFunc(s.handleVMDisplay))))
		mux.Handle("GET /api/vm/{name}/vnc", s.requireToken(s.fullAdmin(http.HandlerFunc(s.handleVNCProxy))))
	} else {
		mux.Handle("GET /api/vm/{name}/display", s.fullAdmin(http.HandlerFunc(s.handleVMDisplay)))
		mux.Handle("GET /api/vm/{name}/vnc", s.fullAdmin(http.HandlerFunc(s.handleVNCProxy)))
	}
	// The config route carries the device attributes, display
	// password included — the same secret tiering as the display
	// route.
	if s.auth.token != "" {
		mux.Handle("GET /api/vm/{name}/config", s.requireToken(s.fullAdmin(http.HandlerFunc(s.handleVMConfig))))
	} else {
		mux.Handle("GET /api/vm/{name}/config", s.fullAdmin(http.HandlerFunc(s.handleVMConfig)))
	}
	if s.actions != nil {
		mux.Handle("POST /api/vm/{name}/{action}", s.requireToken(csrfGuard(http.HandlerFunc(s.handleSubmitAction))))
		mux.Handle("POST /api/actions/shutdown-all", s.requireToken(csrfGuard(http.HandlerFunc(s.handleShutdownAll))))
		mux.Handle("GET /api/actions", s.requireToken(http.HandlerFunc(s.handleJobs)))
		mux.Handle("POST /api/vm/{name}/snapshot/{snapshot}/restore", s.requireToken(csrfGuard(http.HandlerFunc(s.handleRestore))))
		mux.Handle("DELETE /api/vm/{name}/snapshot/{snapshot}", s.requireToken(csrfGuard(http.HandlerFunc(s.handleDelete))))
	}
	if s.taskJobs != nil {
		mux.Handle("POST /api/tasks", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleTaskCreate)))))
		mux.Handle("POST /api/tasks/{id}/update", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleTaskUpdate)))))
		mux.Handle("POST /api/tasks/{id}/delete", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleTaskDelete)))))
		mux.Handle("POST /api/tasks/{id}/run", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleTaskRun)))))
	}
	if s.zvols != nil {
		mux.Handle("POST /api/vm/{name}/zvol-move", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleZvolMove)))))
		mux.Handle("POST /api/vm/{name}/zvol-destroy", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleZvolDestroy)))))
	}
	if s.vms != nil {
		mux.Handle("POST /api/vm/create", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleCreateVM)))))
		mux.Handle("POST /api/vm/{name}/update", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleVMUpdate)))))
		mux.Handle("POST /api/vm/{name}/device-update", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleDeviceUpdate)))))
		mux.Handle("POST /api/vm/{name}/device-delete", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleDeviceDelete)))))
		mux.Handle("POST /api/vm/{name}/device-add", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleDeviceAdd)))))
		mux.Handle("POST /api/vm/{name}/vm-delete", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleVMDelete)))))
	}
	if s.auth.token != "" {
		mux.Handle("GET /api/auth/check", s.requireToken(http.HandlerFunc(s.handleAuthCheck)))
		mux.Handle("GET /api/auth/logout", s.requireToken(http.HandlerFunc(s.handleAuthLogout)))
	}
	return s.logRequests(securityHeaders(mux))
}

// securityHeaders sets the headers every reply carries: no framing by
// other sites (the page has buttons that destroy data), no MIME
// sniffing, and no referrer to other sites.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

// tier tells the integration tier (see the README): 1 without the
// middleware, 3 with a FULL_ADMIN key and a login token, 2 otherwise.
// The note tells why a FULL_ADMIN key does not give tier 3.
func (s *Server) tier() (int, string) {
	switch {
	case s.truenas == nil:
		return 1, ""
	case !s.truenas.Status().FullAdmin:
		return 2, ""
	case s.auth.token == "":
		return 2, "tier 3 needs a login token: set PADAMELON_TOKEN"
	default:
		return 3, ""
	}
}

// fullAdmin gates a tier-3 route. With the middleware on and a key
// without FULL_ADMIN, the route answers 403 with the reason, so the
// gate does not depend on the page hiding a button. With the middleware
// off, the tier-3 providers are not wired, and each route gives its own
// "integration is off" answer.
func (s *Server) fullAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.truenas != nil {
			// A FULL_ADMIN key without a login token would give every
			// device on the network full control of the NAS.
			if _, note := s.tier(); note != "" {
				http.Error(w, note, http.StatusForbidden)
				return
			}
			if !s.truenas.Status().FullAdmin {
				http.Error(w, "this feature needs a TrueNAS API key with FULL_ADMIN (tier 3)", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	// GET / is the only path the mux pattern "GET /" will not match
	// exactly, so send anything unknown to a 404 rather than silently
	// serving the page.
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(bytes.ReplaceAll(indexHTML,
		[]byte(themePlaceholder),
		[]byte(`data-theme="`+s.theme+`"`)))
}

func (s *Server) handleVMs(w http.ResponseWriter, r *http.Request) {
	snap := s.cache.Get()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(snap); err != nil {
		s.log.Error("encode snapshot", "err", err)
	}
}

// handleVMXML serves the raw domain XML for one VM. The XML comes straight
// from the cache — the poller already fetched it on its last round — so a
// request never reaches libvirt, and a domain the poller has not reported
// gets a 404. A guessed name gets nothing.
func (s *Server) handleVMXML(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	for _, vm := range s.cache.Get().VMs {
		if vm.Domain != name {
			continue
		}
		if vm.XML == "" {
			break
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(vm.XML))
		return
	}
	http.NotFound(w, r)
}

// handleVMDisplay serves one VM's console device from the cache:
// protocol, port, listen address and the VNC password. The password is
// the one field the rest of the read tier never carries — /api/vms
// omits it — so this route sits behind the token when one is
// configured. Without a token the deployment is open by design (the
// README says LAN-facing), and the raw XML route already carries the
// same password to the same audience. The body spells the fields out
// rather than marshalling the struct, so the password's exclusion from
// /api/vms stays a visible decision here, not a struct tag.
func (s *Server) handleVMDisplay(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	for _, vm := range s.cache.Get().VMs {
		if vm.Domain != name {
			continue
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		body := map[string]any{"domain": name, "display": nil}
		if vm.Display != nil {
			body["display"] = map[string]any{
				"protocol": vm.Display.Protocol,
				"port":     vm.Display.Port,
				"listen":   vm.Display.Listen,
				"password": vm.Display.Password,
			}
		}
		// A VM can carry more than one display device, for example one
		// VNC and one SPICE. The middleware rows list them all. The
		// browser console goes through the /vnc proxy route to the XML
		// display, so it needs a VNC display with a fixed port.
		displays := []map[string]any{}
		if s.vmcfg != nil && vm.ID != 0 {
			if devices, err := s.vmcfg.VMDevices(r.Context(), vm.ID); err == nil {
				displays = displayRows(devices)
			}
		}
		body["displays"] = displays
		// libvirt leaves the VNC password out of the domain XML unless
		// the caller asks for secure info, so the XML password is often
		// empty. The middleware device row carries it: use the row of
		// the same protocol on the same port.
		if d, ok := body["display"].(map[string]any); ok && d["password"] == "" {
			for _, row := range displays {
				if row["protocol"] == vm.Display.Protocol && strconv.Itoa(row["port"].(int)) == vm.Display.Port {
					d["password"] = row["password"]
					break
				}
			}
		}
		_, code, why := s.vncTarget(name)
		// TrueNAS writes the display devices into the libvirt domain when
		// it starts the VM. A VM made by the wizard and not started yet,
		// or a display added since the last start, is in the middleware
		// rows but not in the XML. Show the middleware row, and tell the
		// user that the display takes effect at the next start.
		if vm.Display == nil {
			if row := preferredDisplay(displays); row != nil {
				port := ""
				if p := row["port"].(int); p > 0 {
					port = strconv.Itoa(p)
				}
				body["display"] = map[string]any{
					"protocol": row["protocol"],
					"port":     port,
					"listen":   row["bind"],
					"password": row["password"],
				}
				body["pending"] = true
				if vm.State == "stopped" || vm.State == "" {
					why = "start the VM first: TrueNAS adds the display device to the VM when it starts"
				} else {
					why = "the display device takes effect when the VM starts again: shut the VM down, then start it"
				}
			}
		}
		body["browser"] = code == 0
		body["browserWhy"] = why
		s.writeJSON(w, body)
		return
	}
	http.NotFound(w, r)
}

// preferredDisplay picks the row the console dialog shows first: the
// first VNC row, else the first row. It returns nil for no rows.
func preferredDisplay(rows []map[string]any) map[string]any {
	for _, row := range rows {
		if row["protocol"] == "vnc" {
			return row
		}
	}
	if len(rows) > 0 {
		return rows[0]
	}
	return nil
}

// displayRows turns the middleware DISPLAY devices into the rows the
// console dialog lists.
func displayRows(devices []truenas.VMDevice) []map[string]any {
	rows := []map[string]any{}
	for _, d := range devices {
		if d.Dtype != "DISPLAY" {
			continue
		}
		typ, _ := d.Attributes["type"].(string)
		port, _ := d.Attributes["port"].(float64)
		web := true // the middleware default
		if on, ok := d.Attributes["web"].(bool); ok {
			web = on
		}
		bind, _ := d.Attributes["bind"].(string)
		password, _ := d.Attributes["password"].(string)
		rows = append(rows, map[string]any{
			"device":   d.ID,
			"protocol": strings.ToLower(typ),
			"port":     int(port),
			"web":      web,
			"bind":     bind,
			"password": password,
		})
	}
	return rows
}

// handleRefresh pokes the poll loop for an out-of-band poll. It is a
// debounced nudge, not a command: the channel holds one slot, the poll
// loop drops nudges that arrive too soon after the previous poll, and a
// stuck guest can never turn this into a slow page load.
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if s.nudge != nil {
		select {
		case s.nudge <- struct{}{}:
			_, _ = w.Write([]byte("nudged\n"))
			return
		default:
			_, _ = w.Write([]byte("already nudged\n"))
			return
		}
	}
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	snap := s.cache.Get()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if !snap.Connected {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("libvirt disconnected\n"))
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// logRequests logs at debug only — an auto-refreshing page would otherwise
// write a line every few seconds forever.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.log.Debug("http",
			"method", r.Method,
			"path", r.URL.Path,
			"took", time.Since(start).Round(time.Millisecond),
		)
	})
}
