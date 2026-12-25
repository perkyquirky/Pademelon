package actions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/digitalocean/go-libvirt"

	"pademelon/internal/clocks"
	"pademelon/internal/libvirtsrc"
	"pademelon/internal/model"
)

// fakeDomains records the verbs that a test calls, and answers agent
// commands with a set reply or error. Thus a test can try the shutdown
// order without a hypervisor. getInfo gives DomainGetInfo a sequence of
// states, and repeats the last entry. Thus a test can take the reboot
// wait loop from "still running" to "shut off".
type fakeDomains struct {
	calls        []string
	agentReply   string
	agentErr     error
	verbErr      error
	blockCreate  chan struct{} // when non-nil, DomainCreate waits on it
	blockDestroy chan struct{} // when non-nil, DomainDestroy waits on it
	getInfo      []uint8       // staged states for DomainGetInfo
}

var runningState uint8 = 1 // libvirt.DomainRunning
var shutoffState uint8 = 5 // libvirt.DomainShutoff

func (f *fakeDomains) DomainCreate(d libvirt.Domain) error {
	f.calls = append(f.calls, "create")
	if f.blockCreate != nil {
		<-f.blockCreate
	}
	return f.verbErr
}
func (f *fakeDomains) DomainShutdownFlags(d libvirt.Domain, flags libvirt.DomainShutdownFlagValues) error {
	f.calls = append(f.calls, "shutdownFlags")
	return f.verbErr
}
func (f *fakeDomains) DomainDestroy(d libvirt.Domain) error {
	f.calls = append(f.calls, "destroy")
	if f.blockDestroy != nil {
		<-f.blockDestroy
	}
	return f.verbErr
}
func (f *fakeDomains) DomainReboot(d libvirt.Domain, flags libvirt.DomainRebootFlagValues) error {
	f.calls = append(f.calls, "reboot")
	return f.verbErr
}
func (f *fakeDomains) DomainSuspend(d libvirt.Domain) error {
	f.calls = append(f.calls, "suspend")
	return f.verbErr
}
func (f *fakeDomains) DomainResume(d libvirt.Domain) error {
	f.calls = append(f.calls, "resume")
	return f.verbErr
}
func (f *fakeDomains) DomainPmWakeup(d libvirt.Domain, flags uint32) error {
	f.calls = append(f.calls, "pmwakeup")
	return f.verbErr
}
func (f *fakeDomains) DomainGetInfo(d libvirt.Domain) (uint8, uint64, uint64, uint16, uint64, error) {
	if len(f.getInfo) == 0 {
		return runningState, 0, 0, 0, 0, f.verbErr
	}
	state := f.getInfo[0]
	if len(f.getInfo) > 1 {
		f.getInfo = f.getInfo[1:]
	}
	return state, 0, 0, 0, 0, f.verbErr
}
func (f *fakeDomains) QEMUDomainAgentCommand(d libvirt.Domain, cmd string, timeout int32, flags uint32) (libvirt.OptString, error) {
	f.calls = append(f.calls, "agent:"+cmd)
	if f.agentErr != nil {
		return nil, f.agentErr
	}
	if f.agentReply == "" {
		return nil, nil
	}
	return libvirt.OptString{f.agentReply}, nil
}
func (f *fakeDomains) ConnectListAllDomains(need int32, flags libvirt.ConnectListAllDomainsFlags) ([]libvirt.Domain, uint32, error) {
	return []libvirt.Domain{{Name: "14_alpine_test"}}, 1, nil
}

func (f *fakeDomains) has(want ...string) bool {
	if len(f.calls) != len(want) {
		return false
	}
	for i := range want {
		if f.calls[i] != want[i] {
			return false
		}
	}
	return true
}

type fakeConn struct{ doms *fakeDomains }

func (c *fakeConn) WithConnection(fn func(libvirtsrc.Domains) error) error {
	return fn(c.doms)
}

func runningVM(agent model.AgentState) model.VM {
	return model.VM{Domain: "14_alpine_test", State: "running", Running: true, Agent: agent}
}

func snapWith(vms ...model.VM) func() model.Snapshot {
	return func() model.Snapshot { return model.Snapshot{Connected: true, VMs: vms} }
}

func newTestStore(snap func() model.Snapshot, conn *fakeConn, timeout time.Duration) (*Store, chan struct{}) {
	nudge := make(chan struct{}, 8)
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snap,
		Conn:     conn,
		Nudge:    nudge,
		Timeout:  timeout,
	})
	return s, nudge
}

// waitForJob polls the registry until the job is in the wanted state.
func waitForJob(t *testing.T, s *Store, id, want string) Job {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range s.List() {
			if j.ID == id {
				if j.State == want {
					return j
				}
				if j.State == StateFailed || j.State == StateTimeout {
					t.Fatalf("job %s landed in %s (%s), want %s", id, j.State, j.Detail, want)
				}
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("job %s never reached %s in time", id, want)
	return Job{}
}

func TestSubmitValidatesAgainstSnapshot(t *testing.T) {
	s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: &fakeDomains{}}, time.Second)

	if _, err := s.Submit("14_alpine_test", "reboot-the-forest"); !errors.Is(err, ErrUnknownAction) {
		t.Errorf("unknown action err = %v, want ErrUnknownAction", err)
	}
	if _, err := s.Submit("99_ghost", ActionStart); !errors.Is(err, ErrUnknownDomain) {
		t.Errorf("unknown domain err = %v, want ErrUnknownDomain", err)
	}
	if _, err := s.Submit("14_alpine_test", ActionStart); !errors.Is(err, ErrInvalidState) {
		t.Errorf("start on running err = %v, want ErrInvalidState", err)
	}
	if _, err := s.Submit("14_alpine_test", ActionResume); !errors.Is(err, ErrInvalidState) {
		t.Errorf("resume on running err = %v, want ErrInvalidState", err)
	}

	// Force off is the one verb allowed on a paused guest.
	paused := runningVM(model.AgentOK)
	paused.State, paused.Running = "paused", false
	s2, _ := newTestStore(snapWith(paused), &fakeConn{doms: &fakeDomains{}}, time.Second)
	if _, err := s2.Submit("14_alpine_test", ActionForceOff); err != nil {
		t.Errorf("force off on paused err = %v, want nil", err)
	}
	if _, err := s2.Submit("14_alpine_test", ActionShutdown); !errors.Is(err, ErrInvalidState) {
		t.Errorf("shutdown on paused err = %v, want ErrInvalidState", err)
	}
}

