// Command pademelon serves a dashboard of the VMs running on a TrueNAS
// Scale host.
//
// It connects to libvirt over the host's unix socket and to each VM's
// QEMU guest agent through libvirt.
package main

import (
	// The image is FROM scratch and has no zoneinfo. The embedded copy
	// makes TZ work, which the freeze-task schedules depend on.
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"pademelon/internal/actions"
	"pademelon/internal/clocks"
	"pademelon/internal/imagefetch"
	"pademelon/internal/libvirtsrc"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/scheduler"
	"pademelon/internal/snapshots"
	"pademelon/internal/trimloop"
	"pademelon/internal/truenas"
	"pademelon/internal/web"
)

// The build sets version with -ldflags "-X main.version=<version>".
var version = "dev"

func main() {
	var (
		listen       = flag.String("listen", ":8088", "address to serve the dashboard on")
		socket       = flag.String("socket", "/run/truenas_libvirt/libvirt-sock", "path to the libvirt unix socket")
		interval     = flag.Duration("interval", clocks.DefaultPollInterval, "how often to poll libvirt")
		agentTimeout = flag.Duration("agent-timeout", clocks.DefaultAgentTimeout, "how long to allow one guest agent command, e.g. 5s")
		statsPeriod  = flag.Duration("stats-period", clocks.DefaultStatsPeriod, "how often QEMU refreshes guest balloon stats; 0s shows allocated RAM only")
		concurrency  = flag.Int("concurrency", clocks.DefaultConcurrency, "how many VMs to interrogate at once; 0 = one worker per VM (default)")
		theme        = flag.String("theme", web.DefaultTheme, "default colour theme: "+strings.Join(web.Themes(), ", "))
		authToken    = flag.String("auth-token", "", "token required by private routes (default: $PADAMELON_TOKEN or $PADAMELON_TOKEN_FILE)")
		allowActions = flag.Bool("allow-actions", false, "enable VM action routes (start, shutdown, reboot, force off, pause, resume); requires an auth token (default: $PADAMELON_ALLOW_ACTIONS)")
		truenasHost  = flag.String("truenas-host", "", "TrueNAS middleware websocket host, e.g. 192.168.1.100 (default: $TRUENAS_HOST; empty disables the integration)")
		truenasUser  = flag.String("truenas-user", "", "service account that owns the middleware API key (default: $TRUENAS_USER, else \"pademelon\")")
		truenasKey   = flag.String("truenas-api-key", "", "middleware API key for the service account (default: $TRUENAS_API_KEY or $TRUENAS_API_KEY_FILE)")
		truenasCA    = flag.String("truenas-ca-file", "", "CA bundle to verify the middleware certificate; empty skips verification (TrueNAS ships a self-signed cert)")
		trimSched    = flag.String("trim-schedule", "", "cron line for the global guest trim, e.g. \"0 3 * * 0\"; empty disables (default: $PADAMELON_TRIM_SCHEDULE)")
		imageLAN     = flag.Bool("image-url-allow-lan", false, "let image downloads from a URL connect to private LAN addresses (default: $PADAMELON_IMAGE_URL_ALLOW_LAN)")
		snapAutoRF   = flag.Duration("snapshot-auto-refresh", 0, "how often an open VM panel refetches its snapshot list, e.g. 60s; 0s disables (default: $PADAMELON_SNAPSHOT_AUTO_REFRESH)")
		logLevel     = flag.String("log-level", "info", "debug, info, warn or error (default: $PADAMELON_LOG_LEVEL, then info)")
		logFormat    = flag.String("log-format", "text", "text or json (default: $PADAMELON_LOG_FORMAT, then text)")
		showVersion  = flag.Bool("version", false, "print version and exit")
		healthcheck  = flag.Bool("healthcheck", false, "probe a running instance and exit 0 or 1")
	)
	flag.Parse()

	// libvirt's agent and balloon-stats APIs take whole seconds. A sub-second
	// value would truncate silently (500ms -> 0). Reject it instead of
	// rounding it without telling the user. 0 is special for stats-period
	// only: it disables QEMU's collection timer entirely.
	// A zero or negative interval would make the poll ticker panic.
	if *interval < time.Second {
		fmt.Fprintf(os.Stderr, "pademelon: -interval must be at least 1s, got %s\n", *interval)
		os.Exit(2)
	}
	if *agentTimeout < time.Second {
		fmt.Fprintf(os.Stderr, "pademelon: -agent-timeout must be at least 1s, got %s\n", *agentTimeout)
		os.Exit(2)
	}
	if *statsPeriod != 0 && *statsPeriod < time.Second {
		fmt.Fprintf(os.Stderr, "pademelon: -stats-period must be 0s (disabled) or at least 1s, got %s\n", *statsPeriod)
		os.Exit(2)
	}
	if !web.ValidTheme(*theme) {
		fmt.Fprintf(os.Stderr, "pademelon: unknown theme %q, valid themes: %s\n", *theme, strings.Join(web.Themes(), ", "))
		os.Exit(2)
	}

	// Token resolution: the first source that has a token wins. The file
	// form follows the Docker secrets convention, so the value can stay
	// out of compose files and out of `docker inspect`. A whitespace-only
	// value counts as configured-but-unset. That is a config error, not a
	// silent disable.
	token, tokenSource, err := resolveToken(*authToken)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pademelon: %v\n", err)
		os.Exit(2)
	}

	allowLAN, err := resolveImageURLAllowLAN(*imageLAN)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pademelon: %v\n", err)
		os.Exit(2)
	}

	// The action flag also reads the environment, for compose parity with
	// the token. The binary refuses to start with actions on and no token:
	// actions are buttons that stop VMs. Such buttons never exist
	// unauthenticated, not even with a warning.
	actionsOn, err := resolveAllowActions(*allowActions)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pademelon: %v\n", err)
		os.Exit(2)
	}
	if actionsOn && token == "" {
		fmt.Fprintln(os.Stderr, "pademelon: -allow-actions needs an auth token; generate one with: openssl rand -hex 32")
		os.Exit(2)
	}

	// Middleware resolution follows the same shapes as the token: flag,
	// then environment, then Docker-secrets file. A host without a key is
	// the middleware version of actions without a token: the client cannot
	// authenticate. That is a config error, not a degraded mode.
	truenasAddr := resolveTruenasHost(*truenasHost)
	truenasUsername := resolveTruenasUser(*truenasUser)
	tnKey, tnKeySource, err := resolveTruenasKey(*truenasKey)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pademelon: %v\n", err)
		os.Exit(2)
	}
	if truenasAddr != "" && tnKey == "" {
		fmt.Fprintln(os.Stderr, "pademelon: -truenas-host needs a middleware API key; see documentation/truenas-service-account.md")
		os.Exit(2)
	}

	// The snapshot auto-refresh interval uses the same order: the flag,
	// then the environment. It applies only to open panels, but it has a
	// minimum. The middleware's snapshot queries are slow, and a lower
	// value would keep one running almost all the time.
	snapshotRefresh, err := resolveSnapshotAutoRefresh(*snapAutoRF)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pademelon: %v\n", err)
		os.Exit(2)
	}
	if snapshotRefresh < 0 || (snapshotRefresh > 0 && snapshotRefresh < clocks.SnapshotAutoRefreshFloor) {
		fmt.Fprintf(os.Stderr, "pademelon: -snapshot-auto-refresh must be 0s (disabled) or at least %s, got %s\n",
			clocks.SnapshotAutoRefreshFloor, snapshotRefresh)
		os.Exit(2)
	}

	trimLine, trimEnv, err := resolveTrimSchedule(*trimSched)
	if err != nil {
		fmt.Fprintf(os.Stderr, "pademelon: %v\n", err)
		os.Exit(2)
	}

	if *showVersion {
		fmt.Println("pademelon", version)
		return
	}

	// The image is built FROM scratch, so there is no shell and no curl for
	// a Docker HEALTHCHECK to use. The binary probes itself instead.
	if *healthcheck {
		os.Exit(probe(*listen))
	}

	log, err := newLogger(
		flagOrEnv("log-level", *logLevel, "PADAMELON_LOG_LEVEL"),
		flagOrEnv("log-format", *logFormat, "PADAMELON_LOG_FORMAT"),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pademelon:", err)
		os.Exit(2)
	}
	slog.SetDefault(log)

	log.Info("starting pademelon",
		"version", version,
		"listen", *listen,
		"socket", *socket,
		"interval", *interval,
		"agent_timeout_s", int64(*agentTimeout/time.Second),
		"stats_period_s", int64(*statsPeriod/time.Second),
	)
	if token == "" {
		log.Warn("auth disabled — the dashboard is open to anyone who can reach the listen address")
	} else {
		log.Info("auth enabled; private routes require the token", "token_from", tokenSource, "cookie_days", int64(clocks.SessionCookieMaxAge/(24*time.Hour)))
	}
	if actionsOn {
		log.Info("action routes enabled", "timeout", clocks.ActionTimeout.String())
	} else {
		log.Info("action routes disabled (-allow-actions is off); the dashboard is read-only")
	}

	// The middleware client owns its connection. The background loop
	// below dials, logs in and sends keepalives. The web layer reads
	// its status. The snapshot service uses it for list fetches; that
	// is the one place where a request can start middleware work.
	var truenasClient *truenas.Client
	if truenasAddr != "" {
		tn, err := truenas.New(truenas.Config{
			Host:     truenasAddr,
			Username: truenasUsername,
			APIKey:   tnKey,
			CAFile:   *truenasCA,
			Log:      log,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "pademelon: %v\n", err)
			os.Exit(2)
		}
		truenasClient = tn
		verify := "skipped — TrueNAS ships a self-signed certificate"
		if *truenasCA != "" {
			verify = "verified against " + *truenasCA
		}
		log.Info("TrueNAS middleware integration enabled",
			"host", truenasAddr, "user", truenasUsername, "key_from", tnKeySource, "certificate", verify)
		if *truenasCA == "" {
			// The API key travels in the login. Without a certificate
			// check, a machine that intercepts the LAN traffic can read
			// it, and a tier-3 key controls the whole NAS.
			log.Warn("the TrueNAS certificate is not checked; set -truenas-ca-file to protect the API key")
		}
	}

	cache := model.NewCache()

	// The snapshot service owns the middleware reads. A fetch starts
	// when a panel opens, when you click the refresh button, or when the
	// action layer checks a snapshot id. A fetch never starts on a timer.
	// It fetches for one VM at a time, so the slow queries for each
	// dataset never add together.
	var snapService *snapshots.Service
	if truenasClient != nil {
		snapService = snapshots.New(snapshots.Config{
			Lister: truenasClient,
			Waker:  truenasClient,
			VMs:    func() []model.VM { return cache.Get().VMs },
			Log:    log,
		})
	}

	// All that needs an early poll uses this channel: the refresh
	// button of the web layer, finished action jobs, and agent events.
	// The channel has one slot and does not block. It drops a nudge that
	// comes while another nudge waits, and does not queue it.
	nudge := make(chan struct{}, 1)

	// TrueNAS 27 needs the VM list of the middleware for the VM rows. An
	// early poll after each login puts the rows in place at once.
	var definitions func() []model.VM
	if truenasClient != nil {
		definitions = truenasClient.Definitions
		truenasClient.OnReady(func() {
			select {
			case nudge <- struct{}{}:
			default:
			}
		})
	}

	src := libvirtsrc.New(libvirtsrc.Config{
		Definitions:  definitions,
		Socket:       *socket,
		AgentTimeout: *agentTimeout,
		StatsPeriod:  *statsPeriod,
		Concurrency:  *concurrency,
		Log:          log,
		// Agent lifecycle events poke the same debounced channel: libvirt
		// reports a channel state change, and the poller polls early to
		// confirm it. The poller stays the only writer of the cache. The
		// event is a hint that makes the poller hurry, nothing more.
		Notify: func() {
			select {
			case nudge <- struct{}{}:
			default:
			}
		},
	})
	defer src.Close()

	// Typed nil trap. A *actions.Store type here would put a nil pointer
	// in a non-nil interface when actions are off. Web would then register
	// routes that panic when used. This occurred: capabilities said
	// "actions: true" while the startup log said disabled. The interface
	// type keeps "off" a real nil.
	var actionStore web.ActionSubmitter
	var vmSubmitter web.VMSubmitter  // the create/clone slice, registered with the store
	var sweepStore *actions.Store    // the concrete store, for the fsfreeze sweeps
	var guestJobs web.GuestSubmitter // the password and SSH key jobs
	var taskJobs web.TaskSubmitter   // the snapshot-task jobs; nil without the middleware
	var zvolJobs web.ZvolSubmitter   // the zvol move and destroy jobs; nil without the middleware
	if actionsOn {
		// The action store uses the middleware client for its writes.
		// The freeze, snapshot and thaw sequence is in actions, and the
		// middleware call is behind the interface. The libvirt verbs use
		// the same zone rule. With nil (integration off), the store
		// refuses snapshot jobs at submit time.
		var tnForActions actions.MiddlewareClient
		var tnGuard actions.SnapshotGuard
		if truenasClient != nil {
			tnForActions = truenasClient
			tnGuard = snapService
		}
		// The VM provision job uses the same client behind its own
		// narrow interface; nil (integration off) keeps create and
		// clone jobs refused at submit time.
		var tnProvisioner actions.VMProvisioner
		var tnTasks actions.TaskManager
		var tnMover actions.ZvolMover
		var tnStarter actions.VMStarter
		var startActive func() bool
		if truenasClient != nil {
			tn := truenasClient
			tnProvisioner = tn
			tnTasks = tn
			tnMover = tn
			// Starts go through vm.start when the key may call it, so
			// TrueNAS writes the domain from its device list first.
			tnStarter = tn
			startActive = func() bool {
				st := tn.Status()
				return st.Connected && st.FullAdmin
			}
		}
		store := actions.New(actions.Config{
			Log:          log,
			Snapshot:     cache.Get,
			Conn:         src,
			Nudge:        nudge,
			AgentTimeout: *agentTimeout,
			Truenas:      tnForActions,
			Guard:        tnGuard,
			Provisioner:  tnProvisioner,
			Tasks:        tnTasks,
			Mover:        tnMover,
			Starter:      tnStarter,
			StartActive:  startActive,
		})
		actionStore = store
		vmSubmitter = store
		sweepStore = store
		guestJobs = store
		if truenasClient != nil {
			taskJobs = store
			zvolJobs = store
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if truenasClient != nil {
		go truenasClient.Run(ctx)
	}
	if sweepStore != nil {
		// The startup sweep thaws each guest that is frozen outside a
		// job. That covers a crash, which the marker in memory cannot
		// record. The loop sweep force-thaws each tracked guest that is
		// frozen for longer than FreezeHoldBound.
		go sweepStore.SweepFrozenOnce(ctx)
		go sweepStore.SweepLoop(ctx)
	}

	// The scheduler runs the freeze tasks (disabled in TrueNAS, with a
	// pademelon- naming schema). It needs the action store for the
	// freeze job and a FULL_ADMIN key; it idles while either is missing.
	// Schedules and snapshot names use the container's time zone: set TZ
	// to the NAS's zone.
	var taskRuns web.TaskScheduler
	var tasksSource web.TasksSource
	if truenasClient != nil {
		tasksSource = truenasClient
	}
	if sweepStore != nil && truenasClient != nil {
		tn := truenasClient
		sched := scheduler.New(scheduler.Config{
			Tasks:     tn,
			Snapshots: tn,
			Jobs:      sweepStore,
			VMs:       func() []model.VM { return cache.Get().VMs },
			Active: func() bool {
				st := tn.Status()
				return st.Connected && st.FullAdmin
			},
			Log: log,
		})
		go sched.Run(ctx)
		taskRuns = sched
	}

	// The trim loop trims the running VMs on the global schedule. It
	// needs the action store, so it runs only with actions on. It runs
	// also with no schedule, because a user can set one in the page.
	// TrueNAS keeps that schedule; it wins over PADAMELON_TRIM_SCHEDULE.
	var trimLoop *trimloop.Loop
	if sweepStore != nil {
		var store trimloop.Store
		if truenasClient != nil {
			store = truenasClient
		}
		trimLoop = trimloop.New(trimloop.Config{
			Env:   trimEnv,
			Store: store,
			Jobs:  sweepStore,
			VMs:   func() []model.VM { return cache.Get().VMs },
			Log:   log,
		})
		go trimLoop.Run(ctx)
		if trimEnv != nil {
			log.Info("trim schedule from PADAMELON_TRIM_SCHEDULE", "cron", trimLine, "schedule", schedule.Describe(*trimEnv))
		}
	} else if trimEnv != nil {
		log.Warn("trim schedule ignored: it needs actions on (-allow-actions)")
	}

	go pollLoop(ctx, src, cache, *interval, nudge, log)

	// Typed-nil trap, fourth occurrence: a nil *snapshots.Service inside
	// the web interface would make the snapshot routes panic on use.
	var snapProvider web.SnapshotProvider
	if snapService != nil {
		snapProvider = snapService
	}

	// The settings dialog's dataset list uses the same client, with the
	// same explicit var so "integration off" stays a real nil interface.
	var dsProvider web.DatasetLister
	if truenasClient != nil {
		dsProvider = truenasClient
	}

	// The wizard's three pick lists use the same client, the same
	// explicit-nil pattern.
	var wizProvider web.WizardInventory
	if truenasClient != nil {
		wizProvider = truenasClient
	}

	// The edit dialog reads one VM's config and devices through the same
	// client, with the same explicit-nil pattern.
	var vmCfgProvider web.VMConfigSource
	if truenasClient != nil {
		vmCfgProvider = truenasClient
	}

	// The ISO upload uses the /_upload HTTP endpoint of the same client.
	// The download from a URL streams into the same upload.
	var isoUploader web.ISOUploader
	var imageFetcher web.ImageFetcher
	if truenasClient != nil {
		isoUploader = truenasClient
		imageFetcher = imagefetch.New(imagefetch.Config{Uploader: truenasClient, AllowLAN: allowLAN, Log: log})
		if allowLAN {
			log.Warn("image downloads can connect to private LAN addresses (PADAMELON_IMAGE_URL_ALLOW_LAN)")
		}
	}

	srv := &http.Server{
		Addr: *listen,
		Handler: web.New(web.Config{
			Cache:               cache,
			Log:                 log,
			Theme:               *theme,
			Token:               token,
			Nudge:               nudge,
			Actions:             actionStore,
			Truenas:             truenasClient,
			Snaps:               snapProvider,
			Datasets:            dsProvider,
			Wizard:              wizProvider,
			VMConfig:            vmCfgProvider,
			ISOs:                isoUploader,
			Images:              imageFetcher,
			VMs:                 vmSubmitter,
			Guest:               guestJobs,
			Trim:                trimControl(trimLoop),
			Tasks:               tasksSource,
			TaskJobs:            taskJobs,
			TaskRuns:            taskRuns,
			Zvols:               zvolJobs,
			SnapshotAutoRefresh: snapshotRefresh,
		}).Handler(),
		ReadHeaderTimeout: clocks.HeaderReadTimeout,
		// Closes idle keep-alive connections. Read and write timeouts
		// stay off: ISO uploads and console websockets run for a long
		// time, and the JSON routes cap their bodies themselves.
		IdleTimeout: 2 * time.Minute,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	log.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), clocks.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown", "err", err)
	}
}

