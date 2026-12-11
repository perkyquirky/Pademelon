// Package clocks is the single source of truth for every timer Pademelon
// runs on. The "Timers" tables in documentation/configuration.md are the
// human view of everything here; add a new clock to both or neither.
//
// There are two families:
//
//   - Freshness controls set how up to date the data is. They are
//     user-facing and flag-configurable; the constants here are the flag
//     defaults.
//   - Failure bounds cap how long one bad thing can stall the process.
//     They are operational constants, not flags, on purpose.
package clocks

import "time"

// Freshness defaults. Each backs a flag: -interval, -agent-timeout and
// -stats-period.
const (
	// DefaultPollInterval is how often the poller queries libvirt. It is
	// also the CPU sample window. The poller calculates CPU% between two
	// polls, so the first poll always shows "measuring".
	DefaultPollInterval = 30 * time.Second

	// DefaultAgentTimeout is how long one guest agent command may take.
	DefaultAgentTimeout = 5 * time.Second

	// DefaultStatsPeriod is how often QEMU re-collects balloon stats inside
	// each guest. 0 disables the collection timer.
	DefaultStatsPeriod = 10 * time.Second

	// DefaultConcurrency is the default of -concurrency. 0 means one
	// worker for each VM, so a poll queries every guest at the same time,
	// not in groups of 8. A positive value sets a limit, for a very large
	// number of VMs or for slow storage.
	DefaultConcurrency = 0
)

// UIRefresh is how often the browser fetches /api/vms again. The real
// value is REFRESH_MS in internal/web/index.html. The page is a static
// embedded file and cannot read Go constants. Thus this constant copies
// the value, and TestUIRefreshMatchesEmbeddedHTML in the web package
// fails if the two are different.
//
// Keep it much lower than DefaultPollInterval. The page reads the cached
// data again, so a refresh faster than the poll only makes the UI feel
// live.
const UIRefresh = 1500 * time.Millisecond

// Auth limits. The server compares the token on every request. These
// values control the browser side of that check. They are not flags, on
// purpose.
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

	// AuthBackoffMax is the maximum delay after failed attempts. It must
	// be low, so that a real user who types the token wrong a few times
	// does not wait for minutes. It must also be high, so that an
	// attacker who tries many tokens gets no advantage.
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

// Failure limits. They are not flags, on purpose. Each comment tells what
// breaks if the value changes.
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

	// NudgeInterval is the minimum time between poll nudges. The refresh
	// button and a finished action ask the poll loop for an extra poll
	// through a channel. The loop drops a nudge that comes sooner than
	// this after the last poll. Thus a browser that refreshes quickly
	// cannot flood libvirt.
	NudgeInterval = 5 * time.Second

	// ActionTimeout is the hard time limit for one submitted action. Most
	// verbs answer in much less than a second. The known slow case is
	// libvirt's own agent-mode shutdown, which blocked for about 58s on a
	// real Windows guest. At the limit, the store marks the job as a
	// timeout and stops its wait. The libvirt call finishes on its own, and
	// the next poll shows the real state of the guest.
	ActionTimeout = 10 * time.Second

	// ForceOffTimeout is the time limit for a force off. libvirt kills
	// QEMU with SIGTERM, then sends SIGKILL after 10s. It stops its wait
	// after 40s, plus 2s for each host device, and then returns "Failed
	// to terminate process". Thus the limit must be longer than 40s, or a
	// normal slow kill shows as a timeout. 60s covers 10 host devices.
	// (virProcessKillPainfullyDelay and qemuProcessKill in libvirt.)
	ForceOffTimeout = 60 * time.Second

	// AbandonedCallBound is the longest time that a libvirt call, which a
	// job abandoned at its time limit, blocks new actions on its VM.
	// After this time the store accepts new actions again, also if the
	// call never returns.
	AbandonedCallBound = 10 * time.Minute

	// InspectBudget is how long one poll waits for the libvirt calls of
	// one VM. A VM that does not answer in this time shows as "not
	// responding", and the poll returns with the data of the other VMs.
	// libvirt waits 30s for the lock of a busy domain, so a call on a
	// stuck domain can take that long. The budget is shorter, so the
	// dashboard does not stop. A slow guest agent does not count: its
	// calls have their own limit, -agent-timeout.
	InspectBudget = 20 * time.Second

	// SlowPoll is the time after which the poller logs a warning: for
	// one VM that took this long, and for a whole poll that took this
	// long. A healthy poll takes some milliseconds.
	SlowPoll = 5 * time.Second

	// JobRetention is how long finished jobs stay in the registry before
	// the lazy sweep drops them. Long enough to audit what happened over a
	// working session; short enough that the map cannot grow without bound.
	JobRetention = time.Hour

	// RebootTimeout limits the wait phase of a reboot job. After the
	// shutdown request, the job polls the guest state until the guest is
	// off. Then it starts the guest again. Real guests are very different
	// here: a Windows guest stayed "in shutdown" for two minutes. Thus the
	// limit is long. A job that goes past it ends as a timeout with
	// instructions, and does not leave a half-rebooted VM.
	RebootTimeout = 3 * time.Minute

	// ShutdownRetryInterval is how often the loop that waits for the stop
	// sends the shutdown request again. Some guests ignore the first one;
	// an Alpine test guest needed a second command. Without the retry, the
	// job would wait for the full limit and then stop. Keep it much higher
	// than the 2s state poll and much lower than RebootTimeout.
	ShutdownRetryInterval = 20 * time.Second
)