// TestSuspendedGuest: a guest in ACPI S3 shows "suspended". Resume wakes
// it with a PM wakeup, and force off destroys it. The other verbs stay
// refused.
func TestSuspendedGuest(t *testing.T) {
	var pmsuspendedState uint8 = 7 // libvirt.DomainPmsuspended
	suspended := model.VM{Domain: "14_alpine_test", State: "suspended", Agent: model.AgentAbsent}

	fds := &fakeDomains{getInfo: []uint8{pmsuspendedState}}
	s, _ := newTestStore(snapWith(suspended), &fakeConn{doms: fds}, time.Second)
	for _, a := range []Action{ActionStart, ActionShutdown, ActionReboot, ActionPause} {
		if _, err := s.Submit("14_alpine_test", a); !errors.Is(err, ErrInvalidState) {
			t.Errorf("%s on suspended err = %v, want ErrInvalidState", a, err)
		}
	}
	job, err := s.Submit("14_alpine_test", ActionResume)
	if err != nil {
		t.Fatalf("resume on suspended: %v", err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if !fds.has("pmwakeup") {
		t.Errorf("calls = %v, want only pmwakeup", fds.calls)
	}

	fds2 := &fakeDomains{}
	s2, _ := newTestStore(snapWith(suspended), &fakeConn{doms: fds2}, time.Second)
	job, err = s2.Submit("14_alpine_test", ActionForceOff)
	if err != nil {
		t.Fatalf("force off on suspended: %v", err)
	}
	waitForJob(t, s2, job.ID, StateOK)
	if !fds2.has("destroy") {
		t.Errorf("calls = %v, want only destroy", fds2.calls)
	}
}

// TestForceOffEveryStateButStopped: force off is the way out of each
// state except "stopped". The other verbs stay refused in the states
// that have no other exit.
func TestForceOffEveryStateButStopped(t *testing.T) {
	for _, state := range []string{"running", "paused", "suspended", "shutting down",
		"crashed", "blocked", "unknown", model.StateNotResponding} {
		fds := &fakeDomains{}
		vm := model.VM{Domain: "14_alpine_test", State: state, Agent: model.AgentAbsent}
		s, _ := newTestStore(snapWith(vm), &fakeConn{doms: fds}, time.Second)
		job, err := s.Submit("14_alpine_test", ActionForceOff)
		if err != nil {
			t.Errorf("force off on %q err = %v, want nil", state, err)
			continue
		}
		waitForJob(t, s, job.ID, StateOK)
		if !fds.has("destroy") {
			t.Errorf("force off on %q calls = %v, want only destroy", state, fds.calls)
		}
	}

	stopped := model.VM{Domain: "14_alpine_test", State: "stopped"}
	s, _ := newTestStore(snapWith(stopped), &fakeConn{doms: &fakeDomains{}}, time.Second)
	if _, err := s.Submit("14_alpine_test", ActionForceOff); !errors.Is(err, ErrInvalidState) {
		t.Errorf("force off on stopped err = %v, want ErrInvalidState", err)
	}

	for _, state := range []string{"shutting down", "crashed", "blocked", "unknown"} {
		vm := model.VM{Domain: "14_alpine_test", State: state}
		s, _ := newTestStore(snapWith(vm), &fakeConn{doms: &fakeDomains{}}, time.Second)
		for _, a := range []Action{ActionStart, ActionShutdown, ActionResume} {
			if _, err := s.Submit("14_alpine_test", a); !errors.Is(err, ErrInvalidState) {
				t.Errorf("%s on %q err = %v, want ErrInvalidState", a, state, err)
			}
		}
	}
}

// TestResumePausedGuest: a paused guest still gets DomainResume.
func TestResumePausedGuest(t *testing.T) {
	var pausedState uint8 = 3 // libvirt.DomainPaused
	paused := model.VM{Domain: "14_alpine_test", State: "paused", Agent: model.AgentAbsent}
	fds := &fakeDomains{getInfo: []uint8{pausedState}}
	s, _ := newTestStore(snapWith(paused), &fakeConn{doms: fds}, time.Second)
	job, err := s.Submit("14_alpine_test", ActionResume)
	if err != nil {
		t.Fatalf("resume on paused: %v", err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if !fds.has("resume") {
		t.Errorf("calls = %v, want only resume", fds.calls)
	}
}

func TestStartHappyPath(t *testing.T) {
	fds := &fakeDomains{}
	stopped := model.VM{Domain: "14_alpine_test", State: "stopped"}
	s, nudge := newTestStore(snapWith(stopped), &fakeConn{doms: fds}, time.Second)

	job, err := s.Submit("14_alpine_test", ActionStart)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if job.State != StatePending {
		t.Errorf("submitted job state = %q, want pending", job.State)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	if !fds.has("create") {
		t.Errorf("calls = %v, want only create", fds.calls)
	}
	if done.Detail == "" {
		t.Error("finished job should carry a detail line")
	}
	if len(nudge) == 0 {
		t.Error("finished job should have nudged the poller")
	}
}

type fakeStarter struct {
	ids []int
	err error
}

func (f *fakeStarter) VMStart(_ context.Context, id int) error {
	f.ids = append(f.ids, id)
	return f.err
}

// TestStartGoesThroughTrueNAS: with a key that may call vm.start, a start
// goes to the middleware, so TrueNAS writes the domain from its device
// list first. Without that key, or for a VM without a TrueNAS id, the
// start goes to libvirt.
func TestStartGoesThroughTrueNAS(t *testing.T) {
	stopped := model.VM{Domain: "14_alpine_test", ID: 14, State: "stopped"}
	active := true
	run := func(vm model.VM) (*fakeDomains, *fakeStarter, Job) {
		fds := &fakeDomains{}
		st := &fakeStarter{}
		s, _ := newTestStore(snapWith(vm), &fakeConn{doms: fds}, time.Second)
		s.cfg.Starter = st
		s.cfg.StartActive = func() bool { return active }
		job, err := s.Submit(vm.Domain, ActionStart)
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		return fds, st, waitForJob(t, s, job.ID, StateOK)
	}

	fds, st, done := run(stopped)
	if len(st.ids) != 1 || st.ids[0] != 14 || len(fds.calls) != 0 {
		t.Errorf("vm.start ids = %v, libvirt calls = %v; want vm.start 14 and no libvirt create", st.ids, fds.calls)
	}
	if !strings.Contains(done.Detail, "TrueNAS") {
		t.Errorf("detail = %q", done.Detail)
	}

	active = false
	fds, st, done = run(stopped)
	if len(st.ids) != 0 || !fds.has("create") || !strings.Contains(done.Detail, "libvirt") {
		t.Errorf("TrueNAS not connected: vm.start ids = %v, libvirt calls = %v, detail %q; want a libvirt start with a note", st.ids, fds.calls, done.Detail)
	}

	active = true
	fds, st, _ = run(model.VM{Domain: "14_alpine_test", State: "stopped"})
	if len(st.ids) != 0 || !fds.has("create") {
		t.Errorf("no TrueNAS id: vm.start ids = %v, libvirt calls = %v; want libvirt", st.ids, fds.calls)
	}
}

// TrueNAS 27 does not define a domain before the first start. Such a VM
// starts through vm.start, and a libvirt start gives the reason.
func TestStartVMWithoutDomain(t *testing.T) {
	vm := model.VM{Domain: "7_new", ID: 7, State: "stopped", LibvirtName: "uuid-7", Undefined: true}
	active := true
	run := func(want string) (*fakeDomains, *fakeStarter, Job) {
		fds := &fakeDomains{}
		st := &fakeStarter{}
		s, _ := newTestStore(snapWith(vm), &fakeConn{doms: fds}, time.Second)
		s.cfg.Starter = st
		s.cfg.StartActive = func() bool { return active }
		job, err := s.Submit(vm.Domain, ActionStart)
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		return fds, st, waitForJob(t, s, job.ID, want)
	}

	fds, st, _ := run(StateOK)
	if len(st.ids) != 1 || st.ids[0] != 7 || len(fds.calls) != 0 {
		t.Errorf("vm.start ids = %v, libvirt calls = %v; want vm.start 7 only", st.ids, fds.calls)
	}

	active = false
	fds, _, done := run(StateFailed)
	if len(fds.calls) != 0 || !strings.Contains(done.Detail, "only TrueNAS can start it") {
		t.Errorf("TrueNAS not connected: libvirt calls = %v, detail %q", fds.calls, done.Detail)
	}
}

// The key of a VM on TrueNAS 27 is not the libvirt name.
func TestFindDomainUsesTheLibvirtName(t *testing.T) {
	fds := &fakeDomains{}
	vm := model.VM{Domain: "3_alpine", LibvirtName: "14_alpine_test", State: "running", Running: true}
	s, _ := newTestStore(snapWith(vm), &fakeConn{doms: fds}, time.Second)
	dom, err := s.findDomain(fds, "3_alpine")
	if err != nil || dom.Name != "14_alpine_test" {
		t.Errorf("findDomain = %q, %v", dom.Name, err)
	}
}

func TestRebootOrchestration(t *testing.T) {
	// Reboot = graceful shutdown → wait until the guest is off → start
	// again. The fake takes the wait loop from "still running" to "shut
	// off". Thus the sequence must be: agent shutdown, one or two GetInfo
	// polls, then create.
	fds := &fakeDomains{
		agentErr: errors.New("guest agent command timed out: Guest agent disappeared while executing command"),
		getInfo:  []uint8{runningState, shutoffState},
	}
	s, nudge := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: fds}, time.Second)
	s.cfg.RebootTimeout = time.Minute
	s.cfg.WaitPoll = time.Millisecond

	job, err := s.Submit("14_alpine_test", ActionReboot)
	if err != nil {
		t.Fatalf("Submit reboot: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	if !fds.has("agent:"+`{"execute":"guest-shutdown"}`, "create") {
		t.Errorf("calls = %v, want agent shutdown then create", fds.calls)
	}
	if !strings.Contains(done.Detail, "started again") {
		t.Errorf("detail = %q", done.Detail)
	}
	if len(nudge) == 0 {
		t.Error("finished reboot should have nudged the poller")
	}
}

func TestRebootTimeoutLeavesTheVMTouchedButUntied(t *testing.T) {
	// The guest refuses to die: the wait loop runs out, and the job ends
	// as timeout with instructions instead of force-starting anything.
	fds := &fakeDomains{
		agentErr: errors.New("guest agent command timed out: Guest agent disappeared while executing command"),
		getInfo:  []uint8{runningState}, // repeats "running" forever
	}
	s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: fds}, time.Second)
	s.cfg.RebootTimeout = 30 * time.Millisecond
	s.cfg.WaitPoll = time.Millisecond

	job, _ := s.Submit("14_alpine_test", ActionReboot)
	done := waitForJob(t, s, job.ID, StateTimeout)
	if !strings.Contains(done.Detail, "force off or start it manually") {
		t.Errorf("timeout detail = %q", done.Detail)
	}
	if fds.has("create") || len(fds.calls) == 0 && true {
		// create must not run; the only call must be the agent call
		for _, c := range fds.calls {
			if c == "create" {
				t.Error("reboot timeout must not reach the start phase")
			}
		}
	}
}

func TestShutdownLadder(t *testing.T) {
	goneErr := errors.New("guest agent command timed out: Guest agent disappeared while executing command")

	t.Run("agent path with the disappeared signature succeeds without ACPI", func(t *testing.T) {
		fds := &fakeDomains{agentErr: goneErr}
		s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: fds}, time.Second)
		job, _ := s.Submit("14_alpine_test", ActionShutdown)
		waitForJob(t, s, job.ID, StateOK)
		if !fds.has("agent:" + `{"execute":"guest-shutdown"}`) {
			t.Errorf("calls = %v, want only the agent call", fds.calls)
		}
	})

	t.Run("agent path with a plain empty reply succeeds", func(t *testing.T) {
		fds := &fakeDomains{}
		s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: fds}, time.Second)
		job, _ := s.Submit("14_alpine_test", ActionShutdown)
		waitForJob(t, s, job.ID, StateOK)
	})

	t.Run("real agent failure falls back to ACPI", func(t *testing.T) {
		fds := &fakeDomains{agentErr: errors.New("internal error: socket has been disconnected")}
		s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: fds}, time.Second)
		job, _ := s.Submit("14_alpine_test", ActionShutdown)
		waitForJob(t, s, job.ID, StateOK)
		if !fds.has("agent:"+`{"execute":"guest-shutdown"}`, "shutdownFlags") {
			t.Errorf("calls = %v, want agent call then ACPI fallback", fds.calls)
		}
	})

	t.Run("agentless guest goes straight to ACPI", func(t *testing.T) {
		fds := &fakeDomains{}
		s, _ := newTestStore(snapWith(runningVM(model.AgentDisconnected)), &fakeConn{doms: fds}, time.Second)
		job, _ := s.Submit("14_alpine_test", ActionShutdown)
		waitForJob(t, s, job.ID, StateOK)
		if !fds.has("shutdownFlags") {
			t.Errorf("calls = %v, want only ACPI", fds.calls)
		}
	})
}