// pollLoop polls at once, then at each interval, until ctx is done. A
// nudge on the channel asks for an early poll. The refresh button,
// finished action jobs and agent events all send nudges. The loop drops
// a nudge that comes sooner than clocks.NudgeInterval after the last
// poll. Thus a browser that refreshes quickly, or an agent that starts
// and stops during a guest boot, cannot flood libvirt.
//
// The poll loop reads only libvirt. It does not get the snapshot lists.
// The middleware's queries for each dataset are too slow to repeat on a
// timer; a full round once made every poll use its full time. Thus
// internal/snapshots fetches them only when necessary.
//
// A failed poll does not stop the program. The cache keeps the last good
// data and marks it stale, and the next tick connects again. A libvirtd
// restart or a NAS reboot must never need a restart of this container.
func pollLoop(ctx context.Context, src *libvirtsrc.Source, cache *model.Cache, interval time.Duration, nudge chan struct{}, log *slog.Logger) {
	// A libvirt outage fails each poll in the same way. The loop logs the
	// first failure and each new error at error level, and the repeats at
	// debug level. It logs at info level when a poll works again.
	lastErr := ""
	poll := func() {
		snap, err := src.Poll()
		if err != nil {
			if err.Error() != lastErr {
				log.Error("poll failed; the same error again logs at debug level", "err", err)
			} else {
				log.Debug("poll failed again", "err", err)
			}
			lastErr = err.Error()
			cache.SetError(err)
			return
		}
		if lastErr != "" {
			log.Info("poll works again")
			lastErr = ""
		}
		cache.Set(snap)
	}

	poll()
	last := time.Now()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
			last = time.Now()
		case <-nudge:
			delay := clocks.NudgeInterval - time.Since(last)
			if delay <= 0 {
				poll()
				last = time.Now()
				continue
			}
			// Too soon after the last poll. But do not lose the request,
			// because a finished action needs the poll to see its change.
			// Nudge again at the end of the minimum interval.
			time.AfterFunc(delay, func() {
				select {
				case nudge <- struct{}{}:
				default:
				}
			})
		}
	}
}

