// Package web serves the dashboard.
//
// The read tier is GET only and needs no login. Every read handler reads
// from the cache. Nothing in a request ever reaches libvirt: the poller
// collects, and the handlers serve. /api/vm/{name}/xml and
// /api/vm/{name}/display have a domain name in the URL. Both serve the
// poller's copy: the raw XML and the parsed console. Both give 404 for a
// name that the poller did not report. Thus the rule "domain names never
// come from a URL" still applies where it is important. POST
// /api/refresh asks the poll loop for an early poll through a channel
// with a minimum interval. The loop decides when to poll libvirt, not
// the request.
//
// The middleware snapshot list is the one exception, on purpose. It costs
// too much to collect on a timer. Thus /api/vm/{name}/snapshots?force=1
// starts a fetch (internal/snapshots), and POST /api/refresh-snapshots
// fetches for every VM, one at a time. The handler never waits for the
// middleware. It returns the list that it holds, and says "fetching"
// until the fetch is done.
//
// A private tier (see auth.go) is behind a static token. The server
// registers it only when you set a token.
package web

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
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

// themePlaceholder is the attribute value in the <html> tag of
// index.html. The server replaces it with the configured default theme.
// It has quotes, and the CSS selectors in the page have none on purpose.
// Thus this string matches the tag and nothing else.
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
	guest    GuestSubmitter
	images   ImageFetcher
	trim     TrimControl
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
	SubmitSnapshot(domain, name string) (*actions.Job, error)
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

// SnapshotProvider is the part of the snapshot service that the web
// layer uses. It gets the list of one VM, and refreshes all lists.
// Nil means that the middleware integration is off. This is the
// one exception to "handlers never start work", on purpose. A snapshot
// request starts a middleware fetch, because the list costs too much to
// collect on a timer (documentation/snapshots.md, "The snapshot list").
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

// WizardInventory is the middleware data that the create wizard
// fetches when it opens. It gives the VMs for the clone list, the
// bridge choices, and the ISO files in the image location. Nil
// means that the middleware integration is off.
type WizardInventory interface {
	VMs(ctx context.Context) ([]truenas.VMRow, error)
	NicAttachChoices(ctx context.Context) ([]string, error)
	ISOs(ctx context.Context, dataset string) ([]string, error)
	// DiskImages lists the disk image files (.img, .qcow2, ...) that
	// a new disk can start from.
	DiskImages(ctx context.Context, dataset string) ([]truenas.DiskImage, error)
	// VirtualSize gives the disk size of a disk image in bytes.
	VirtualSize(ctx context.Context, dataset, name string) (int64, error)
}

// VMSubmitter is the create/clone slice of the actions store,
// behind the same token and CSRF locks as every other write. Nil
// keeps the create route unregistered.
type VMSubmitter interface {
	SubmitCreateVM(opts actions.CreateVMOpts) (*actions.Job, error)
	SubmitCloneVM(sourceID int, name string, disks map[string]string) (*actions.Job, error)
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

// VMConfigSource is the set of middleware reads that the edit dialog
// needs beyond the wizard's lists: one VM's config and its device
// rows. Nil keeps the config route's "integration off" answer.
type VMConfigSource interface {
	VMGet(ctx context.Context, id int) (truenas.VMInstance, error)
	VMDevices(ctx context.Context, id int) ([]truenas.VMDevice, error)
}

// ISOUploader streams one image file (an ISO or a disk image) into the
// image location. Nil keeps the upload route unregistered.
type ISOUploader interface {
	UploadImage(ctx context.Context, dataset, name string, size int64, body io.Reader) error
}

// Config is all that New needs. A field with its zero value has a safe
// default:
//   - An empty theme gives the default theme.
//   - An empty token turns auth off.
//   - A nil Actions turns every action route off.
//   - A nil Truenas means that the middleware integration is off.
//   - A zero SnapshotAutoRefresh turns the auto refresh of the panel off.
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
	// Guest is the job store for the guest password and SSH key jobs.
	// Nil turns those routes off.
	Guest GuestSubmitter
	// Trim is the trim loop: its schedule, and the save of a new one.
	// Nil means that actions are off, so no trim loop runs.
	Trim     TrimControl
	VMConfig VMConfigSource
	ISOs     ISOUploader
	// Images downloads images from a URL. Nil turns the download
	// routes off.
	Images   ImageFetcher
	Tasks    TasksSource
	TaskJobs TaskSubmitter
	TaskRuns TaskScheduler
	Zvols    ZvolSubmitter

	// SnapshotAutoRefresh is how often an open panel fetches its
	// snapshot list again. The capabilities route tells the page. Zero
	// turns the timer off. The panel still fetches when it opens and
	// when you click the refresh button.
	SnapshotAutoRefresh time.Duration
}