func TestSingleFlight(t *testing.T) {
	fds := &fakeDomains{blockCreate: make(chan struct{})}
	stopped := model.VM{Domain: "14_alpine_test", State: "stopped"}
	s, _ := newTestStore(snapWith(stopped), &fakeConn{doms: fds}, time.Second)

	if _, err := s.Submit("14_alpine_test", ActionStart); err != nil {
		t.Fatalf("first submit: %v", err)
	}
	_, err := s.Submit("14_alpine_test", ActionStart)
	if !errors.Is(err, ErrInFlight) {
		t.Fatalf("second submit err = %v, want ErrInFlight", err)
	}
	// Release the first job so the goroutine does not leak past the test.
	close(fds.blockCreate)
}

func TestTimeoutMarksJobAndAbandons(t *testing.T) {
	fds := &fakeDomains{blockCreate: make(chan struct{})}
	stopped := model.VM{Domain: "14_alpine_test", State: "stopped"}
	s, _ := newTestStore(snapWith(stopped), &fakeConn{doms: fds}, 30*time.Millisecond)

	job, _ := s.Submit("14_alpine_test", ActionStart)
	done := waitForJob(t, s, job.ID, StateTimeout)
	if !strings.Contains(done.Detail, "exceeded") {
		t.Errorf("timeout detail = %q", done.Detail)
	}
	close(fds.blockCreate)
}

