// Package actions is the write side of Pademelon. Every libvirt call that
// changes a VM is in this package and nowhere else, behind -allow-actions
// and a token. An action is a job, not work inside the request
// (documentation/architecture.md, "Jobs").
//
// Why jobs: an action is asynchronous. A shutdown "succeeds" when the
// guest goes away later. An action can also be slow: libvirt's own
// agent-mode shutdown blocked for about 58s on a real Windows guest. A
// request that submits a job returns in milliseconds. The job runs on its
// own goroutine with a hard timeout. The poller is the only source of
// truth about the guest; the job nudges it when the job finishes.
package actions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/digitalocean/go-libvirt"

	"pademelon/internal/clocks"
	"pademelon/internal/libvirtsrc"
	"pademelon/internal/model"
	"pademelon/internal/truenas"
)

// Action is one of the verbs the UI can ask for. The string form is what
// appears in URLs and the job list.
type Action string

const (
	ActionStart    Action = "start"
	ActionShutdown Action = "shutdown"
	ActionReboot   Action = "reboot"
	ActionForceOff Action = "force-off"
	ActionPause    Action = "pause"
	ActionResume   Action = "resume"
	ActionSnapshot Action = "snapshot"

	// The guest agent verbs. restart-guest restarts the guest OS in
	// place, and QEMU continues to run. trim discards the unused blocks
	// of the guest filesystems. sync-clock sets the guest clock from the
	// host clock.
	ActionRestartGuest Action = "restart-guest"
	ActionTrim         Action = "trim"
	ActionSyncClock    Action = "sync-clock"

	// Restore and delete each work on one snapshot, so they never go
	// through the per-VM verb route. They are not in allActions, and
	// the generic route cannot reach them. Their own routes carry the
	// snapshot id. The registry still records them as jobs, so the
	// audit view shows all of the work.
	ActionRestore Action = "restore"
	ActionDelete  Action = "delete"

	// Create and clone are the wizard's jobs. Like restore and delete
	// they are not per-VM verbs: they have their own route and never
	// go through the generic action path.
	ActionCreate Action = "create"
	ActionClone  Action = "clone"

	// The jobs of the edit dialog. As create and clone, each has its
	// own route, and none is a per-VM verb.
	ActionUpdate       Action = "update"
	ActionDeviceUpdate Action = "device-update"
	ActionDeviceDelete Action = "device-delete"
	ActionDeviceAdd    Action = "device-add"
	// ActionVMDelete removes a whole VM, and its zvols if the user asks.
	ActionVMDelete Action = "vm-delete"

	// The guest account jobs. Each has its own route with a body, and
	// needs tier 3.
	ActionGuestPassword Action = "guest-password"
	ActionSSHKeys       Action = "ssh-keys"
)

// The two restore paths (§8.6).
const (
	ModeStaged = "staged"
	ModeDirect = "direct"
)

// allActions is the reviewed verb list, in the order that the UI shows
// the verbs. ParseAction checks against it, and Actions() gives it out.
// There is one list, so you add or remove a verb in one Go place only.
// The page sync test fails until the menu matches the list.
var allActions = []Action{
	ActionStart,
	ActionShutdown,
	ActionReboot,
	ActionRestartGuest,
	ActionForceOff,
	ActionPause,
	ActionResume,
	ActionSnapshot,
	ActionTrim,
	ActionSyncClock,
}

// Actions returns the full verb set. Treat the result as read-only.
func Actions() []Action {
	out := make([]Action, len(allActions))
	copy(out, allActions)
	return out
}

// ParseAction validates the URL's action segment.
func ParseAction(s string) (Action, error) {
	for _, a := range allActions {
		if a == Action(s) {
			return a, nil
		}
	}
	return "", fmt.Errorf("unknown action %q", s)
}

// Job states, in the order a healthy job moves through them.
const (
	StatePending = "pending"
	StateRunning = "running"
	StateOK      = "ok"
	StateFailed  = "failed"
	StateTimeout = "timeout"
)

// Job is one submitted action. A finished job stays for
// clocks.JobRetention, so the user can see what they did in a session.
type Job struct {
	ID        string    `json:"id"`
	Domain    string    `json:"domain"`
	Action    Action    `json:"action"`
	State     string    `json:"state"`
	Requested time.Time `json:"requested"`
	Detail    string    `json:"detail,omitempty"`

	// Steps is the progress of a job with more than one phase: a
	// staged restore, a snapshot or a reboot. The submit method makes
	// the list in the order of execution, and the runner updates it
	// in place. The UI shows the list as pills that fill in phase by
	// phase. A verb with one phase, for example start, pause or
	// delete, has no steps; its state and detail line tell all.
	Steps []JobStep `json:"steps,omitempty"`

	// Snapshot, Mode, StartAfter and Ack are fields of a restore job.
	// A delete job also has Snapshot. A snapshot job has it when the
	// user or a task gave the name. The submit methods set these
	// fields, and the UI's job view shows them. Ack is the operator's
	// signature: the dialog calculated what it covers and showed that
	// to the operator before the click.
	Snapshot   string `json:"snapshot,omitempty"`
	Mode       string `json:"mode,omitempty"` // restore: "staged" or "direct"
	StartAfter bool   `json:"startAfter,omitempty"`
	Ack        bool   `json:"ack,omitempty"`

	// bound replaces the provision bound for a long job (a zvol copy).
	bound time.Duration

	// datasets limits a scheduled snapshot job to these zvols. Empty
	// means every zvol of the VM, as for a manual snapshot.
	datasets []string
}

// JobStep is one phase of a multi-phase job.
type JobStep struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Step states, in the order a healthy step moves through them. Skipped
// marks a phase that did not apply (a guest already stopped, a guest
// already paused); failed marks the phase that broke the job.
const (
	StepPending = "pending"
	StepActive  = "active"
	StepDone    = "done"
	StepSkipped = "skipped"
	StepFailed  = "failed"
)

// Step names. Stable strings: the page maps them to labels, so renaming
// one is a UI-visible change on purpose.
const (
	StepStop     = "stop"
	StepVerify   = "verify"
	StepRollback = "rollback"
	StepStart    = "start"
	StepPrepare  = "prepare"
	StepSnapshot = "snapshot"
	StepResume   = "resume"

	// The provision steps, in the order a fresh-VM job runs them.
	StepCreate    = "create"
	StepCdrom     = "iso"
	StepDisk      = "disk"
	StepImport    = "import" // a disk image written into the new disk
	StepNic       = "nic"
	StepDisplay   = "display"
	StepAutostart = "autostart"
	StepClone     = "clone"
)

// Sentinel errors. The web layer maps them onto status codes; everything
// else becomes a 500 with the detail logged.
var (
	ErrUnknownDomain = errors.New("unknown domain")
	ErrInvalidState  = errors.New("invalid state for action")
	ErrInFlight      = errors.New("action already in flight")
	ErrUnknownAction = errors.New("unknown action")

	// ErrAgentUnsupported marks a guest agent request for a VM whose
	// agent is not connected, or does not list the command. The web
	// layer maps it to 409.
	ErrAgentUnsupported = errors.New("guest agent cannot do this")

	// ErrBadGuestRequest marks a password or SSH key request whose
	// fields fail their checks. The web layer maps it to 400.
	ErrBadGuestRequest = errors.New("bad guest request")

	// ErrGuestNotStopped marks a reboot whose guest did not power off
	// within the bound. The job state is timeout, not failed, because
	// nothing broke: the guest took too long.
	ErrGuestNotStopped = errors.New("guest did not stop in time")

	// ErrMiddlewareOff marks a snapshot request when the TrueNAS
	// middleware integration is not configured. The dashboard shows
	// snapshot buttons only when the capability says so, so this guards
	// against races between the page and a config change.
	ErrMiddlewareOff = errors.New("middleware integration is off")

	// ErrGuardUnavailable marks a restore or delete whose id the store
	// could not check, because it could not reach the middleware at
	// submit time. The web layer maps it to 503, which means "try
	// again", not "no such snapshot". The check fails closed.
	ErrGuardUnavailable = errors.New("snapshot list could not be verified")

	// ErrUnknownSnapshot marks a restore or delete whose snapshot id
	// is not in the middleware's live list for that VM. The action
	// routes use the same rule: a request can reach only what the
	// dashboard shows.
	ErrUnknownSnapshot = errors.New("unknown snapshot for this VM")

	// ErrBadUpdate marks an edit request whose fields fail their
	// shape checks. The web layer maps it to a 400.
	ErrBadUpdate = errors.New("bad update request")

	// ErrUnknownDevice marks a device id that the middleware does not
	// list under that VM now. The snapshot ids use the same rule.
	ErrUnknownDevice = errors.New("unknown device for this VM")
	// ErrBadRestore marks a restore request whose options do not parse,
	// usually an unknown mode. The web layer maps it to a 400.
	ErrBadRestore = errors.New("bad restore request")

	// ErrBadSnapshotName marks a manual snapshot request with a name
	// that snapshotNameOK refuses. The web layer maps it to a 400.
	ErrBadSnapshotName = errors.New("bad snapshot name")
)