// probe asks a running instance whether it is healthy. It returns a
// process exit code: 0 for healthy, 1 for not.
func probe(listen string) int {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pademelon: bad listen address:", err)
		return 1
	}
	// A listen address of ":8088" or "0.0.0.0:8088" means every interface;
	// dial back through loopback.
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}

	client := &http.Client{Timeout: clocks.ProbeTimeout}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, "pademelon:", err)
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "pademelon: unhealthy, HTTP", resp.StatusCode)
		return 1
	}
	return 0
}

// minTokenLen is the shortest auth token Pademelon accepts. The token
// guards full control of the NAS at tier 3.
const minTokenLen = 16

// placeholderToken is the example value in the compose files.
const placeholderToken = "change-me-to-your-generated-token"

// resolveToken gets the auth token from the first place that has one:
//  1. the -auth-token flag
//  2. $PADAMELON_TOKEN
//  3. the file that $PADAMELON_TOKEN_FILE names (the Docker secrets
//     convention).
//
// The source name that it returns is only for the startup log. The log
// never shows the value. A value that you set but that is empty is an
// error, because a typo must not silently turn auth off.
func resolveToken(flagValue string) (token, source string, err error) {
	switch {
	case flagValue != "":
		token, source = flagValue, "flag"
	case os.Getenv("PADAMELON_TOKEN") != "":
		token, source = os.Getenv("PADAMELON_TOKEN"), "environment"
	case os.Getenv("PADAMELON_TOKEN_FILE") != "":
		path := os.Getenv("PADAMELON_TOKEN_FILE")
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", "", fmt.Errorf("reading PADAMELON_TOKEN_FILE: %w", err)
		}
		token, source = strings.TrimSpace(string(raw)), "file "+path
	}
	// A short token, or the placeholder from the example compose file,
	// is a password that anyone can guess or read on GitHub.
	if token != "" && (len(token) < minTokenLen || token == placeholderToken) {
		return "", "", fmt.Errorf("the auth token must be at least %d characters and not the example value; generate one with: openssl rand -hex 32", minTokenLen)
	}
	if strings.TrimSpace(token) == "" && (flagValue != "" ||
		os.Getenv("PADAMELON_TOKEN") != "" || os.Getenv("PADAMELON_TOKEN_FILE") != "") {
		return "", "", fmt.Errorf("auth token is configured but empty; generate one with: openssl rand -hex 32")
	}
	return token, source, nil
}