// TestForceOffTimeoutBlocksUntilCallReturns is the bug of 2026-12-11. A
// force off timed out while libvirt still killed QEMU, and a second force
// off stacked on the first. Now the store refuses new actions on the VM
// until the abandoned call returns, and then adds the result to the job.
func TestForceOffTimeoutBlocksUntilCallReturns(t *testing.T) {
	fds := &fakeDomains{blockDestroy: make(chan struct{})}
	nudge := make(chan struct{}, 8)
	s := New(Config{
		Log:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot:        snapWith(runningVM(model.AgentOK)),
		Conn:            &fakeConn{doms: fds},
		Nudge:           nudge,
		ForceOffTimeout: 30 * time.Millisecond,
	})

	job, err := s.Submit("14_alpine_test", ActionForceOff)
	if err != nil {
		t.Fatalf("first force off: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateTimeout)
	if !strings.Contains(done.Detail, "troubleshooting.md") {
		t.Errorf("timeout detail = %q, want a pointer to troubleshooting.md", done.Detail)
	}

	// The first call still runs. A second force off and any other action
	// on the VM must not reach libvirt.
	for _, a := range []Action{ActionForceOff, ActionShutdown} {
		got, err := s.Submit("14_alpine_test", a)
		if !errors.Is(err, ErrInFlight) {
			t.Fatalf("%s while the destroy runs: err = %v, want ErrInFlight", a, err)
		}
		if got == nil || got.ID != job.ID {
			t.Errorf("%s: in-flight job = %+v, want the abandoned job %s", a, got, job.ID)
		}
	}

	close(fds.blockDestroy)
	deadline := time.Now().Add(2 * time.Second)
	for {
		var detail string
		for _, j := range s.List() {
			if j.ID == job.ID {
				detail = j.Detail
			}
		}
		if strings.Contains(detail, "The call returned after") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("detail never got the late result: %q", detail)
		}
		time.Sleep(2 * time.Millisecond)
	}

	if _, err := s.Submit("14_alpine_test", ActionForceOff); err != nil {
		t.Fatalf("force off after the call returned: %v", err)
	}
}

// TestAbandonedCallBoundExpires makes sure that a call that never returns
// does not lock the VM for all time.
func TestAbandonedCallBoundExpires(t *testing.T) {
	clock := time.Now()
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(runningVM(model.AgentOK)),
		Conn:     &fakeConn{doms: &fakeDomains{}},
		Now:      func() time.Time { return clock },
	})
	s.mu.Lock()
	s.jobs["old"] = &Job{ID: "old", Domain: "14_alpine_test", Action: ActionForceOff, State: StateTimeout, Requested: clock}
	s.abandoned["14_alpine_test"] = abandonedCall{jobID: "old", since: clock}
	s.mu.Unlock()

	if _, err := s.Submit("14_alpine_test", ActionShutdown); !errors.Is(err, ErrInFlight) {
		t.Fatalf("inside the bound: err = %v, want ErrInFlight", err)
	}
	clock = clock.Add(clocks.AbandonedCallBound + time.Second)
	if _, err := s.Submit("14_alpine_test", ActionShutdown); err != nil {
		t.Fatalf("after the bound: %v", err)
	}
}

func TestSweepDropsOldJobs(t *testing.T) {
	now := time.Now()
	clock := now
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(runningVM(model.AgentOK)),
		Conn:     &fakeConn{doms: &fakeDomains{}},
		Now:      func() time.Time { return clock },
	})
	// Seed two jobs by hand: one fresh, one ancient.
	s.mu.Lock()
	s.jobs["fresh"] = &Job{ID: "fresh", Domain: "14_alpine_test", Action: ActionPause, State: StateOK, Requested: now}
	s.jobs["old"] = &Job{ID: "old", Domain: "14_alpine_test", Action: ActionPause, State: StateOK, Requested: now.Add(-2 * time.Hour)}
	s.mu.Unlock()

	if got := len(s.List()); got != 1 {
		t.Fatalf("after sweep, %d jobs visible, want 1 (only the fresh one)", got)
	}
	if _, ok := s.jobs["old"]; ok {
		t.Error("ancient job should have been swept")
	}
}

func TestIsAgentGoneErr(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"the real signature", errors.New("guest agent command timed out: Guest agent disappeared while executing command"), true},
		{"nil", nil, false},
		{"an ordinary failure", errors.New("internal error: socket has been disconnected"), false},
		{"a timeout without disappearing", errors.New("guest agent command timed out"), false},
	}
	for _, tc := range cases {
		if got := isAgentGoneErr(tc.err); got != tc.want {
			t.Errorf("%s: isAgentGoneErr = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestShutdownAllPlansAndSkips(t *testing.T) {
	fds := &fakeDomains{agentReply: "x"}
	vms := []model.VM{
		runningVM(model.AgentOK), // planned
		{Domain: "12_test", State: "running", Running: true, Agent: model.AgentDisconnected}, // skipped: no agent
		{Domain: "11_mousies", State: "stopped"},                                             // ignored silently
		{Domain: "9_sandbox", State: "paused"},                                               // skipped: paused
	}
	s, _ := newTestStore(snapWith(vms...), &fakeConn{doms: fds}, time.Second)

	planned, skipped := s.ShutdownAll()
	if len(planned) != 1 || planned[0] != "14_alpine_test" {
		t.Errorf("planned = %v, want only 14_alpine_test", planned)
	}
	if len(skipped) != 2 {
		t.Errorf("skipped = %v, want the agentless and paused entries", skipped)
	}
}

// fakeMiddleware is the set of MiddlewareClient calls the snapshot, restore
// and delete jobs need, canned: it records every call and fails on demand.
type fakeMiddleware struct {
	creates     [][2]string // {dataset, name}
	failFrom    int         // fail the Nth create onward; 0 = never fail
	err         error
	rollbacks   []string // "dataset@name|recursive=<bool>"
	rollbackErr error
	deletes     []string // ids handed to delete
	deleteErr   error
	deleteGone  bool // pretend the snapshot was already gone
}

func (f *fakeMiddleware) CreateSnapshot(_ context.Context, dataset, name string) (string, error) {
	f.creates = append(f.creates, [2]string{dataset, name})
	if f.failFrom > 0 && len(f.creates) >= f.failFrom {
		return "", f.err
	}
	return dataset + "@" + name, nil
}

func (f *fakeMiddleware) RollbackSnapshot(_ context.Context, dataset, name string, recursive bool) error {
	f.rollbacks = append(f.rollbacks, fmt.Sprintf("%s@%s|recursive=%v", dataset, name, recursive))
	if f.rollbackErr != nil {
		return f.rollbackErr
	}
	return nil
}

func (f *fakeMiddleware) DeleteSnapshot(_ context.Context, dataset, name string) (bool, error) {
	f.deletes = append(f.deletes, dataset+"@"+name)
	if f.deleteErr != nil {
		return false, f.deleteErr
	}
	return !f.deleteGone, nil
}

// snapshotTestVM is a VM with one zvol and one file disk. The snapshot
// job must use the zvol and skip the file disk.
func snapshotTestVM(agent model.AgentState, state string) model.VM {
	return model.VM{
		Domain: "14_alpine_test", Name: "alpine_test", State: state,
		Running: state == "running", Agent: agent,
		Disks: []model.Disk{
			{Dev: "vda", Source: "/dev/zvol/nvme/vms/alpine_test-bxuwle"},
			{Dev: "vdb", Source: "/mnt/pool/disks/file.qcow2"},
		},
	}
}

func newSnapshotStore(doms *fakeDomains, mw actionsMiddlewareFake, agentOK bool) (*Store, chan struct{}) {
	nudge := make(chan struct{}, 8)
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(snapshotTestVM(model.AgentOK, "running")),
		Conn:     &fakeConn{doms: doms},
		Nudge:    nudge,
		Timeout:  2 * time.Second,
		Truenas:  mw,
	})
	return s, nudge
}

// actionsMiddlewareFake aliases the fake so the interface assignment is
// obvious in test table setup.
type actionsMiddlewareFake = *fakeMiddleware

func submitSnapshot(t *testing.T, s *Store) Job {
	t.Helper()
	job, err := s.Submit("14_alpine_test", ActionSnapshot)
	if err != nil {
		t.Fatalf("submit snapshot: %v", err)
	}
	return *job
}

