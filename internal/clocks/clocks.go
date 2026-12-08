// Package clocks is the single source of truth for every timer Pademelon
// runs on. The "Timers and refresh rates" table in README2.md is the human
// view of everything here; add a new clock to both or neither.
//
// There are two families:
//
//   - Freshness controls set how up to date the data is. They are
//     user-facing and flag-configurable; the constants here are the flag
//     defaults.
//   - Failure bounds cap how long one bad thing can stall the process.
//     They are operational constants, deliberately not flags.
package clocks

import "time"

// Freshness defaults. Each backs a flag: -interval, -agent-timeout and
// -stats-period.
const (
	// DefaultPollInterval is how often the poller queries libvirt. It is
	// also the CPU sampling window — CPU% is measured across consecutive
	// polls, so the first poll always says "measuring…".
	DefaultPollInterval = 30 * time.Second

	// DefaultAgentTimeout is how long one guest agent command may take.
	DefaultAgentTimeout = 5 * time.Second

	// DefaultStatsPeriod is how often QEMU re-collects balloon stats inside
	// each guest. 0 disables the collection timer.
	DefaultStatsPeriod = 10 * time.Second

	// DefaultConcurrency is the -concurrency default: 0 means auto — one
	// worker per VM, so a poll interrogates every guest in a single wave
	// instead of arbitrary waves of 8. A positive value caps that, for a
	// very large fleet or slow storage.
	DefaultConcurrency = 0
)

// UIRefresh is how often the browser re-fetches /api/vms. The real value
// lives as REFRESH_MS in internal/web/index.html — the page is embedded
// statically and cannot read Go constants — so this constant mirrors it and
// TestUIRefreshMatchesEmbeddedHTML in the web package fails if the two drift
// apart.
//
// It should stay far below DefaultPollInterval: the page re-reads cached
// data, so refreshing faster than the poll just makes the UI feel live.
const UIRefresh = 1500 * time.Millisecond

// Auth bounds. The token is compared on every request; these shape the
// browser-facing side of that. Deliberately not flags.
const (
	// SessionCookieMaxAge is how long the pademelon_session cookie stays
	// valid in the browser. The cookie value is the token itself, so token
	// rotation invalidates every issued cookie immediately. This constant
	// only controls how often a human must re-enter the token. It must
	// outlive a typical browser session, or the "stay logged in" promise
	// is false.
	SessionCookieMaxAge = 30 * 24 * time.Hour

	// AuthBackoffBase is the delay after the first failed token attempt.
	// Backoff doubles per consecutive failure.
	AuthBackoffBase = 500 * time.Millisecond

	// AuthBackoffMax caps the failed-attempt delay. It must stay low enough
	// that a legitimate user who mistypes the token a few times is not
	// locked out for minutes, and high enough that a brute-forcer gains
	// nothing from repeated attempts.
	AuthBackoffMax = 30 * time.Second
)

// BalloonStaleAfter is how old balloon stats may be before libvirtsrc stops
// trusting them and falls back to "allocated". A live guest refreshes them
// on every query, so anything much older means the virtio_balloon driver in
// the guest stopped answering. QEMU then returns an old reading.
//
// It must stay well above the stats period: at poll time a reading is
// roughly one to two collection periods old. libvirtsrc.New therefore
// warns at startup when -stats-period gets within 2× of this threshold.
const BalloonStaleAfter = 5 * time.Minute

// Failure bounds — deliberately not flags. One comment each, saying what
// breaks if the value moves.
const (
	// ProbeTimeout is the HTTP client timeout for the binary's self-probe
	// (the Dockerfile's HEALTHCHECK runs `/pademelon -healthcheck`). It must
	// stay shorter than the HEALTHCHECK --timeout in the Dockerfile, or
	// Docker fails checks that would otherwise pass.
	// TestDockerfileHealthcheckTimeoutExceedsProbe in cmd/pademelon
	// enforces that ordering.
	ProbeTimeout = 3 * time.Second

	// HeaderReadTimeout caps how long the HTTP server waits for request
	// headers, so a slow client cannot hold a connection open forever.
	HeaderReadTimeout = 10 * time.Second

	// ShutdownTimeout is how long graceful shutdown waits for in-flight
	// requests before it returns.
	ShutdownTimeout = 5 * time.Second

	// NudgeInterval is the minimum gap between poll nudges. The refresh
	// button (and, in a later phase, a just-finished action) asks the poll
	// loop for an out-of-band poll through a debounced channel. A nudge
	// that arrives sooner than this after the previous poll is dropped, so
	// a browser that refreshes rapidly cannot flood libvirt.
	NudgeInterval = 5 * time.Second

	// ActionTimeout is the hard wall-clock bound for one submitted action.
	// Most verbs answer in well under a second; the known slow case is
	// libvirt's own agent-mode shutdown, which blocked ~58s against a real
	// Windows guest. The timeout abandons the job (marked timeout) rather
	// than the request — the underlying libvirt call finishes on its own,
	// and the next poll tells the truth about the guest either way.
	ActionTimeout = 10 * time.Second

	// JobRetention is how long finished jobs stay in the registry before
	// the lazy sweep drops them. Long enough to audit what happened over a
	// working session; short enough that the map cannot grow without bound.
	JobRetention = time.Hour

	// RebootTimeout bounds the wait phase of a reboot job: after the
	// shutdown request, the job polls the guest state until it is actually
	// off before starting it again. Real guests vary wildly here — a
	// Windows guest once sat "in shutdown" for two whole minutes — so the
	// bound is generous. A job that exceeds it ends as timeout with
	// instructions rather than leaving a half-rebooted VM.
	RebootTimeout = 3 * time.Minute

	// ShutdownRetryInterval is how often the wait-for-stopped loop
	// re-sends the shutdown request. Some guests ignore the first one —
	// an Alpine test guest needed a second command — and without the
	// retry the job would sit out the whole wait bound before giving up.
	// Must stay well above the 2s state-poll gap and well under
	// RebootTimeout.
	ShutdownRetryInterval = 20 * time.Second
)