// resolveAllowActions combines the -allow-actions flag with the
// PADAMELON_ALLOW_ACTIONS environment variable, as for the token in
// compose. A bad value is an error, not a silent false. An empty token
// that you set is also an error.
func resolveAllowActions(flagValue bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv("PADAMELON_ALLOW_ACTIONS"))
	if raw == "" {
		return flagValue, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("PADAMELON_ALLOW_ACTIONS is %q, want a boolean (true/false/1/0)", raw)
	}
	return v, nil
}

// resolveImageURLAllowLAN reads the flag, then
// $PADAMELON_IMAGE_URL_ALLOW_LAN. A bad value is an error, not a silent
// false.
func resolveImageURLAllowLAN(flagValue bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv("PADAMELON_IMAGE_URL_ALLOW_LAN"))
	if raw == "" {
		return flagValue, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("PADAMELON_IMAGE_URL_ALLOW_LAN is %q, want a boolean (true/false/1/0)", raw)
	}
	return v, nil
}

// resolveTruenasHost gets the middleware address: the flag, then
// $TRUENAS_HOST. Empty means that the integration is off. That is the
// only empty value in the middleware configuration that is not an
// error, because "off" is a valid choice and "incomplete" is not.
func resolveTruenasHost(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	return strings.TrimSpace(os.Getenv("TRUENAS_HOST"))
}