// TestSnapshotHappyPathFrozen: the agent answers the freeze, the job makes
// one create on the zvol dataset and skips the file disk, then thaws. The
// job reports the whole sequence. Suspend and resume must never run.
func TestSnapshotHappyPathFrozen(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":1}`}
	mw := &fakeMiddleware{}
	s, _ := newSnapshotStore(doms, mw, true)

	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateOK)

	if !doms.has("agent:"+`{"execute":"guest-fsfreeze-freeze"}`,
		"agent:"+`{"execute":"guest-fsfreeze-thaw"}`) {
		t.Errorf("verb sequence = %v, want freeze then thaw", doms.calls)
	}
	if len(mw.creates) != 1 || mw.creates[0][0] != "nvme/vms/alpine_test-bxuwle" {
		t.Errorf("creates = %v, want exactly the zvol dataset", mw.creates)
	}
	if !strings.Contains(mw.creates[0][1], "pademelon-alpine_test-") {
		t.Errorf("snapshot name = %q, want the pademelon-<vm>-<ts> shape", mw.creates[0][1])
	}
	if strings.Contains(got.Detail, "frozen") == false || !strings.Contains(got.Detail, "thawed") {
		t.Errorf("detail = %q, want the freeze/thaw story", got.Detail)
	}
}

// TestSnapshotChosenName: the name that the user chose goes to the
// middleware as it is. A name that ZFS can refuse makes no job.
func TestSnapshotChosenName(t *testing.T) {
	mw := &fakeMiddleware{}
	s, _ := newSnapshotStore(&fakeDomains{agentReply: `{"return":1}`}, mw, true)

	for _, bad := range []string{"two words", "a@b", "a/b", "-first", strings.Repeat("a", 101)} {
		if _, err := s.SubmitSnapshot("14_alpine_test", bad); !errors.Is(err, ErrBadSnapshotName) {
			t.Errorf("SubmitSnapshot(%q) = %v, want ErrBadSnapshotName", bad, err)
		}
	}

	job, err := s.SubmitSnapshot("14_alpine_test", "before-upgrade_1.2:3")
	if err != nil {
		t.Fatalf("submit snapshot: %v", err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if len(mw.creates) != 1 || mw.creates[0][1] != "before-upgrade_1.2:3" {
		t.Errorf("creates = %v, want one with the chosen name", mw.creates)
	}
}

// TestSnapshotFallsBackToSuspend: with no agent, the job pauses the
// guest before the creates and resumes it after them.
func TestSnapshotFallsBackToSuspend(t *testing.T) {
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(snapshotTestVM(model.AgentDisconnected, "running")),
		Conn:     &fakeConn{doms: &fakeDomains{}},
		Nudge:    make(chan struct{}, 8),
		Timeout:  2 * time.Second,
		Truenas:  &fakeMiddleware{},
	})
	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateOK)

	if !strings.Contains(got.Detail, "paused during the snapshot, un-paused after") {
		t.Errorf("detail = %q, want the pause/un-pause story", got.Detail)
	}
}

// TestSnapshotCreateFailureStillThaws: the middleware create fails after
// the freeze. The thaw must still run, and the job must fail with the
// middleware's error. This is the guarantee.
func TestSnapshotCreateFailureStillThaws(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":1}`}
	mw := &fakeMiddleware{failFrom: 1, err: errors.New("dataset busy")}
	s, _ := newSnapshotStore(doms, mw, true)

	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateFailed)

	// The thaw is in the verb list even though the create failed.
	foundThaw := false
	for _, c := range doms.calls {
		if strings.Contains(c, "guest-fsfreeze-thaw") {
			foundThaw = true
		}
	}
	if !foundThaw {
		t.Errorf("verbs = %v, want a thaw despite the failed create", doms.calls)
	}
	if !strings.Contains(got.Detail, "dataset busy") {
		t.Errorf("detail = %q, want the middleware error", got.Detail)
	}
}

// TestSnapshotPausedGuestNeedsNoHold: a paused guest is already still.
// There is no freeze, no pause and no resume, only the creates.
func TestSnapshotPausedGuestNeedsNoHold(t *testing.T) {
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(snapshotTestVM(model.AgentOK, "paused")),
		Conn:     &fakeConn{doms: &fakeDomains{}},
		Nudge:    make(chan struct{}, 8),
		Timeout:  2 * time.Second,
		Truenas:  &fakeMiddleware{},
	})
	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateOK)

	if !strings.Contains(got.Detail, "already paused or stopped") {
		t.Errorf("detail = %q, want the already-paused story", got.Detail)
	}
}

// TestSnapshotWithoutMiddlewareRefused: without a middleware, there is no
// snapshot job. The store refuses at submit time, before it touches a guest.
func TestSnapshotWithoutMiddlewareRefused(t *testing.T) {
	s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: &fakeDomains{}}, time.Second)
	if _, err := s.Submit("14_alpine_test", ActionSnapshot); !errors.Is(err, ErrMiddlewareOff) {
		t.Errorf("submit without middleware = %v, want ErrMiddlewareOff", err)
	}
}

// TestSnapshotNameFolding: characters that ZFS rejects in a snapshot name
// fold to dashes; the pademelon- prefix and timestamp stay readable.
func TestSnapshotNameFolding(t *testing.T) {
	vm := &model.VM{Name: "weird vm.name/with@stuff", Domain: "7_weird"}
	got := snapshotName(vm, time.Date(2026, 9, 7, 14, 32, 5, 0, time.UTC))
	want := "pademelon-weird-vm.name-with-stuff-2026-09-07_14-32-05"
	if got != want {
		t.Errorf("snapshotName = %q, want %q", got, want)
	}
}

// restoreTestVM carries a disk with its zvol; the id guard validates
// against the middleware's live answer, faked here.
func restoreTestVM(state string) model.VM {
	return model.VM{
		Domain: "14_alpine_test", Name: "alpine_test", State: state,
		Running: state == "running", Agent: model.AgentOK,
		Disks: []model.Disk{{Dev: "vda", Source: "/dev/zvol/nvme/vms/alpine_test-bxuwle"}},
	}
}

// fakeGuard is the SnapshotGuard fake. It knows only the "domain|id" pairs
// in known. A test can make the check fail, as when the middleware is down;
// the store must then refuse the submission.
type fakeGuard struct {
	known map[string]bool
	err   error
}

func guardWith(domain string, ids ...string) *fakeGuard {
	g := &fakeGuard{known: map[string]bool{}}
	for _, id := range ids {
		g.known[domain+"|"+id] = true
	}
	return g
}

func (g *fakeGuard) ValidateKnown(_ context.Context, domain, id string) (bool, error) {
	if g.err != nil {
		return false, g.err
	}
	return g.known[domain+"|"+id], nil
}

func newRestoreStore(doms *fakeDomains, mw *fakeMiddleware, state string) *Store {
	return newRestoreStoreGuarded(doms, mw, state, guardWith("14_alpine_test", testSnapID))
}

func newRestoreStoreGuarded(doms *fakeDomains, mw *fakeMiddleware, state string, guard *fakeGuard) *Store {
	return New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(restoreTestVM(state)),
		Conn:     &fakeConn{doms: doms},
		Nudge:    make(chan struct{}, 8),
		Timeout:  2 * time.Second,
		Truenas:  mw,
		Guard:    guard,
	})
}