// RestoreOpts is what a restore request carries. Mode is "staged" or
// "direct". Staged: shut down, wait for the stop, roll back, and start
// again if asked. Direct: roll back in place, the power tool. Ack is the
// operator's acknowledgement. The dialog calculates it from what it
// showed: a direct restore of a running VM, newer snapshots that the
// rollback destroys, or both. Without ack, the backend refuses both
// cases. By default, the restore destroys nothing.
type RestoreOpts struct {
	SnapshotID string
	Mode       string
	StartAfter bool
	Ack        bool
}

// MiddlewareClient is the part of the TrueNAS middleware that the action
// layer may use. The middleware write verbs are behind this interface,
// and only this package calls them. The libvirt verbs follow the same
// zone rule. Nil means that the integration is off: the store refuses
// snapshot, restore and delete jobs before it changes anything.
type MiddlewareClient interface {
	CreateSnapshot(ctx context.Context, dataset, name string) (string, error)
	RollbackSnapshot(ctx context.Context, dataset, name string, recursive bool) error
	DeleteSnapshot(ctx context.Context, dataset, name string) (bool, error)
}

// SnapshotGuard is the id check for restore and delete submissions. Does
// the middleware know this snapshot for this VM now? The snapshot service
// answers with a live middleware answer. Thus the check uses the live
// state, not a poller cache that can be old.
type SnapshotGuard interface {
	ValidateKnown(ctx context.Context, domain, snapshotID string) (bool, error)
}

// VMStarter is the middleware start call.
type VMStarter interface {
	VMStart(ctx context.Context, id int) error
}

// Config is what the store needs from main.
type Config struct {
	Log           *slog.Logger
	Snapshot      func() model.Snapshot // what the poller last saw
	Conn          libvirtsrc.ConnSource // borrowed libvirt connection
	Nudge         chan<- struct{}       // poked when a job finishes
	AgentTimeout  time.Duration         // matches -agent-timeout
	Timeout       time.Duration         // per-job wall clock bound; defaults to clocks.ActionTimeout
	RebootTimeout time.Duration         // shutdown-then-start wait bound; defaults to clocks.RebootTimeout
	WaitPoll      time.Duration         // reboot's guest-state poll interval; defaults to 2s (injectable for tests)
	ShutdownRetry time.Duration         // how often the wait loop re-sends the shutdown; defaults to clocks.ShutdownRetryInterval

	// SnapshotTimeout bounds one snapshot job (freeze + creates + thaw);
	// defaults to clocks.SnapshotActionTimeout.
	SnapshotTimeout time.Duration
	// ForceOffTimeout is the bound for a force off. It defaults to
	// clocks.ForceOffTimeout.
	ForceOffTimeout time.Duration

	Truenas MiddlewareClient // TrueNAS middleware writes; nil keeps snapshot jobs refused

	// Provisioner carries the vm.* writes for the create and clone
	// jobs; nil keeps both refused at submit time.
	Provisioner VMProvisioner
	// Tasks carries the periodic snapshot task calls; nil keeps the
	// task jobs refused.
	Tasks TaskManager
	// Mover carries the zvol move calls; nil keeps the move jobs refused.
	Mover ZvolMover

	// Starter starts VMs through the middleware (vm.start), so that
	// TrueNAS writes the domain from its device list first. StartActive
	// says whether the key may call vm.start now (connected, FULL_ADMIN).
	// With either one nil or false, a start goes to libvirt.
	Starter     VMStarter
	StartActive func() bool

	// ProvisionTimeout bounds one create or clone job; defaults to
	// clocks.ProvisionTimeout.
	ProvisionTimeout time.Duration
	Guard            SnapshotGuard    // snapshot id check for restore/delete; required with Truenas
	Now              func() time.Time // injectable clock for tests
	NewID            func() string    // injectable id source for tests
}

// Store is the job registry. It is a map in memory with a mutex. It runs
// one job at a time for each (domain, action), and a lazy sweep removes
// old jobs. There is
// no database. The registry lets people audit a session; it does not keep
// jobs after a restart.
type Store struct {
	cfg  Config
	mu   sync.Mutex
	jobs map[string]*Job

	// frozen records which guests Pademelon froze during a snapshot
	// job, and when. The sweep force-thaws an entry that is older
	// than FreezeHoldBound, so a stuck thaw cannot leave a hung guest.
	frozen map[string]time.Time
	// guest holds the fields of the queued password and SSH key jobs,
	// by job id. See guestRequest.
	guest map[string]guestRequest
	// abandoned records, by domain, a job whose time limit ended while
	// its libvirt call still ran. libvirt finishes the call on its own.
	// While it runs, the store refuses new actions on that domain. If
	// not, a second force off stacks on a first one that libvirt still
	// works on.
	abandoned map[string]abandonedCall
}

// abandonedCall is a libvirt call that continues after its job timed out.
type abandonedCall struct {
	jobID string
	since time.Time
}

// New returns a Store ready to take submissions.
func New(cfg Config) *Store {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.NewID == nil {
		cfg.NewID = newID
	}
	if cfg.AgentTimeout <= 0 {
		cfg.AgentTimeout = clocks.DefaultAgentTimeout
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = clocks.ActionTimeout
	}
	if cfg.RebootTimeout <= 0 {
		cfg.RebootTimeout = clocks.RebootTimeout
	}
	if cfg.SnapshotTimeout <= 0 {
		cfg.SnapshotTimeout = clocks.SnapshotActionTimeout
	}
	if cfg.ForceOffTimeout <= 0 {
		cfg.ForceOffTimeout = clocks.ForceOffTimeout
	}
	if cfg.WaitPoll <= 0 {
		cfg.WaitPoll = 2 * time.Second
	}
	if cfg.ShutdownRetry <= 0 {
		cfg.ShutdownRetry = clocks.ShutdownRetryInterval
	}
	// A nil *truenas.Client inside the interface is the typed-nil trap
	// (the web layer hit it in production once); treat it as off.
	if v := reflect.ValueOf(cfg.Truenas); v.Kind() == reflect.Ptr && v.IsNil() {
		cfg.Truenas = nil
	}
	if v := reflect.ValueOf(cfg.Guard); v.Kind() == reflect.Ptr && v.IsNil() {
		cfg.Guard = nil
	}
	return &Store{
		cfg:       cfg,
		jobs:      map[string]*Job{},
		frozen:    map[string]time.Time{},
		abandoned: map[string]abandonedCall{},
	}
}