// resolveTruenasUser picks the service account name: flag, then
// $TRUENAS_USER, then the documented default.
func resolveTruenasUser(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if env := strings.TrimSpace(os.Getenv("TRUENAS_USER")); env != "" {
		return env
	}
	return "pademelon"
}

// resolveTruenasKey gets the middleware API key in the same order as the
// auth token:
//  1. the flag
//  2. $TRUENAS_API_KEY
//  3. the file that $TRUENAS_API_KEY_FILE names (the Docker secrets
//     convention).
//
// The source is only for the startup log. The log never shows the value.
// An empty value that you set is an error, as for the auth token.
func resolveTruenasKey(flagValue string) (key, source string, err error) {
	switch {
	case flagValue != "":
		key, source = flagValue, "flag"
	case os.Getenv("TRUENAS_API_KEY") != "":
		key, source = os.Getenv("TRUENAS_API_KEY"), "environment"
	case os.Getenv("TRUENAS_API_KEY_FILE") != "":
		path := os.Getenv("TRUENAS_API_KEY_FILE")
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", "", fmt.Errorf("reading TRUENAS_API_KEY_FILE: %w", err)
		}
		key, source = strings.TrimSpace(string(raw)), "file "+path
	}
	if strings.TrimSpace(key) == "" && (flagValue != "" ||
		os.Getenv("TRUENAS_API_KEY") != "" || os.Getenv("TRUENAS_API_KEY_FILE") != "") {
		return "", "", fmt.Errorf("middleware API key is configured but empty; see documentation/truenas-service-account.md")
	}
	return key, source, nil
}