// New returns a Server that reads from the cache. The theme is the
// default colour theme for a browser that did not pick a theme. Check it
// with ValidTheme before the call. An empty token turns auth off, and the
// server does not register the private tier. Nudge is the channel that
// the refresh route uses; nil turns the nudge off. Actions is the store
// of action jobs. With nil, the server registers no action route, so a
// read-only deployment stays read-only.
func New(cfg Config) *Server {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Theme == "" {
		cfg.Theme = DefaultTheme
	}
	// A typed nil pointer, for example a nil *Store in the interface, is
	// a known Go trap. The interface is not nil, so the routes register,
	// and a call through them panics. This occurred in production. Thus
	// treat a submitter with a nil value as off. The same guard covers
	// the middleware client, which main holds as a *truenas.Client.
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
		guest:    cfg.Guest,
		images:   cfg.Images,
		trim:     cfg.Trim,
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
	mux.Handle("GET /api/image/virtual-size", s.fullAdmin(http.HandlerFunc(s.handleVirtualSize)))
	mux.Handle("GET /api/tasks", s.fullAdmin(http.HandlerFunc(s.handleTasks)))
	mux.HandleFunc("GET /console", s.handleConsole)
	mux.HandleFunc("GET /i18n.js", handleI18nJS)
	mux.Handle("GET /novnc/", http.StripPrefix("/novnc/", http.FileServer(http.FS(novncSub))))
	if s.isos != nil {
		if s.auth.token != "" {
			mux.Handle("POST /api/iso/upload", s.requireToken(csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleISOUpload)))))
		} else {
			mux.Handle("POST /api/iso/upload", csrfGuard(s.fullAdmin(http.HandlerFunc(s.handleISOUpload))))
		}
	}
	// The display route carries the VNC password, so it is in the token
	// tier when you set a token. Without a token, the deployment is open
	// by design, for a LAN (see documentation/access.md). The raw XML route carries
	// the same password to the same people. The console proxy reaches
	// the VNC port that the display route shows, so it is in the same
	// tier.
	if s.auth.token != "" {
		mux.Handle("GET /api/vm/{name}/display", s.requireToken(s.fullAdmin(http.HandlerFunc(s.handleVMDisplay))))
		mux.Handle("GET /api/vm/{name}/vnc", s.requireToken(s.fullAdmin(http.HandlerFunc(s.handleVNCProxy))))
	} else {
		mux.Handle("GET /api/vm/{name}/display", s.fullAdmin(http.HandlerFunc(s.handleVMDisplay)))
		mux.Handle("GET /api/vm/{name}/vnc", s.fullAdmin(http.HandlerFunc(s.handleVNCProxy)))
	}
	// The config route carries the device attributes, with the
	// display password. Thus it uses the same tier as the display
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
	s.registerGuestRoutes(mux)
	s.registerImageRoutes(mux)
	s.registerTrimRoutes(mux)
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

// securityHeaders sets the headers of every reply. Other sites must not
// put the page in a frame, because the page has buttons that destroy
// data. The browser must not guess MIME types, and must not send a
// referrer to other sites.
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

// tier tells the integration tier (see documentation/access.md): 1 without the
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

// fullAdmin guards a tier-3 route. If the middleware is on and the key
// does not have FULL_ADMIN, the route answers 403 with the reason. Thus
// the guard does not depend on a hidden button in the page. If the
// middleware is off, main does not connect the tier-3 providers, and
// each route gives its own "integration is off" answer.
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
	// The mux pattern "GET /" matches every path. Send each path other
	// than / to a 404, and do not serve the page for it.
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	// The page varies with the language cookie and Accept-Language.
	w.Header().Set("Vary", "Cookie, Accept-Language")
	page := bytes.ReplaceAll(indexHTML,
		[]byte(themePlaceholder),
		[]byte(`data-theme="`+s.theme+`"`))
	_, _ = w.Write(localize(page, requestLanguage(r)))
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

// handleVMXML serves the raw domain XML of one VM. The XML comes from the
// cache, because the poller fetched it in its last poll. Thus a request
// never reaches libvirt. A domain that the poller did not report gets a
// 404, so a guessed name gets nothing.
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

// handleVMDisplay serves the console device of one VM from the cache:
// the protocol, the port, the listen address and the VNC password. No
// other read route carries the password; /api/vms leaves it out. Thus
// this route is behind the token when you set one. Without a token, the
// deployment is open by design, for a LAN (see documentation/access.md). The raw XML
// route carries the same password to the same people. The body names
// each field and does not marshal the struct. Thus you can see here why
// /api/vms has no password: the code shows it, not a struct tag.
func (s *Server) handleVMDisplay(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	for _, vm := range s.cache.Get().VMs {
		if vm.Domain != name {
			continue
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		// running lets the console stop its reconnect tries when the VM
		// stops.
		body := map[string]any{"domain": name, "display": nil, "running": vm.Running}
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
		// it starts the VM. Thus some displays are in the middleware rows
		// but not in the XML. Examples are the display of a new VM that did
		// not start, and a display added after the last start. Show the
		// middleware row, and tell the user that the display works after
		// the next start.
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

// handleRefresh asks the poll loop for an extra poll. It is a nudge, not
// a command. The channel holds one slot. The poll loop drops a nudge that
// comes too soon after the last poll. A stuck guest can never make the
// page load slowly through this route.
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

// logRequests logs at debug level. It logs each request that can change
// something (not GET or HEAD) and each request that fails (status 400 or
// more). It does not log a successful read. The page asks for /api/vms
// every 1.5s and the healthcheck asks every 30s, so a line for each read
// hides the lines that matter.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		if read && status < 400 {
			return
		}
		s.log.Debug("http",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"took", time.Since(start).Round(time.Millisecond),
		)
	})
}

// statusRecorder keeps the status code of a response for the log. Unwrap
// lets http.ResponseController reach the real writer, and Hijack and
// Flush pass through, so the console websocket still works.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("the response writer cannot hijack")
	}
	if r.status == 0 {
		r.status = http.StatusSwitchingProtocols
	}
	return h.Hijack()
}