// newID is eight random bytes in hex. It is unique enough for the audit of
// a session, and short enough to read aloud on a phone call.
func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing means the host is in a bad state; a
		// timestamp-based id is better than refusing to act.
		return fmt.Sprintf("t%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// allowedStates is the table of actions and the states they need. The
// store checks it against the poller's last snapshot before it calls
// libvirt. The real state of a guest can change after that snapshot. If
// it does, libvirt refuses the call, and the job fails with the real
// reason in its detail.
func allowedStates(a Action) map[string]bool {
	switch a {
	case ActionStart:
		return map[string]bool{"stopped": true}
	case ActionPause:
		return map[string]bool{"running": true}
	case ActionResume:
		// "suspended" is a guest that put itself to sleep (ACPI S3).
		// The resume job wakes it with a PM wakeup, not a resume.
		return map[string]bool{"paused": true, "suspended": true}
	case ActionShutdown, ActionReboot, ActionRestartGuest, ActionTrim, ActionSyncClock,
		ActionGuestPassword, ActionSSHKeys:
		return map[string]bool{"running": true}
	case ActionForceOff:
		// Force off is the way out of each state except "stopped". The
		// UI tells the user that force off is always available to
		// recover. Destroy works on a paused, suspended, crashed or
		// blocked guest, and on a guest that hangs in its shutdown. For
		// "unknown" and "not responding", the poller does not know the
		// real state. libvirt refuses the call if the guest is off, and
		// the job shows that reason.
		return map[string]bool{
			"running": true, "paused": true, "suspended": true,
			"shutting down": true, "crashed": true, "blocked": true,
			"unknown": true, model.StateNotResponding: true,
		}
	case ActionSnapshot:
		// Running guests get frozen (or paused); a paused or stopped
		// guest needs no hold.
		return map[string]bool{"running": true, "paused": true, "stopped": true}
	default:
		return nil
	}
}

// register runs the single-flight check and queues a job. A second
// submit of the same (domain, action) while one is pending is a "no, you
// already asked", not a queued duplicate.
func (s *Store) register(domain string, action Action, build func() *Job) (*Job, error) {
	s.mu.Lock()
	s.sweepLocked(s.cfg.Now())
	for _, j := range s.jobs {
		if j.Domain == domain && j.Action == action &&
			(j.State == StatePending || j.State == StateRunning) {
			// clone, not a struct copy. The runner updates the steps of
			// a running job in place. The returned copy must not share
			// them while the encoder reads them.
			inflight := clone(j)
			s.mu.Unlock()
			return inflight, ErrInFlight
		}
	}
	if j := s.abandonedJobLocked(domain); j != nil {
		inflight := clone(j)
		s.mu.Unlock()
		return inflight, ErrInFlight
	}
	job := build()
	stepsFor(job)
	s.jobs[job.ID] = job
	// Clone under the lock. The runner goroutine below writes job fields
	// under this mutex. A clone made after the unlock can read a field
	// while the runner writes it. The -race build found this race on
	// 2026-09-08.
	out := clone(job)
	s.mu.Unlock()

	go s.run(job)
	return out, nil
}

// Submit checks the request against the last snapshot, registers a job
// and runs it. The errors are sentinel errors, which the web layer maps
// to status codes.
func (s *Store) Submit(domain string, action Action) (*Job, error) {
	return s.submit(domain, action, "")
}

// snapshotNameOK is the shape of a name that the user chooses for a
// snapshot: the characters that ZFS accepts, without the space. The page
// has the same rule.
var snapshotNameOK = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,99}$`)

// SubmitSnapshot queues a manual snapshot with the name that the user
// chose. With an empty name, the job uses the name from snapshotName.
func (s *Store) SubmitSnapshot(domain, name string) (*Job, error) {
	if name != "" && !snapshotNameOK.MatchString(name) {
		return nil, ErrBadSnapshotName
	}
	return s.submit(domain, ActionSnapshot, name)
}

// submit does the work of Submit and SubmitSnapshot. snapName is empty
// for each action other than a snapshot.
func (s *Store) submit(domain string, action Action, snapName string) (*Job, error) {
	if _, err := ParseAction(string(action)); err != nil {
		return nil, ErrUnknownAction
	}
	// Middleware-backed verbs are refused at submit time: a config-off
	// integration takes precedence over any state mismatch.
	if action == ActionSnapshot && s.cfg.Truenas == nil {
		return nil, ErrMiddlewareOff
	}

	snap := s.cfg.Snapshot()
	var vm *model.VM
	for i := range snap.VMs {
		if snap.VMs[i].Domain == domain {
			vm = &snap.VMs[i]
			break
		}
	}
	if vm == nil {
		return nil, ErrUnknownDomain
	}
	if !allowedStates(action)[vm.State] {
		return nil, fmt.Errorf("%w: %s is %s, %s needs %s", ErrInvalidState,
			domain, vm.State, action, stateNames(allowedStates(action)))
	}
	if cmd := agentCommandFor(action); cmd != "" {
		if err := agentCan(vm, cmd); err != nil {
			return nil, err
		}
	}

	return s.register(domain, action, func() *Job {
		return &Job{
			ID:        s.cfg.NewID(),
			Domain:    domain,
			Action:    action,
			State:     StatePending,
			Requested: s.cfg.Now(),
			Snapshot:  snapName,
		}
	})
}

// SubmitScheduledSnapshot queues the snapshot job of a scheduled task.
// The job uses the freeze, snapshot and thaw sequence of a manual
// snapshot, on the given zvols, with the given snapshot name. It uses the
// single-flight check of manual snapshots, so a run never overlaps
// another snapshot of the same VM.
func (s *Store) SubmitScheduledSnapshot(domain, name string, datasets []string) (*Job, error) {
	if s.cfg.Truenas == nil {
		return nil, ErrMiddlewareOff
	}
	if name == "" || len(datasets) == 0 {
		return nil, fmt.Errorf("%w: a scheduled snapshot needs a name and datasets", ErrUnknownAction)
	}
	snap := s.cfg.Snapshot()
	vm := s.lookupVM(snap, domain)
	if vm == nil {
		return nil, ErrUnknownDomain
	}
	if !allowedStates(ActionSnapshot)[vm.State] {
		return nil, fmt.Errorf("%w: %s is %s", ErrInvalidState, domain, vm.State)
	}
	ds := append([]string(nil), datasets...)
	return s.register(domain, ActionSnapshot, func() *Job {
		return &Job{
			ID:        s.cfg.NewID(),
			Domain:    domain,
			Action:    ActionSnapshot,
			State:     StatePending,
			Requested: s.cfg.Now(),
			Snapshot:  name,
			datasets:  ds,
		}
	})
}

// Job returns a copy of one job, for a caller that waits on it.
func (s *Store) Job(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *clone(j), true
}

// SubmitRestore queues a snapshot restore. This method does the checks,
// on a live middleware answer (see validateSnapshot):
//   - The snapshot must belong to one of the disk datasets of this VM.
//   - A direct restore of a running VM needs the acknowledgement.
//   - The mode must be one of the two known modes.
//
// The job does not check again: from here, the registry owns it. The
// context limits the wait for the checks, not the job.
func (s *Store) SubmitRestore(ctx context.Context, domain string, opts RestoreOpts) (*Job, error) {
	if s.cfg.Truenas == nil {
		return nil, ErrMiddlewareOff
	}
	if opts.Mode != ModeStaged && opts.Mode != ModeDirect {
		return nil, fmt.Errorf("%w: mode %q, want %q or %q", ErrBadRestore, opts.Mode, ModeStaged, ModeDirect)
	}
	if err := s.validateSnapshot(ctx, domain, opts.SnapshotID); err != nil {
		return nil, err
	}
	if opts.Mode == ModeDirect {
		if vm := s.lookupVM(s.cfg.Snapshot(), domain); vm != nil && vm.Running && !opts.Ack {
			return nil, fmt.Errorf(
				"%w: %s is running — a direct rollback under a running guest can corrupt the disk; use the staged restore, stop the VM first, or pass the acknowledgement",
				ErrInvalidState, domain)
		}
	}
	return s.register(domain, ActionRestore, func() *Job {
		return &Job{
			ID:         s.cfg.NewID(),
			Domain:     domain,
			Action:     ActionRestore,
			Snapshot:   opts.SnapshotID,
			Mode:       opts.Mode,
			StartAfter: opts.StartAfter,
			Ack:        opts.Ack,
			State:      StatePending,
			Requested:  s.cfg.Now(),
		}
	})
}

// SubmitDelete queues a snapshot deletion. The id guard is the same as
// the restore's: only snapshots the middleware currently knows are
// reachable. The context bounds the validation wait, not the job.
func (s *Store) SubmitDelete(ctx context.Context, domain, snapshotID string) (*Job, error) {
	if s.cfg.Truenas == nil {
		return nil, ErrMiddlewareOff
	}
	if err := s.validateSnapshot(ctx, domain, snapshotID); err != nil {
		return nil, err
	}
	return s.register(domain, ActionDelete, func() *Job {
		return &Job{
			ID:        s.cfg.NewID(),
			Domain:    domain,
			Action:    ActionDelete,
			Snapshot:  snapshotID,
			State:     StatePending,
			Requested: s.cfg.Now(),
		}
	})
}

// validateSnapshot checks the id guard: the middleware must know the
// snapshot for this VM now. The check runs at submit time against the
// snapshot service. A current list in memory answers at once. A missing
// or stale list costs a new middleware fetch. Thus the store refuses an
// old or false id before a job exists. ctx limits the wait, and the web
// layer gives a limited ctx.
func (s *Store) validateSnapshot(ctx context.Context, domain, id string) error {
	if s.cfg.Guard == nil {
		return fmt.Errorf("%w: no snapshot guard is configured", ErrGuardUnavailable)
	}
	ok, err := s.cfg.Guard.ValidateKnown(ctx, domain, id)
	if err != nil {
		return fmt.Errorf("%w: %s: %v", ErrGuardUnavailable, id, err)
	}
	if !ok {
		return fmt.Errorf("%w: %s on %s", ErrUnknownSnapshot, id, domain)
	}
	if _, _, cut := strings.Cut(id, "@"); !cut {
		return fmt.Errorf("%w: malformed id %q", ErrUnknownSnapshot, id)
	}
	return nil
}

// List returns running and finished jobs, oldest first.
func (s *Store) List() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.cfg.Now())
	out := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		// clone, not a struct copy. The runner updates the steps in
		// place under the lock. A shallow copy shares that array with the
		// caller's JSON encoder, which could read it during a write.
		out = append(out, *clone(j))
	}
	for i := 1; i < len(out); i++ {
		for k := i; k > 0 && out[k].Requested.Before(out[k-1].Requested); k-- {
			out[k], out[k-1] = out[k-1], out[k]
		}
	}
	return out
}

// ShutdownAll plans a graceful shutdown for every running VM with a
// connected agent. The shutdowns start one after the other, so the
// storage does not get the load of all VMs at the same time. The plan
// returns at once, because the HTTP handler must not wait for a loop
// over all VMs. A goroutine submits the shutdowns. The plan is simple on
// purpose: the person at the keyboard is in control.
func (s *Store) ShutdownAll() (planned []string, skipped []string) {
	snap := s.cfg.Snapshot()
	for _, vm := range snap.VMs {
		name := vm.Domain
		switch {
		case !vm.Running:
			// Stopped needs nothing; a paused guest cannot hear a
			// graceful shutdown.
			if vm.State == "paused" {
				skipped = append(skipped, name+" (paused — left alone)")
			}
			continue
		case vm.Agent != model.AgentOK:
			skipped = append(skipped, name+" (no agent — shut it down individually for the ACPI path)")
			continue
		}
		planned = append(planned, name)
	}
	if len(planned) == 0 {
		return planned, skipped
	}

	go func() {
		for i, name := range planned {
			if i > 0 {
				time.Sleep(time.Second)
			}
			if _, err := s.Submit(name, ActionShutdown); err != nil {
				s.cfg.Log.Warn("bulk shutdown submission failed", "domain", name, "err", err)
			}
		}
	}()
	return planned, skipped
}

// run does the job outside the request path. Every exit updates the job
// and nudges the poller. Thus the UI shows the real state after one
// nudge interval, not after a full poll interval.
func (s *Store) run(job *Job) {
	// A guest account job must not keep its password after the run,
	// also when the connection fails before execute takes it.
	defer s.takeGuest(job.ID)
	s.mu.Lock()
	job.State = StateRunning
	s.mu.Unlock()

	started := time.Now()
	done := make(chan error, 1)
	detail := ""
	go func() {
		done <- s.cfg.Conn.WithConnection(func(doms libvirtsrc.Domains) error {
			// This goroutine writes a dynamic detail, for example the
			// closing line of a snapshot job. The runner reads it after
			// the channel send. The channel's happens-before order makes
			// that safe without a lock.
			var err error
			detail, err = s.execute(doms, job)
			return err
		})
	}()

	var err error
	// A reboot includes a wait for the shutdown. Its outer bound is one
	// minute longer than the reboot's own deadline. Thus the specific
	// "guest did not power off" message comes before this general timer.
	// A staged restore includes the same wait, so its bound must cover
	// it too. If not, the job gets a timeout while its steps continue. A
	// snapshot job gets its own, longer bound. The freeze, one create
	// for each dataset and the thaw are one sequence. A timed-out job
	// continues that sequence, so the thaw still occurs. A direct restore
	// is a quick rollback and keeps the default bound.
	bound := s.cfg.Timeout
	switch job.Action {
	case ActionReboot:
		bound = s.cfg.RebootTimeout + time.Minute
	case ActionRestore:
		if job.Mode == ModeStaged {
			bound = s.cfg.RebootTimeout + time.Minute
		}
	case ActionSnapshot:
		bound = s.cfg.SnapshotTimeout
	case ActionTrim:
		// A trim of a large disk can take minutes.
		bound = clocks.TrimTimeout + time.Minute
	case ActionStart:
		// A middleware start can take longer than a libvirt start.
		if s.middlewareStart(job.Domain) != 0 {
			bound = clocks.VMStartTimeout + 5*time.Second
		}
	case ActionForceOff:
		bound = s.cfg.ForceOffTimeout
	}
	select {
	case err = <-done:
	case <-time.After(bound):
		s.mu.Lock()
		job.State = StateTimeout
		job.Detail = fmt.Sprintf("exceeded the %s action bound; the underlying call was abandoned and the next poll tells the truth", bound)
		if job.Action == ActionForceOff {
			job.Detail = fmt.Sprintf("libvirt did not stop the VM in %s. The QEMU process can be stuck in the host kernel. Refer to documentation/troubleshooting.md, \"A VM does not stop\".", bound)
		}
		s.abandoned[job.Domain] = abandonedCall{jobID: job.ID, since: s.cfg.Now()}
		// The active phase at the time limit is the phase that did not
		// finish. The pills must agree with the result.
		for i := range job.Steps {
			if job.Steps[i].State == StepActive {
				job.Steps[i].State = StepFailed
			}
		}
		s.mu.Unlock()
		s.finish(job)
		go s.lateFinish(job, done, started)
		return
	}

	s.mu.Lock()
	if err != nil {
		job.State = StateFailed
		if errors.Is(err, ErrGuestNotStopped) {
			job.State = StateTimeout
		}
		job.Detail = err.Error()
	} else {
		job.State = StateOK
		job.Detail = detail
		if job.Detail == "" {
			job.Detail = s.detailFor(job)
		}
	}
	s.mu.Unlock()
	s.finish(job)
}

// lateFinish waits for the libvirt call of a job that timed out. It adds
// the result to the detail of the job, and lets new actions on the VM
// through again.
func (s *Store) lateFinish(job *Job, done <-chan error, started time.Time) {
	err := <-done
	took := time.Since(started).Round(time.Second)
	result := "ok"
	if err != nil {
		result = err.Error()
	}
	s.mu.Lock()
	if a, ok := s.abandoned[job.Domain]; ok && a.jobID == job.ID {
		delete(s.abandoned, job.Domain)
	}
	job.Detail += fmt.Sprintf(" The call returned after %s: %s.", took, result)
	s.mu.Unlock()
	s.cfg.Log.Info("action late finish", "domain", job.Domain, "action", job.Action,
		"job", job.ID, "took", took, "result", result)
	s.nudgePoller()
}

// abandonedJobLocked returns the job whose abandoned call still runs on
// the domain, or nil. An entry older than clocks.AbandonedCallBound does
// not count: a call that never returns must not lock the VM for all time.
// The caller holds s.mu.
func (s *Store) abandonedJobLocked(domain string) *Job {
	a, ok := s.abandoned[domain]
	if !ok {
		return nil
	}
	if s.cfg.Now().Sub(a.since) > clocks.AbandonedCallBound {
		delete(s.abandoned, domain)
		return nil
	}
	return s.jobs[a.jobID]
}

// finish pokes the poller so the UI updates in a couple of seconds.
func (s *Store) finish(job *Job) {
	s.nudgePoller()
	s.cfg.Log.Info("action finished", "domain", job.Domain, "action", job.Action,
		"state", job.State, "detail", job.Detail)
}

// nudgePoller asks the poll loop for an early poll. A job calls it when
// a phase changes something that the poller reports, for example when
// the guest stops or starts. Thus the row shows the change after one
// nudge interval, not after a full poll.
func (s *Store) nudgePoller() {
	if s.cfg.Nudge == nil {
		return
	}
	select {
	case s.cfg.Nudge <- struct{}{}:
	default:
		// A nudge is already queued; the poll that covers it covers us.
	}
}

// setStep moves one of the job's steps to a new state. An empty detail
// leaves the step's existing wording alone, so a phase can go active →
// done without erasing what it did. Called from the runner goroutine;
// the write sits under the same mutex every reader uses.
func (s *Store) setStep(job *Job, name, state, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Log.Debug("job step", "job", job.ID, "domain", job.Domain, "action", job.Action,
		"step", name, "state", state, "detail", detail)
	for i := range job.Steps {
		if job.Steps[i].Name == name {
			job.Steps[i].State = state
			if detail != "" {
				job.Steps[i].Detail = detail
			}
			return
		}
	}
	job.Steps = append(job.Steps, JobStep{Name: name, State: state, Detail: detail})
}

// stepsFor makes the step list of a job, in the order of execution. A
// phase that may not apply stays pending. If it does not apply, the
// runner marks it skipped, for example for a guest that is already
// stopped or paused. The UI shows a skipped phase as a grey pill and
// does not hide it.
func stepsFor(job *Job) {
	switch job.Action {
	case ActionRestore:
		if job.Mode == ModeStaged {
			job.Steps = []JobStep{
				{Name: StepStop, State: StepPending},
				{Name: StepVerify, State: StepPending},
				{Name: StepRollback, State: StepPending},
			}
			if job.StartAfter {
				job.Steps = append(job.Steps, JobStep{Name: StepStart, State: StepPending})
			}
		} else {
			job.Steps = []JobStep{{Name: StepRollback, State: StepPending}}
		}
	case ActionSnapshot:
		job.Steps = []JobStep{
			{Name: StepPrepare, State: StepPending},
			{Name: StepSnapshot, State: StepPending},
			{Name: StepResume, State: StepPending},
		}
	case ActionReboot:
		job.Steps = []JobStep{
			{Name: StepStop, State: StepPending},
			{Name: StepVerify, State: StepPending},
			{Name: StepStart, State: StepPending},
		}
	}
}

// execute dispatches the verb for a job. It runs inside WithConnection, so
// doms is a live connection. The string is an optional closing line for the
// job's detail; empty falls back to detailFor's static text.
func (s *Store) execute(doms libvirtsrc.Domains, job *Job) (string, error) {
	// Delete never touches libvirt. A stopped VM, or a VM that is gone, can
	// still have snapshots to delete. Thus delete must not need a domain.
	if job.Action == ActionDelete {
		return s.executeDelete(job)
	}
	dom, err := s.findDomain(doms, job.Domain)
	if err != nil {
		vm := s.lookupVM(s.cfg.Snapshot(), job.Domain)
		if vm == nil || !vm.Undefined || !errors.Is(err, ErrUnknownDomain) {
			return "", err
		}
		// libvirt does not know this VM, so the VM is off.
		doms, dom = offDomain{doms}, libvirt.Domain{Name: vm.LibvirtName}
	}
	switch job.Action {
	case ActionStart:
		return s.startDomain(doms, dom, job.Domain)
	case ActionPause:
		return "", doms.DomainSuspend(dom)
	case ActionResume:
		if err := s.resume(doms, dom); err != nil {
			return "", err
		}
		return s.syncAfterResume(doms, dom, job.Domain), nil
	case ActionReboot:
		return "", s.reboot(doms, dom, job)
	case ActionRestartGuest:
		return s.restartGuest(doms, dom, job.Domain)
	case ActionTrim:
		return s.trim(doms, dom, job.Domain)
	case ActionSyncClock:
		return "", s.syncClock(doms, dom)
	case ActionGuestPassword:
		return s.setGuestPassword(doms, dom, job)
	case ActionSSHKeys:
		return s.addSSHKeys(doms, dom, job)
	case ActionForceOff:
		// Force off. The confirm dialog asked the user two times, so the
		// job runs it with no more checks.
		return "", doms.DomainDestroy(dom)
	case ActionShutdown:
		return "", s.shutdown(doms, dom, job.Domain)
	case ActionSnapshot:
		return s.snapshot(doms, dom, job)
	case ActionRestore:
		return s.restore(doms, dom, job)
	default:
		return "", fmt.Errorf("unknown action %q", job.Action)
	}
}

// restore is the §8.6 sequence.
//   - Staged: shut the guest down, wait until libvirt shows it is off,
//     roll back, and start again if asked.
//   - Direct: roll back in place. The ack at submit time is the
//     operator's signature on the risks. The recursive flag destroys the
//     newer snapshots during the rollback.
//
// Each phase reports into the steps of the job. Thus the UI can show that
// the guest is off before the rollback starts.
func (s *Store) restore(doms libvirtsrc.Domains, dom libvirt.Domain, job *Job) (string, error) {
	dataset, name, ok := strings.Cut(job.Snapshot, "@")
	if !ok {
		return "", fmt.Errorf("malformed snapshot id %q", job.Snapshot)
	}

	narration := ""
	if job.Mode == ModeStaged {
		state, _, _, _, _, err := doms.DomainGetInfo(dom)
		if err != nil {
			s.setStep(job, StepVerify, StepFailed, "could not read the guest state: "+err.Error())
			return "", fmt.Errorf("restore: read guest state: %w", err)
		}
		if libvirt.DomainState(state) != libvirt.DomainShutoff {
			s.setStep(job, StepStop, StepActive, "shutdown request sent")
			if err := s.shutdown(doms, dom, job.Domain); err != nil {
				s.setStep(job, StepStop, StepFailed, "shutdown request failed: "+err.Error())
				return "", fmt.Errorf("restore: shutdown phase: %w", err)
			}
			s.setStep(job, StepStop, StepDone, "")
			s.setStep(job, StepVerify, StepActive, "waiting for libvirt to confirm the guest is off")
			shutAt := s.cfg.Now()
			resend := func(attempt int) {
				note := fmt.Sprintf("shutdown re-sent (attempt %d) — some guests ignore the first", attempt)
				if err := s.shutdown(doms, dom, job.Domain); err != nil {
					note += "; re-send failed: " + err.Error()
				}
				s.setStep(job, StepStop, StepDone, note)
			}
			if err := s.waitStopped(doms, dom, "force off, or roll back directly once it is stopped", resend); err != nil {
				s.setStep(job, StepVerify, StepFailed,
					fmt.Sprintf("libvirt still reports the guest on after %s — force off, or roll back directly once it is stopped",
						s.cfg.RebootTimeout))
				return "", fmt.Errorf("restore: %w", err)
			}
			s.setStep(job, StepVerify, StepDone,
				"libvirt confirms the guest is off ("+s.cfg.Now().Sub(shutAt).Round(time.Second).String()+")")
			s.nudgePoller()
			narration = "guest shut down, "
		} else {
			s.setStep(job, StepStop, StepSkipped, "guest was already stopped")
			s.setStep(job, StepVerify, StepDone, "libvirt confirms the guest is already off")
		}
	} else if job.Mode != ModeDirect {
		return "", fmt.Errorf("%w: mode %q", ErrBadRestore, job.Mode)
	}

	s.setStep(job, StepRollback, StepActive, "rewinding "+dataset)
	if err := s.cfg.Truenas.RollbackSnapshot(context.Background(), dataset, name, job.Ack); err != nil {
		s.setStep(job, StepRollback, StepFailed, err.Error())
		return "", fmt.Errorf("restore: rollback failed, the guest is left as-is: %w", err)
	}
	s.setStep(job, StepRollback, StepDone, "rolled back to "+job.Snapshot)

	var detail string
	switch {
	case job.Mode == ModeStaged && job.StartAfter:
		s.setStep(job, StepStart, StepActive, "starting the guest again")
		if _, err := s.startDomain(doms, dom, job.Domain); err != nil {
			s.setStep(job, StepStart, StepFailed, err.Error())
			return "", fmt.Errorf("restore: rolled back but start failed: %w", err)
		}
		s.setStep(job, StepStart, StepDone, "guest started")
		s.nudgePoller()
		detail = fmt.Sprintf("restored %q — %srolled back, started again", job.Snapshot, narration)
	case job.Mode == ModeStaged:
		detail = fmt.Sprintf("restored %q — %srolled back, guest left stopped", job.Snapshot, narration)
	default:
		detail = fmt.Sprintf("restored %q — rolled back in place", job.Snapshot)
	}
	if job.Ack {
		detail += ", newer snapshots destroyed"
	}
	return detail, nil
}

// executeDelete removes one snapshot through the middleware. Already-gone
// is a fine answer, not a failure.
func (s *Store) executeDelete(job *Job) (string, error) {
	dataset, name, ok := strings.Cut(job.Snapshot, "@")
	if !ok {
		return "", fmt.Errorf("malformed snapshot id %q", job.Snapshot)
	}
	deleted, err := s.cfg.Truenas.DeleteSnapshot(context.Background(), dataset, name)
	if err != nil {
		return "", err
	}
	if deleted {
		return fmt.Sprintf("snapshot %q deleted", job.Snapshot), nil
	}
	return fmt.Sprintf("snapshot %q was already gone", job.Snapshot), nil
}

// snapshot is the consistent-snapshot sequence (documentation/snapshots.md):
// hold the guest still, snapshot every disk dataset on the middleware, then
// let it run again. The release runs on every path, because a guest held
// still is a guest that cannot work.
//
// The hold is a filesystem freeze when the agent answers, which is the
// cleanest hold. A guest with no agent, or an old agent, gets a pause. A
// guest that is already paused or stopped needs no hold and gets none.
func (s *Store) snapshot(doms libvirtsrc.Domains, dom libvirt.Domain, job *Job) (string, error) {
	if s.cfg.Truenas == nil {
		return "", ErrMiddlewareOff
	}
	snap := s.cfg.Snapshot()
	vm := s.lookupVM(snap, job.Domain)
	if vm == nil {
		return "", fmt.Errorf("%w: %s not in the last snapshot", ErrUnknownDomain, job.Domain)
	}
	datasets := truenasDatasets(vm)
	// The user or the scheduled task can give the name.
	name := job.Snapshot
	if name == "" {
		name = snapshotName(vm, s.cfg.Now())
	}
	if len(job.datasets) > 0 {
		// A scheduled run: only the task's zvols, and only those that
		// still belong to this VM.
		want := map[string]bool{}
		for _, ds := range job.datasets {
			want[ds] = true
		}
		var keep []string
		for _, ds := range datasets {
			if want[ds] {
				keep = append(keep, ds)
			}
		}
		datasets = keep
	}
	if len(datasets) == 0 {
		return "", fmt.Errorf("%s has no zvol-backed disks to snapshot", job.Domain)
	}

	// --- hold phase -----------------------------------------------------
	froze, suspended := false, false
	var freezeErr error
	if vm.State == "running" {
		if vm.Agent == model.AgentOK {
			s.setStep(job, StepPrepare, StepActive, "freezing the guest's filesystems")
			_, freezeErr = rawAgentCall(doms, dom, int32(s.cfg.AgentTimeout/time.Second), `{"execute":"guest-fsfreeze-freeze"}`)
			if freezeErr == nil {
				froze = true
				s.frozenMark(job.Domain)
			} else {
				// An old agent without fsfreeze, or a temporary fault.
				// A pause holds the guest equally well.
				s.logDebug("fsfreeze failed, the job pauses the guest instead", job.Domain, freezeErr)
				s.setStep(job, StepPrepare, StepActive, "fsfreeze did not answer; the job pauses the guest instead")
			}
		} else {
			s.setStep(job, StepPrepare, StepActive, "no agent for fsfreeze; the job pauses the guest")
		}
		if !froze {
			if err := doms.DomainSuspend(dom); err != nil {
				s.setStep(job, StepPrepare, StepFailed,
					fmt.Sprintf("could not hold the guest still (freeze: %v, pause: %v)", freezeErr, err))
				return "", fmt.Errorf("could not hold the guest still (freeze: %v, pause: %w)", freezeErr, err)
			}
			suspended = true
		}
		switch {
		case froze:
			s.setStep(job, StepPrepare, StepDone, "guest filesystems frozen")
		case suspended:
			s.setStep(job, StepPrepare, StepDone, "guest paused for the snapshot")
		}
	} else {
		s.setStep(job, StepPrepare, StepSkipped, "guest already paused or stopped ("+vm.State+")")
	}

	// --- snapshot phase -------------------------------------------------
	// One create for each dataset. After a failure, the loop continues,
	// and the detail names the snapshots that the job made. The job does
	// not delete them to "clean up".
	s.setStep(job, StepSnapshot, StepActive,
		fmt.Sprintf("creating %q on %d dataset(s)", name, len(datasets)))
	var created, failed []string
	for _, ds := range datasets {
		_, err := s.cfg.Truenas.CreateSnapshot(context.Background(), ds, name)
		if err != nil {
			failed = append(failed, ds+": "+err.Error())
		} else {
			created = append(created, ds)
		}
	}
	if len(failed) > 0 {
		s.setStep(job, StepSnapshot, StepFailed,
			fmt.Sprintf("failed on %d of %d dataset(s): %s", len(failed), len(datasets), strings.Join(failed, "; ")))
	} else {
		s.setStep(job, StepSnapshot, StepDone,
			fmt.Sprintf("created %q on %d dataset(s)", name, len(created)))
	}

	// --- release phase: runs on every path below -----------------------
	var releaseErrs []string
	if froze {
		s.setStep(job, StepResume, StepActive, "thawing the guest's filesystems")
		if err := s.thaw(doms, dom, job.Domain); err != nil {
			releaseErrs = append(releaseErrs,
				"WARNING: guest may still be frozen — retry the snapshot's thaw via the sweep, or thaw manually: "+err.Error())
			s.setStep(job, StepResume, StepFailed,
				"WARNING: guest may still be frozen — retry the snapshot's thaw via the sweep, or thaw manually: "+err.Error())
		} else {
			s.setStep(job, StepResume, StepDone, "guest filesystems thawed")
		}
	}
	if suspended {
		s.setStep(job, StepResume, StepActive, "un-pausing the guest")
		if err := doms.DomainResume(dom); err != nil {
			releaseErrs = append(releaseErrs, "WARNING: guest may still be paused: "+err.Error())
			s.setStep(job, StepResume, StepFailed, "WARNING: guest may still be paused: "+err.Error())
		} else {
			s.setStep(job, StepResume, StepDone, "guest runs again")
		}
	}
	if !froze && !suspended {
		s.setStep(job, StepResume, StepSkipped, "nothing to resume")
	}

	// --- report -----------------------------------------------------------
	resumeNote := ""
	if len(releaseErrs) > 0 {
		resumeNote = " " + strings.Join(releaseErrs, " ")
	}
	if len(failed) > 0 {
		return "", fmt.Errorf("snapshot %q failed on %d of %d dataset(s): %s.%s",
			name, len(failed), len(datasets), strings.Join(failed, "; "), resumeNote)
	}
	detail := fmt.Sprintf("snapshot %q created on %d dataset(s)", name, len(created))
	switch {
	case froze:
		detail += " — guest filesystems frozen during the snapshot, thawed after"
	case suspended:
		detail += " — guest paused during the snapshot, un-paused after"
	default:
		detail += " — the guest was already paused or stopped"
	}
	return detail + resumeNote, nil
}

// thaw unfreezes the filesystems of the guest. It tries again one time,
// because the agent can be busy with its own shutdown the first time. It
// clears the sweep marker only on success. Thus the sweep continues to
// watch a guest whose thaw continues to fail.
func (s *Store) thaw(doms libvirtsrc.Domains, dom libvirt.Domain, domain string) error {
	_, err := rawAgentCall(doms, dom, int32(s.cfg.AgentTimeout/time.Second), `{"execute":"guest-fsfreeze-thaw"}`)
	if err == nil {
		s.frozenClear(domain)
		return nil
	}
	time.Sleep(2 * time.Second)
	_, err = rawAgentCall(doms, dom, int32(s.cfg.AgentTimeout/time.Second), `{"execute":"guest-fsfreeze-thaw"}`)
	if err == nil {
		s.frozenClear(domain)
		return nil
	}
	return err
}

// lookupVM finds one VM in the last snapshot.
func (s *Store) lookupVM(snap model.Snapshot, domain string) *model.VM {
	for i := range snap.VMs {
		if snap.VMs[i].Domain == domain {
			return &snap.VMs[i]
		}
	}
	return nil
}

// truenasDatasets maps the disks of a VM to middleware dataset names. It
// skips a disk that is not a zvol, for example an ISO or a file image,
// because there is no zvol to snapshot.
func truenasDatasets(vm *model.VM) []string {
	var out []string
	for _, d := range vm.Disks {
		if ds, ok := truenas.DatasetFromDiskSource(d.Source); ok {
			out = append(out, ds)
		}
	}
	return out
}

// snapshotName makes the middleware snapshot name: pademelon-<vm>-<ts>.
// With the prefix, you can find and filter these snapshots in the TrueNAS
// UI and in Pademelon's own list. The function changes the characters
// that ZFS refuses to dashes.
func snapshotName(vm *model.VM, at time.Time) string {
	base := vm.Name
	if base == "" {
		base = vm.Domain
	}
	base = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '_' || r == '-' || r == '.':
			return r
		default:
			return '-'
		}
	}, base)
	return "pademelon-" + base + "-" + at.Format("2006-01-02_15-04-05")
}

// frozenMark / frozenClear / frozenExpired keep the sweep's bookkeeping.
func (s *Store) frozenMark(domain string) {
	s.mu.Lock()
	s.frozen[domain] = time.Now()
	s.mu.Unlock()
}

func (s *Store) frozenClear(domain string) {
	s.mu.Lock()
	delete(s.frozen, domain)
	s.mu.Unlock()
}

// SweepFrozenOnce is the startup sweep. It asks every running guest with
// a connected agent for its fsfreeze status, and thaws each frozen guest.
// It covers a crash: a freeze worked, then the process stopped before the
// thaw. The process lost its marker, but the guest stayed frozen. Main
// calls it in a goroutine. It waits a short time for the first poll, so
// that the agent states are known.
func (s *Store) SweepFrozenOnce(ctx context.Context) {
	for i := 0; i < 12; i++ {
		if len(s.cfg.Snapshot().VMs) > 0 {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	s.sweepAgents(ctx, nil)
}

// SweepLoop force-thaws each guest whose frozen marker is older than
// FreezeHoldBound. The job always thaws the guest; this is a second
// guard. It runs until ctx is done. main starts it with the other loops.
func (s *Store) SweepLoop(ctx context.Context) {
	ticker := time.NewTicker(clocks.FreezeHoldBound)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.mu.Lock()
			var expired []string
			for domain, since := range s.frozen {
				if time.Since(since) > clocks.FreezeHoldBound {
					expired = append(expired, domain)
				}
			}
			s.mu.Unlock()
			for _, domain := range expired {
				s.forceThaw(ctx, domain)
			}
		}
	}
}

// forceThaw thaws one tracked guest in all cases. It is the direct thaw
// of the sweep. A success clears the marker. After a failure, the marker
// stays, and the next sweep tries again.
func (s *Store) forceThaw(ctx context.Context, domain string) {
	s.cfg.Log.Warn("guest frozen longer than the hold bound; force-thawing", "domain", domain)
	err := s.cfg.Conn.WithConnection(func(doms libvirtsrc.Domains) error {
		dom, err := s.findDomain(doms, domain)
		if err != nil {
			return err
		}
		return s.thaw(doms, dom, domain)
	})
	if err != nil {
		s.cfg.Log.Warn("force-thaw failed; the sweep will retry", "domain", domain, "err", err)
	}
}

// sweepAgents asks every running guest with a connected agent for its
// fsfreeze status and thaws anything frozen. The optional filter limits
// the pass to specific domains (nil = everyone).
func (s *Store) sweepAgents(ctx context.Context, only map[string]bool) {
	snap := s.cfg.Snapshot()
	err := s.cfg.Conn.WithConnection(func(doms libvirtsrc.Domains) error {
		for _, vm := range snap.VMs {
			if only != nil && !only[vm.Domain] {
				continue
			}
			if vm.State != "running" || vm.Agent != model.AgentOK {
				continue
			}
			dom, err := s.findDomain(doms, vm.Domain)
			if err != nil {
				continue // not running right now; nothing to thaw
			}
			raw, err := rawAgentCall(doms, dom, int32(s.cfg.AgentTimeout/time.Second), `{"execute":"guest-fsfreeze-status"}`)
			if err != nil {
				continue // a quiet agent isn't a frozen guest
			}
			var r struct {
				Return string `json:"return"`
			}
			if json.Unmarshal([]byte(raw), &r) != nil || r.Return != "frozen" {
				continue
			}
			s.cfg.Log.Warn("found a guest frozen outside any snapshot job; thawing", "domain", vm.Domain)
			s.frozenMark(vm.Domain)
			if err := s.thaw(doms, dom, vm.Domain); err != nil {
				s.cfg.Log.Warn("startup thaw failed; the sweep will retry", "domain", vm.Domain, "err", err)
			}
		}
		return nil
	})
	if err != nil {
		s.cfg.Log.Warn("fsfreeze sweep could not reach libvirt", "err", err)
	}
}

// waitStopped polls libvirt until the guest is off, within RebootTimeout.
// The reboot and the staged restore both use it, so they have the same
// wait, the same timeout and the same "left untouched" result. Some
// guests ignore the first shutdown request; an Alpine test guest needed
// a second one. Thus, during the wait, resend runs every
// ShutdownRetryInterval. Attempt 1 is the first request, and attempt 2
// is the first resend. With a nil resend, the function only waits.
func (s *Store) waitStopped(doms libvirtsrc.Domains, dom libvirt.Domain, hint string, resend func(attempt int)) error {
	deadline := s.cfg.Now().Add(s.cfg.RebootTimeout)
	lastSent := s.cfg.Now()
	for attempt := 1; ; {
		state, _, _, _, _, err := doms.DomainGetInfo(dom)
		if err != nil {
			return fmt.Errorf("waiting for shutdown: %w", err)
		}
		if libvirt.DomainState(state) == libvirt.DomainShutoff {
			return nil
		}
		if s.cfg.Now().After(deadline) {
			return fmt.Errorf("%w within %s — %s", ErrGuestNotStopped, s.cfg.RebootTimeout, hint)
		}
		if resend != nil && s.cfg.Now().Sub(lastSent) >= s.cfg.ShutdownRetry {
			attempt++
			resend(attempt)
			lastSent = s.cfg.Now()
		}
		time.Sleep(s.cfg.WaitPoll)
	}
}

// reboot is the only reliable restart. The guest agent has no reboot
// command. The guest's OS decides what the ACPI power button does:
// Windows shuts down by default, and the Alpine test guest ignored it.
// Thus the code does what the TrueNAS middleware does. It shuts the
// guest down gracefully, waits until the guest stops, and starts it
// again. If the guest does not stop, the job ends as a timeout with
// instructions. The VM stays as it was, not half-rebooted.
func (s *Store) reboot(doms libvirtsrc.Domains, dom libvirt.Domain, job *Job) error {
	s.setStep(job, StepStop, StepActive, "shutdown request sent")
	if err := s.shutdown(doms, dom, job.Domain); err != nil {
		s.setStep(job, StepStop, StepFailed, "shutdown request failed: "+err.Error())
		return fmt.Errorf("shutdown phase: %w", err)
	}
	s.setStep(job, StepStop, StepDone, "")
	s.setStep(job, StepVerify, StepActive, "waiting for libvirt to confirm the guest is off")
	resend := func(attempt int) {
		note := fmt.Sprintf("shutdown re-sent (attempt %d) — some guests ignore the first", attempt)
		if err := s.shutdown(doms, dom, job.Domain); err != nil {
			note += "; re-send failed: " + err.Error()
		}
		s.setStep(job, StepStop, StepDone, note)
	}
	if err := s.waitStopped(doms, dom, "force off or start it manually", resend); err != nil {
		s.setStep(job, StepVerify, StepFailed,
			fmt.Sprintf("libvirt still reports the guest on after %s — force off or start it manually", s.cfg.RebootTimeout))
		return err
	}
	s.setStep(job, StepVerify, StepDone, "libvirt confirms the guest is off")
	s.nudgePoller()
	s.setStep(job, StepStart, StepActive, "starting the guest again")
	if _, err := s.startDomain(doms, dom, job.Domain); err != nil {
		s.setStep(job, StepStart, StepFailed, err.Error())
		return fmt.Errorf("guest stopped but start failed: %w", err)
	}
	s.setStep(job, StepStart, StepDone, "guest started")
	s.nudgePoller()
	return nil
}

// middlewareStart gives the TrueNAS VM id for a start through vm.start.
// It gives 0 when the start must go to libvirt. That occurs if there is
// no starter, if the key may not call vm.start, or if the VM has no
// TrueNAS id.
func (s *Store) middlewareStart(domain string) int {
	if s.cfg.Starter == nil || s.cfg.StartActive == nil || !s.cfg.StartActive() {
		return 0
	}
	vm := s.lookupVM(s.cfg.Snapshot(), domain)
	if vm == nil || vm.ID <= 0 {
		return 0
	}
	return vm.ID
}

// startDomain starts one VM. TrueNAS writes the libvirt domain from its
// device list at each vm.start. TrueNAS 25 also writes it when it creates
// the VM; TrueNAS 27 does not. A libvirt start skips that step, so a VM
// made by the wizard would boot with no disk, no NIC and no display. So a
// start goes through vm.start when the key may call it, and to libvirt
// otherwise.
func (s *Store) startDomain(doms libvirtsrc.Domains, dom libvirt.Domain, domain string) (string, error) {
	if id := s.middlewareStart(domain); id != 0 {
		ctx, cancel := context.WithTimeout(context.Background(), clocks.VMStartTimeout)
		defer cancel()
		if err := s.cfg.Starter.VMStart(ctx, id); err != nil {
			return "", err
		}
		return "started through TrueNAS", nil
	}
	if err := doms.DomainCreate(dom); err != nil {
		return "", err
	}
	if s.cfg.Starter != nil {
		// Integration on, but the key may not call vm.start.
		return "started through libvirt: TrueNAS changes since the last TrueNAS start are not in this boot (tier 3 starts through TrueNAS)", nil
	}
	return "", nil
}

// shutdown is graceful. It uses the order from the live tests: the agent
// first, because it is the cleanest, then ACPI. guest-shutdown never
// replies on success, because the agent exits first. Thus an empty reply
// and the "agent disappeared" error both mean that the request arrived
// and very probably works. Only a different error is an agent failure
// that needs the ACPI fallback.
func (s *Store) shutdown(doms libvirtsrc.Domains, dom libvirt.Domain, domain string) (err error) {
	if s.agentConnected(domain) {
		_, callErr := rawAgentCall(doms, dom, int32(s.cfg.AgentTimeout/time.Second), `{"execute":"guest-shutdown"}`)
		if callErr == nil {
			return nil
		}
		if isAgentGoneErr(callErr) {
			return nil
		}
		s.logDebug("agent shutdown failed, falling back to ACPI", domain, callErr)
	}
	return doms.DomainShutdownFlags(dom, libvirt.DomainShutdownAcpiPowerBtn)
}

// agentConnected reads the last snapshot: did this VM's channel say
// "connected" at the last poll?
func (s *Store) agentConnected(domain string) bool {
	for _, vm := range s.cfg.Snapshot().VMs {
		if vm.Domain == domain {
			return vm.Agent == model.AgentOK
		}
	}
	return false
}

// rawAgentCall sends one agent command and accepts an empty reply. For
// guest-shutdown, an empty reply means success. The read caller in the
// poller refuses empty replies, because there the meaning is different.
func rawAgentCall(doms libvirtsrc.Domains, d libvirt.Domain, timeoutSecs int32, cmd string) (string, error) {
	res, err := doms.QEMUDomainAgentCommand(d, cmd, timeoutSecs, 0)
	if err != nil {
		return "", err
	}
	if len(res) == 0 {
		return "", nil
	}
	return res[0], nil
}

// isAgentGoneErr finds the success signature from the live tests:
// "guest agent command timed out: Guest agent disappeared while executing
// command". It comes almost at once on Linux and after about 4s on
// Windows. In both cases, the guest shuts down. The function matches the
// message, because libvirt's error type has no field for this case.
func isAgentGoneErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "Guest agent disappeared")
}

// findDomain resolves the key of a VM to its libvirt handle. TrueNAS 27
// names a domain by the UUID of the VM, so the key is not always the name.
func (s *Store) findDomain(doms libvirtsrc.Domains, key string) (libvirt.Domain, error) {
	name := key
	if vm := s.lookupVM(s.cfg.Snapshot(), key); vm != nil && vm.LibvirtName != "" {
		name = vm.LibvirtName
	}
	doms_, _, err := doms.ConnectListAllDomains(1, 0)
	if err != nil {
		return libvirt.Domain{}, fmt.Errorf("list domains: %w", err)
	}
	for _, d := range doms_ {
		if d.Name == name {
			return d, nil
		}
	}
	return libvirt.Domain{}, fmt.Errorf("%w: %s not running right now", ErrUnknownDomain, key)
}

// errNotDefined is the answer to a libvirt start of a VM without a domain.
var errNotDefined = errors.New("libvirt does not have this VM yet, so only TrueNAS can start it; use an administrator key, or start the VM in TrueNAS")

// offDomain answers for a VM that libvirt does not know. The restore of a
// stopped VM reads the state, and it can start the VM.
type offDomain struct{ libvirtsrc.Domains }

func (offDomain) DomainGetInfo(libvirt.Domain) (uint8, uint64, uint64, uint16, uint64, error) {
	return uint8(libvirt.DomainShutoff), 0, 0, 0, 0, nil
}

func (offDomain) DomainCreate(libvirt.Domain) error { return errNotDefined }

// resume continues a paused guest, or wakes a suspended guest. libvirt
// refuses DomainResume on a guest in ACPI S3 (pmsuspended). Such a guest
// needs DomainPmWakeup. The job reads the live state, because the
// poller snapshot can be old.
func (s *Store) resume(doms libvirtsrc.Domains, dom libvirt.Domain) error {
	state, _, _, _, _, err := doms.DomainGetInfo(dom)
	if err != nil {
		return err
	}
	if libvirt.DomainState(state) == libvirt.DomainPmsuspended {
		return doms.DomainPmWakeup(dom, 0)
	}
	return doms.DomainResume(dom)
}

// detailFor gives a finished job a human-readable closing line.
func (s *Store) detailFor(job *Job) string {
	switch job.Action {
	case ActionShutdown:
		return "shutdown requested — the guest decides how fast"
	case ActionReboot:
		return "reboot complete — the guest shut down and was started again"
	case ActionStart, ActionPause, ActionResume:
		return string(job.Action) + " requested"
	case ActionForceOff:
		return "force off sent"
	case ActionSyncClock:
		return "guest clock set from the host clock"
	default:
		return ""
	}
}

// sweepLocked drops jobs older than JobRetention. Called with the lock held.
func (s *Store) sweepLocked(now time.Time) {
	for id, j := range s.jobs {
		if now.Sub(j.Requested) > clocks.JobRetention {
			delete(s.jobs, id)
		}
	}
}

func (s *Store) logDebug(msg, domain string, err error) {
	s.cfg.Log.Debug(msg, "domain", domain, "err", err)
}

// stateNames renders an allowlist for error messages: "running or paused".
func stateNames(states map[string]bool) string {
	names := make([]string, 0, len(states))
	for name := range states {
		names = append(names, name)
	}
	return strings.Join(names, " or ")
}

// clone copies a job so callers cannot mutate the registry's copy.
// Steps get a real copy: the runner updates them under the lock, and a
// shared backing array would leak those writes into returned jobs.
func clone(j *Job) *Job {
	c := *j
	if len(j.Steps) > 0 {
		c.Steps = make([]JobStep, len(j.Steps))
		copy(c.Steps, j.Steps)
	}
	return &c
}