// TrueNAS middleware bounds (internal/truenas). The client runs on its own
// background loop — dial, login, keepalive — and these bound each part of
// it. Deliberately not flags: a homelab NAS that needs different values
// here has bigger problems.
const (
	// MiddlewareTimeout caps one middleware request, dial included. It
	// must be generous enough for login plus version on a busy NAS, short
	// enough that a stuck middleware cannot hold the loop forever.
	MiddlewareTimeout = 10 * time.Second

	// MiddlewareKeepalive is how often the background loop proves the
	// connection alive with core.ping. It is what keeps the status line
	// truthful: without it, a silently dropped socket would keep saying
	// "connected" until the next real call fails.
	MiddlewareKeepalive = 60 * time.Second

	// MiddlewareReconnectBackoff is the pause between reconnect attempts
	// after a failure. The client retries patiently during a NAS reboot
	// instead of in a tight loop; the next successful dial cancels the
	// wait.
	MiddlewareReconnectBackoff = 30 * time.Second

	// MiddlewareRetryFloor is the minimum pause before reconnecting after
	// a live connection dies — short, so a transient close costs seconds
	// not the full backoff, but long enough that a server which closes
	// every connection immediately cannot drive a rapid retry loop.
	MiddlewareRetryFloor = 5 * time.Second

	// SnapshotFetchBudget bounds one VM's whole snapshot fetch: every
	// per-dataset query the middleware answers for that VM, sequential,
	// each already capped by MiddlewareTimeout. Fetches are on demand
	// (panel open, refresh button), one VM at a time; the budget stops a
	// stuck middleware from holding the slot forever.
	SnapshotFetchBudget = 30 * time.Second

	// SnapshotRefetchFloor is the minimum gap between two middleware
	// fetches for the same VM. A force request (panel open, refresh
	// button) inside the floor serves the cached copy, so rapid
	// open/close cycles and multiple tabs cannot hammer the middleware
	// with its expensive per-dataset queries.
	SnapshotRefetchFloor = 5 * time.Second

	// SnapshotConnectGrace is how long a fetch waits for the middleware
	// connection to come back after poking it with Wake. A fresh dial
	// takes well under a second; the grace turns "open the panel right
	// after a dropout" from one failed fetch into one short wait.
	SnapshotConnectGrace = 3 * time.Second

	// SnapshotAutoRefreshFloor is the smallest interval the
	// -snapshot-auto-refresh flag accepts. The flag refetches open
	// panels only, but a value this low would still drive the
	// middleware's expensive queries continuously; below it, refuse.
	SnapshotAutoRefreshFloor = 30 * time.Second

	// SnapshotActionTimeout is the hard bound for one snapshot job: the
	// freeze, one middleware create per disk dataset, and the thaw. The
	// freeze itself is quick on a healthy guest; the bound is generous so
	// that a busy guest still answers fsfreeze after it syncs its disks.
	// The thaw/resume still runs even when the job times out — the
	// goroutine finishes its sequence.
	SnapshotActionTimeout = 90 * time.Second

	// ProvisionTimeout is the hard bound for one VM create or clone
	// job. Each middleware call in the sequence is bounded by
	// MiddlewareTimeout, but zvol provisioning on a busy HDD pool can
	// be slow, and the job is a whole sequence of calls. Like the
	// snapshot bound: a timed-out job keeps running its sequence in
	// the background — the poller reports what actually landed.
	ProvisionTimeout = 120 * time.Second

	// ZvolMoveTimeout bounds a zvol move. A copy to another pool sends
	// the whole disk and its snapshots, which can take hours.
	ZvolMoveTimeout = 24 * time.Hour

	// VMStartTimeout bounds one start through the middleware. TrueNAS
	// writes the domain and checks the devices and the memory first, so
	// a start takes longer than a libvirt start.
	VMStartTimeout = 60 * time.Second

	// ISOUploadTimeout bounds one ISO upload end to end: the
	// multipart stream to the NAS plus the middleware's filesystem
	// job wait. A multi-gigabyte installer over a slow LAN link sits
	// well inside it; a value below the biggest real ISO would kill
	// uploads mid-file.
	ISOUploadTimeout = time.Hour

	// FreezeHoldBound is how long a guest may stay frozen between the
	// freeze and thaw of one snapshot job before the sweep force-thaws
	// it. A frozen guest is a hung guest. This bound is a second guard
	// behind the job's own guaranteed thaw: if the thaw step sticks or
	// the process loses track, the sweep unfreezes within one bound.
	FreezeHoldBound = 60 * time.Second
)