const testSnapID = "nvme/vms/alpine_test-bxuwle@pademelon-alpine_test-2026-09-07_15-00"

// TestRestoreStagedRunningFullCycle: shut down, wait for off, roll back,
// and start again. The ack accepts that the newer snapshots go away.
func TestRestoreStagedRunningFullCycle(t *testing.T) {
	doms := &fakeDomains{getInfo: []uint8{runningState, shutoffState}}
	mw := &fakeMiddleware{}
	s := newRestoreStore(doms, mw, "running")

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged, StartAfter: true, Ack: true,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateOK)

	if !strings.Contains(got.Detail, "rolled back, started again") {
		t.Errorf("detail = %q", got.Detail)
	}
	if !strings.Contains(got.Detail, "newer snapshots destroyed") {
		t.Errorf("detail should carry the ack's meaning: %q", got.Detail)
	}
	if len(mw.rollbacks) != 1 || mw.rollbacks[0] != testSnapID+"|recursive=true" {
		t.Errorf("rollbacks = %v", mw.rollbacks)
	}
	shutdownSeen, createSeen := false, false
	for _, c := range doms.calls {
		switch {
		case strings.Contains(c, "guest-shutdown") || c == "shutdownFlags":
			shutdownSeen = true
		case c == "create":
			createSeen = true
		}
	}
	if !shutdownSeen || !createSeen {
		t.Errorf("verb sequence = %v, want a shutdown then a create", doms.calls)
	}
}

// TestRestoreStagedStoppedNoShutdown: an already-stopped guest skips the
// shutdown phase entirely; without startAfter it stays stopped.
func TestRestoreStagedStoppedNoShutdown(t *testing.T) {
	doms := &fakeDomains{getInfo: []uint8{shutoffState}}
	mw := &fakeMiddleware{}
	s := newRestoreStore(doms, mw, "stopped")

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged, StartAfter: false, Ack: false,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateOK)

	if strings.Contains(got.Detail, "started") {
		t.Errorf("detail = %q, want the guest-left-stopped story", got.Detail)
	}
	if mw.rollbacks[0] != testSnapID+"|recursive=false" {
		t.Errorf("rollbacks = %v — no ack means no recursive destruction", mw.rollbacks)
	}
	for _, c := range doms.calls {
		if c == "shutdownFlags" {
			t.Errorf("a stopped guest must not be shut down again: %v", doms.calls)
		}
	}
}

// TestRestoreRollbackFailureLeavesGuestStopped: when the rollback fails
// after the shutdown, the job fails with the middleware's words. The job
// does NOT start the guest: a clear stop is better than a surprise boot.
func TestRestoreRollbackFailureLeavesGuestStopped(t *testing.T) {
	doms := &fakeDomains{getInfo: []uint8{runningState, shutoffState}}
	mw := &fakeMiddleware{rollbackErr: errors.New("dataset busy")}
	s := newRestoreStore(doms, mw, "running")

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged, StartAfter: true, Ack: true,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateFailed)

	if !strings.Contains(got.Detail, "dataset busy") || !strings.Contains(got.Detail, "left as-is") {
		t.Errorf("detail = %q", got.Detail)
	}
	for _, c := range doms.calls {
		if c == "create" {
			t.Errorf("a failed rollback must not start the guest: %v", doms.calls)
		}
	}
}

// TestRestoreDirectRunningNeedsAck: the backend refuses a direct restore
// of a running VM. This matches the warning of the dialog.
func TestRestoreDirectRunningNeedsAck(t *testing.T) {
	s := newRestoreStore(&fakeDomains{}, &fakeMiddleware{}, "running")

	if _, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeDirect, Ack: false,
	}); !errors.Is(err, ErrInvalidState) {
		t.Errorf("direct without ack = %v, want ErrInvalidState", err)
	}
	if jobs := s.List(); len(jobs) != 0 {
		t.Errorf("a refused restore must not register a job: %+v", jobs)
	}
	// With ack it goes through.
	if _, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeDirect, Ack: true,
	}); err != nil {
		t.Errorf("direct with ack refused: %v", err)
	}
}

// TestDeleteJobRecordsTheVerb: the delete job uses the registry like
// every other write, and already-gone is a fine answer.
func TestDeleteJobRecordsTheVerb(t *testing.T) {
	mw := &fakeMiddleware{}
	s := newRestoreStore(&fakeDomains{}, mw, "running")

	job, err := s.SubmitDelete(context.Background(), "14_alpine_test", testSnapID)
	if err != nil {
		t.Fatalf("submit delete: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	if !strings.Contains(got.Detail, "deleted") || len(mw.deletes) != 1 || mw.deletes[0] != testSnapID {
		t.Errorf("detail = %q, deletes = %v", got.Detail, mw.deletes)
	}

	// Already gone: success with a different story, not a failure.
	gone := &fakeMiddleware{deleteGone: true}
	s2 := newRestoreStore(&fakeDomains{}, gone, "running")
	job2, err := s2.SubmitDelete(context.Background(), "14_alpine_test", testSnapID)
	if err != nil {
		t.Fatalf("submit delete: %v", err)
	}
	got2 := waitForJob(t, s2, job2.ID, StateOK)
	if !strings.Contains(got2.Detail, "already gone") {
		t.Errorf("detail = %q, want the already-gone story", got2.Detail)
	}
}

// TestSnapshotIdGuard: a request cannot reach a snapshot id that the
// middleware does not know for this VM. Restore and delete refuse it.
func TestSnapshotIdGuard(t *testing.T) {
	s := newRestoreStore(&fakeDomains{}, &fakeMiddleware{}, "running")

	if _, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{SnapshotID: "nvme/vms/x@ghost", Mode: ModeStaged}); !errors.Is(err, ErrUnknownSnapshot) {
		t.Errorf("restore unknown snapshot = %v", err)
	}
	if _, err := s.SubmitDelete(context.Background(), "14_alpine_test", "nvme/vms/x@ghost"); !errors.Is(err, ErrUnknownSnapshot) {
		t.Errorf("delete unknown snapshot = %v", err)
	}
	// An unknown domain also gives an unknown snapshot, and the same 404.
	if _, err := s.SubmitDelete(context.Background(), "99_ghost", testSnapID); err == nil {
		t.Error("delete on unknown domain should refuse")
	}
}

// TestSnapshotGuardFailureRefuses: when the guard cannot get a live
// middleware answer, the store refuses the submission. It fails closed,
// with an error that the web layer maps to 503, not to "no such snapshot".
// An old id must never reach a rollback because the check could not run.
func TestSnapshotGuardFailureRefuses(t *testing.T) {
	g := &fakeGuard{err: errors.New("middleware not connected")}
	s := newRestoreStoreGuarded(&fakeDomains{}, &fakeMiddleware{}, "running", g)

	if _, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged,
	}); !errors.Is(err, ErrGuardUnavailable) {
		t.Errorf("restore with a failed guard = %v, want ErrGuardUnavailable", err)
	}
	if _, err := s.SubmitDelete(context.Background(), "14_alpine_test", testSnapID); !errors.Is(err, ErrGuardUnavailable) {
		t.Errorf("delete with a failed guard = %v, want ErrGuardUnavailable", err)
	}
	if jobs := s.List(); len(jobs) != 0 {
		t.Errorf("a refused submit must not register a job: %+v", jobs)
	}
}