// TrueNAS middleware limits (internal/truenas). The client runs on its own
// background loop, which dials, logs in and sends keepalives. These values
// limit each part. They are not flags, on purpose. A home lab NAS that
// needs different values here has larger problems.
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

	// MiddlewareRetryFloor is the minimum pause before a reconnect after
	// a live connection dies. It is short, so a short outage costs seconds
	// and not the full backoff. It is long enough that a server that
	// closes every connection at once cannot cause a fast retry loop.
	MiddlewareRetryFloor = 5 * time.Second

	// SnapshotFetchBudget bounds one VM's whole snapshot fetch: every
	// per-dataset query the middleware answers for that VM, sequential,
	// each already capped by MiddlewareTimeout. Fetches are on demand
	// (panel open, refresh button), one VM at a time; the budget stops a
	// stuck middleware from holding the slot forever.
	SnapshotFetchBudget = 30 * time.Second

	// SnapshotRefetchFloor is the minimum time between two middleware
	// fetches for the same VM. A force request inside this time gets the
	// cached copy, for example from a panel that opens or the refresh
	// button. Thus fast open and close cycles and many tabs cannot flood
	// the middleware with its slow queries for each dataset.
	SnapshotRefetchFloor = 5 * time.Second

	// SnapshotConnectGrace is how long a fetch waits for the middleware
	// connection after it calls Wake. A new dial takes much less than a
	// second. Thus a panel that opens directly after a dropout gets a
	// short wait, not a failed fetch.
	SnapshotConnectGrace = 3 * time.Second

	// SnapshotAutoRefreshFloor is the smallest interval the
	// -snapshot-auto-refresh flag accepts. The flag refetches open
	// panels only, but a value this low would still drive the
	// middleware's expensive queries continuously; below it, refuse.
	SnapshotAutoRefreshFloor = 30 * time.Second

	// SnapshotActionTimeout is the hard limit for one snapshot job: the
	// freeze, one middleware create for each disk dataset, and the thaw.
	// The freeze is quick on a good guest. The limit is long, so that a busy
	// guest can answer fsfreeze after it syncs its disks. The thaw or the
	// resume still runs after a timeout, because the goroutine finishes its
	// sequence.
	SnapshotActionTimeout = 90 * time.Second

	// ProvisionTimeout is the hard limit for one VM create or clone
	// job. MiddlewareTimeout limits each middleware call in the job.
	// But a new zvol on a busy HDD pool can be slow, and the job is a
	// sequence of calls. As with the snapshot limit, a timed-out job
	// continues its sequence in the background. The poller reports
	// the result.
	ProvisionTimeout = 120 * time.Second

	// ZvolMoveTimeout bounds a zvol move. A copy to another pool sends
	// the whole disk and its snapshots, which can take hours.
	ZvolMoveTimeout = 24 * time.Hour

	// VMStartTimeout bounds one start through the middleware. TrueNAS
	// writes the domain and checks the devices and the memory first, so
	// a start takes longer than a libvirt start.
	VMStartTimeout = 60 * time.Second

	// TrimTimeout is the time limit of one guest-fstrim call. The trim
	// of a large disk can take minutes, much longer than the agent
	// timeout of the read commands.
	TrimTimeout = 10 * time.Minute

	// ImageUploadTimeout bounds one image upload from the browser end to
	// end: the multipart stream to the NAS, and the wait for the
	// filesystem job of the middleware. A large installer over a slow
	// LAN link fits in it. A value below the time of the largest real
	// image would stop uploads in the middle of the file.
	ImageUploadTimeout = time.Hour

	// ImageDownloadTimeout bounds one image download from a URL end to
	// end. An internet link is slower than the LAN, so the limit is
	// longer than ImageUploadTimeout.
	ImageDownloadTimeout = 6 * time.Hour

	// FreezeHoldBound is how long a guest can stay frozen in one snapshot
	// job before the sweep force-thaws it. A frozen guest is a hung
	// guest. The job always thaws the guest; this limit is a second
	// guard. If the thaw step sticks or the process loses its record,
	// the sweep thaws the guest within this time.
	FreezeHoldBound = 60 * time.Second
)