// resolveSnapshotAutoRefresh picks the open-panel snapshot refresh
// interval: the flag, then $PADAMELON_SNAPSHOT_AUTO_REFRESH. Zero
// (disabled) is a legitimate choice; a malformed value is an error, the
// same strictness as every other flag+env pair.
func resolveSnapshotAutoRefresh(flagValue time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv("PADAMELON_SNAPSHOT_AUTO_REFRESH"))
	if raw == "" {
		return flagValue, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("PADAMELON_SNAPSHOT_AUTO_REFRESH is %q, want a duration (e.g. 60s, 0s to disable)", raw)
	}
	return v, nil
}

// flagOrEnv returns the value of a flag that the command line sets. If
// the command line does not set it, the function returns the environment
// variable. If that is empty too, it returns the default of the flag.
func flagOrEnv(name, value, env string) string {
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	if !set {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
	}
	return value
}

// newLogger makes the logger. The level and the format do not depend on
// case, so DEBUG and debug are the same.
func newLogger(level, format string) (*slog.Logger, error) {
	level = strings.ToLower(strings.TrimSpace(level))
	format = strings.ToLower(strings.TrimSpace(format))
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "info":
		lv = slog.LevelInfo
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		return nil, fmt.Errorf("unknown log level %q: use debug, info, warn or error", level)
	}

	opts := &slog.HandlerOptions{Level: lv}
	switch format {
	case "text":
		return slog.New(slog.NewTextHandler(os.Stdout, opts)), nil
	case "json":
		return slog.New(slog.NewJSONHandler(os.Stdout, opts)), nil
	default:
		return nil, fmt.Errorf("unknown log format %q: use text or json", format)
	}
}

// resolveTrimSchedule reads the trim schedule of the configuration:
// the flag, then $PADAMELON_TRIM_SCHEDULE. Empty means none. A bad cron
// line is an error at startup.
func resolveTrimSchedule(flagValue string) (string, *schedule.Schedule, error) {
	line := strings.TrimSpace(flagValue)
	if line == "" {
		line = strings.TrimSpace(os.Getenv("PADAMELON_TRIM_SCHEDULE"))
	}
	if line == "" {
		return "", nil, nil
	}
	sched, err := schedule.ParseCron(line)
	if err != nil {
		return "", nil, fmt.Errorf("trim schedule %q: %w", line, err)
	}
	if err := trimloop.Check(sched); err != nil {
		return "", nil, fmt.Errorf("trim schedule %q: %w", line, err)
	}
	return line, &sched, nil
}

// trimControl gives the web layer the trim loop, or nil without one. A
// nil *trimloop.Loop in the interface would not compare equal to nil.
func trimControl(l *trimloop.Loop) web.TrimControl {
	if l == nil {
		return nil
	}
	return l
}