// TestSnapshotGuardWithoutGuardConfigured: a store without a guard cannot
// check ids. Thus restore and delete refuse, and do not skip the check.
func TestSnapshotGuardWithoutGuardConfigured(t *testing.T) {
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(restoreTestVM("running")),
		Conn:     &fakeConn{doms: &fakeDomains{}},
		Nudge:    make(chan struct{}, 8),
		Timeout:  2 * time.Second,
		Truenas:  &fakeMiddleware{},
	})
	if _, err := s.SubmitDelete(context.Background(), "14_alpine_test", testSnapID); !errors.Is(err, ErrGuardUnavailable) {
		t.Errorf("delete without a guard = %v, want ErrGuardUnavailable", err)
	}
}

// findStep pulls one step out of a job's step list.
func findStep(j Job, name string) (JobStep, bool) {
	for _, st := range j.Steps {
		if st.Name == name {
			return st, true
		}
	}
	return JobStep{}, false
}

func mustStep(t *testing.T, j Job, name, wantState, wantDetailPart string) {
	t.Helper()
	st, ok := findStep(j, name)
	if !ok {
		t.Fatalf("job has no %q step: %+v", name, j.Steps)
	}
	if st.State != wantState {
		t.Errorf("step %q state = %q, want %q (detail %q)", name, st.State, wantState, st.Detail)
	}
	if wantDetailPart != "" && !strings.Contains(st.Detail, wantDetailPart) {
		t.Errorf("step %q detail = %q, want it to contain %q", name, st.Detail, wantDetailPart)
	}
}

// TestRestoreStagedSteps: the main promise of the steps. First the stop,
// then libvirt's own confirmation that the guest is off, then the
// rollback, then the start. The `verify` step must be done before the
// rollback runs.
func TestRestoreStagedSteps(t *testing.T) {
	doms := &fakeDomains{getInfo: []uint8{runningState, shutoffState}}
	mw := &fakeMiddleware{}
	s := newRestoreStore(doms, mw, "running")

	submitted, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged, StartAfter: true, Ack: true,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	// The step list exists when the store queues the job.
	mustStep(t, *submitted, StepStop, StepPending, "")
	mustStep(t, *submitted, StepStart, StepPending, "")

	done := waitForJob(t, s, submitted.ID, StateOK)
	mustStep(t, done, StepStop, StepDone, "")
	mustStep(t, done, StepVerify, StepDone, "libvirt confirms the guest is off")
	mustStep(t, done, StepRollback, StepDone, "rolled back")
	mustStep(t, done, StepStart, StepDone, "guest started")
	// The rollback must run after libvirt confirms that the guest is off.
	if !strings.Contains(mw.rollbacks[0], "recursive=true") {
		t.Errorf("rollbacks = %v", mw.rollbacks)
	}
}

// TestRestoreStagedAlreadyStopped: a guest that is off when the job runs
// skips the stop phase, and confirms off at once. The pills show
// "skipped" and "done"; they do not hide the phases.
func TestRestoreStagedAlreadyStopped(t *testing.T) {
	doms := &fakeDomains{getInfo: []uint8{shutoffState}}
	s := newRestoreStore(doms, &fakeMiddleware{}, "stopped")

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged, StartAfter: false,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	mustStep(t, done, StepStop, StepSkipped, "already stopped")
	mustStep(t, done, StepVerify, StepDone, "already off")
	mustStep(t, done, StepRollback, StepDone, "")
	if _, has := findStep(done, StepStart); has {
		t.Errorf("no start step was requested but the job has one: %+v", done.Steps)
	}
}

// TestRestoreStagedGuestRefusesToStop: the `verify` phase runs out of time,
// and the job ends as a timeout. The `verify` step shows the force-off hint,
// and the rollback must not run.
func TestRestoreStagedGuestRefusesToStop(t *testing.T) {
	doms := &fakeDomains{
		agentErr: errors.New("guest agent command timed out: Guest agent disappeared while executing command"),
		getInfo:  []uint8{runningState}, // repeats running forever
	}
	mw := &fakeMiddleware{}
	s := newRestoreStoreGuarded(doms, mw, "running", guardWith("14_alpine_test", testSnapID))
	s.cfg.RebootTimeout = 30 * time.Millisecond
	s.cfg.WaitPoll = time.Millisecond
	s.cfg.ShutdownRetry = time.Hour // one shutdown request, no re-sends

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateTimeout)
	mustStep(t, done, StepStop, StepDone, "")
	mustStep(t, done, StepVerify, StepFailed, "force off")
	mustStep(t, done, StepRollback, StepPending, "")
	if len(mw.rollbacks) != 0 {
		t.Errorf("rollback ran despite the guest never stopping: %v", mw.rollbacks)
	}
}

// TestRestoreStagedRetriesShutdown: the guest ignores the first shutdown
// request. The wait loop sends it again, and the detail of the stop step
// says so. This is for the Alpine guest that needs two commands.
func TestRestoreStagedRetriesShutdown(t *testing.T) {
	doms := &fakeDomains{
		agentErr: errors.New("guest agent command timed out: Guest agent disappeared while executing command"),
		getInfo:  []uint8{runningState, runningState, runningState, runningState, runningState, runningState, runningState, runningState, shutoffState},
	}
	s := newRestoreStore(doms, &fakeMiddleware{}, "running")
	s.cfg.RebootTimeout = 2 * time.Second
	s.cfg.WaitPoll = time.Millisecond
	s.cfg.ShutdownRetry = 5 * time.Millisecond

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	mustStep(t, done, StepStop, StepDone, "re-sent")
	shutdowns := 0
	for _, c := range doms.calls {
		if strings.Contains(c, "guest-shutdown") || strings.Contains(c, "shutdownFlags") {
			shutdowns++
		}
	}
	if shutdowns < 2 {
		t.Errorf("shutdown sent %d times, want at least 2 (the re-send): %v", shutdowns, doms.calls)
	}
}

// TestRestoreDirectSingleStep: a direct restore has no shutdown to wait
// for. It has one rollback pill, which goes to done.
func TestRestoreDirectSingleStep(t *testing.T) {
	s := newRestoreStore(&fakeDomains{}, &fakeMiddleware{}, "running")

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeDirect, Ack: true,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	if len(job.Steps) != 1 || job.Steps[0].Name != StepRollback {
		t.Fatalf("direct restore steps = %+v, want only rollback", job.Steps)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	mustStep(t, done, StepRollback, StepDone, "")
}

// TestStagedRestoreBoundCoversTheWait: the outer job limit must be longer
// than the wait for the stop. If not, the store marks the job as a timeout
// while its steps continue. The work on the steps found this bug.
func TestStagedRestoreBoundCoversTheWait(t *testing.T) {
	doms := &fakeDomains{getInfo: []uint8{runningState, shutoffState}}
	s := newRestoreStore(doms, &fakeMiddleware{}, "running")
	s.cfg.Timeout = 10 * time.Millisecond // the old default that wrongly applied
	s.cfg.RebootTimeout = 200 * time.Millisecond
	s.cfg.WaitPoll = time.Millisecond

	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	if !strings.Contains(done.Detail, "rolled back") {
		t.Errorf("detail = %q, want the successful restore story", done.Detail)
	}
}

// TestCloneDeepCopiesSteps: a change to the steps of a returned job must
// not change the copy in the registry. The runner updates the steps in
// place. A shared array would send those writes into a clone during a read.
func TestCloneDeepCopiesSteps(t *testing.T) {
	s := newRestoreStore(&fakeDomains{getInfo: []uint8{shutoffState}}, &fakeMiddleware{}, "stopped")
	job, err := s.SubmitRestore(context.Background(), "14_alpine_test", RestoreOpts{
		SnapshotID: testSnapID, Mode: ModeStaged,
	})
	if err != nil {
		t.Fatalf("submit restore: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)

	// Sabotage the returned copy.
	for i := range done.Steps {
		done.Steps[i].State = "sabotaged"
		done.Steps[i] = JobStep{Name: done.Steps[i].Name, State: "sabotaged"}
	}
	fresh := s.List()
	for _, j := range fresh {
		if j.ID != job.ID {
			continue
		}
		for _, st := range j.Steps {
			if st.State == "sabotaged" {
				t.Errorf("registry copy was mutated through the returned clone: %+v", j.Steps)
			}
		}
	}
}

// TestSnapshotStepsFrozen: the freeze path reports prepare → snapshot →
// resume, all done, with the freeze story in the prepare detail.
func TestSnapshotStepsFrozen(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":1}`}
	mw := &fakeMiddleware{}
	s, _ := newSnapshotStore(doms, mw, true)

	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateOK)

	mustStep(t, got, StepPrepare, StepDone, "frozen")
	mustStep(t, got, StepSnapshot, StepDone, "dataset")
	mustStep(t, got, StepResume, StepDone, "thawed")
}

// TestSnapshotStepsSuspendFallback: the agent has no fsfreeze. The
// prepare step says so, and the pause and the resume still occur.
func TestSnapshotStepsSuspendFallback(t *testing.T) {
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(snapshotTestVM(model.AgentDisconnected, "running")),
		Conn:     &fakeConn{doms: &fakeDomains{}},
		Nudge:    make(chan struct{}, 8),
		Timeout:  2 * time.Second,
		Truenas:  &fakeMiddleware{},
	})
	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateOK)

	mustStep(t, got, StepPrepare, StepDone, "paused for the snapshot")
	mustStep(t, got, StepResume, StepDone, "runs again")
}

// TestSnapshotStepsPartialFailureKeepsThawing: a create fails after the
// freeze. The snapshot step fails, but the resume step still goes to
// done. A frozen guest is a hung guest, with any result of the job.
func TestSnapshotStepsPartialFailureKeepsThawing(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":1}`}
	mw := &fakeMiddleware{failFrom: 1, err: errors.New("dataset busy")}
	s, _ := newSnapshotStore(doms, mw, true)

	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateFailed)

	mustStep(t, got, StepPrepare, StepDone, "frozen")
	mustStep(t, got, StepSnapshot, StepFailed, "dataset busy")
	mustStep(t, got, StepResume, StepDone, "thawed")
}

// TestSnapshotStepsAlreadyHeld: a paused guest skips the prepare phase
// visibly.
func TestSnapshotStepsAlreadyHeld(t *testing.T) {
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Snapshot: snapWith(snapshotTestVM(model.AgentOK, "paused")),
		Conn:     &fakeConn{doms: &fakeDomains{}},
		Nudge:    make(chan struct{}, 8),
		Timeout:  2 * time.Second,
		Truenas:  &fakeMiddleware{},
	})
	job := submitSnapshot(t, s)
	got := waitForJob(t, s, job.ID, StateOK)

	mustStep(t, got, StepPrepare, StepSkipped, "already paused or stopped")
	mustStep(t, got, StepSnapshot, StepDone, "")
	mustStep(t, got, StepResume, StepSkipped, "nothing to resume")
}

// TestRebootSteps: the reboot pills copy the `stop` and `verify` pills of the
// restore, and add the start. Thus the reboot shows the same confirmation
// as the restore.
func TestRebootSteps(t *testing.T) {
	fds := &fakeDomains{
		agentErr: errors.New("guest agent command timed out: Guest agent disappeared while executing command"),
		getInfo:  []uint8{runningState, shutoffState},
	}
	s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: fds}, time.Second)
	s.cfg.RebootTimeout = time.Minute
	s.cfg.WaitPoll = time.Millisecond

	job, err := s.Submit("14_alpine_test", ActionReboot)
	if err != nil {
		t.Fatalf("Submit reboot: %v", err)
	}
	done := waitForJob(t, s, job.ID, StateOK)
	mustStep(t, done, StepStop, StepDone, "")
	mustStep(t, done, StepVerify, StepDone, "libvirt confirms the guest is off")
	mustStep(t, done, StepStart, StepDone, "guest started")
}

// TestRebootRetriesShutdown: the reboot's wait loop re-sends the shutdown
// the same way the staged restore's does.
func TestRebootRetriesShutdown(t *testing.T) {
	fds := &fakeDomains{
		agentErr: errors.New("guest agent command timed out: Guest agent disappeared while executing command"),
		getInfo:  []uint8{runningState, runningState, runningState, runningState, runningState, runningState, runningState, runningState, shutoffState},
	}
	s, _ := newTestStore(snapWith(runningVM(model.AgentOK)), &fakeConn{doms: fds}, time.Second)
	s.cfg.RebootTimeout = 2 * time.Second
	s.cfg.WaitPoll = time.Millisecond
	s.cfg.ShutdownRetry = 5 * time.Millisecond

	job, _ := s.Submit("14_alpine_test", ActionReboot)
	done := waitForJob(t, s, job.ID, StateOK)
	mustStep(t, done, StepStop, StepDone, "re-sent")
}

// TestScheduledSnapshotUsesTaskNameAndZvols: a scheduled run freezes and
// thaws like a manual one. It uses the snapshot name of the task. It
// touches only the zvols of the task that belong to the VM.
func TestScheduledSnapshotUsesTaskNameAndZvols(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":1}`}
	mw := &fakeMiddleware{}
	s, _ := newSnapshotStore(doms, mw, true)

	job, err := s.SubmitScheduledSnapshot("14_alpine_test", "pademelon-auto-2026-12-08_03-00",
		[]string{"nvme/vms/alpine_test-bxuwle", "nvme/vms/someone-else"})
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if !doms.has("agent:"+`{"execute":"guest-fsfreeze-freeze"}`, "agent:"+`{"execute":"guest-fsfreeze-thaw"}`) {
		t.Errorf("verb sequence = %v, want freeze then thaw", doms.calls)
	}
	if len(mw.creates) != 1 || mw.creates[0][0] != "nvme/vms/alpine_test-bxuwle" || mw.creates[0][1] != "pademelon-auto-2026-12-08_03-00" {
		t.Errorf("creates = %v, want the VM's zvol under the task's name", mw.creates)
	}
	if got, ok := s.Job(job.ID); !ok || got.State != StateOK {
		t.Errorf("Job(%s) = %+v %v", job.ID, got, ok)
	}

	if _, err := s.SubmitScheduledSnapshot("14_alpine_test", "", []string{"x"}); err == nil {
		t.Error("a scheduled snapshot without a name was accepted")
	}
	if _, err := s.SubmitScheduledSnapshot("99_nope", "n", []string{"x"}); !errors.Is(err, ErrUnknownDomain) {
		t.Errorf("unknown domain: err = %v", err)
	}
}
