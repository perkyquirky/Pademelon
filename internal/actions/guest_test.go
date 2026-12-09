package actions

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"pademelon/internal/agent"
	"pademelon/internal/model"
)

// agentVM is a running VM whose agent answers and lists the commands.
func agentVM(commands ...string) model.VM {
	vm := runningVM(model.AgentOK)
	vm.AgentCommands = commands
	return vm
}

func TestRestartGuestUsesAgent(t *testing.T) {
	doms := &fakeDomains{}
	s, _ := newTestStore(snapWith(agentVM()), &fakeConn{doms}, time.Second)
	job, err := s.Submit("14_alpine_test", ActionRestartGuest)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	want := `agent:{"execute":"guest-shutdown","arguments":{"mode":"reboot"}}`
	if !doms.has(want) {
		t.Errorf("calls = %v, want only %s", doms.calls, want)
	}
	if !strings.Contains(got.Detail, "full reboot") {
		t.Errorf("detail = %q, want the note about device changes", got.Detail)
	}
}

func TestRestartGuestFallsBackToACPI(t *testing.T) {
	doms := &fakeDomains{agentErr: errors.New("agent busy")}
	s, _ := newTestStore(snapWith(agentVM()), &fakeConn{doms}, time.Second)
	job, _ := s.Submit("14_alpine_test", ActionRestartGuest)
	got := waitForJob(t, s, job.ID, StateOK)
	if len(doms.calls) != 2 || doms.calls[1] != "reboot" {
		t.Errorf("calls = %v, want the agent, then reboot", doms.calls)
	}
	if !strings.Contains(got.Detail, "ACPI") {
		t.Errorf("detail = %q, want ACPI", got.Detail)
	}
}

func TestRestartGuestWithoutAgentUsesACPI(t *testing.T) {
	doms := &fakeDomains{}
	s, _ := newTestStore(snapWith(runningVM(model.AgentAbsent)), &fakeConn{doms}, time.Second)
	job, _ := s.Submit("14_alpine_test", ActionRestartGuest)
	waitForJob(t, s, job.ID, StateOK)
	if !doms.has("reboot") {
		t.Errorf("calls = %v, want only reboot", doms.calls)
	}
}

func TestAgentVerbsNeedTheCommand(t *testing.T) {
	cases := []struct {
		name string
		vm   model.VM
	}{
		{"agent not connected", runningVM(model.AgentDisconnected)},
		{"command not listed", agentVM("guest-ping")},
	}
	for _, tc := range cases {
		for _, a := range []Action{ActionTrim, ActionSyncClock} {
			s, _ := newTestStore(snapWith(tc.vm), &fakeConn{&fakeDomains{}}, time.Second)
			if _, err := s.Submit("14_alpine_test", a); !errors.Is(err, ErrAgentUnsupported) {
				t.Errorf("%s, %s: err = %v, want ErrAgentUnsupported", tc.name, a, err)
			}
		}
	}
}

func TestTrimReportsAmounts(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":{"paths":[{"path":"/","trimmed":1610612736,"minimum":0},{"path":"/boot","error":"not supported"}]}}`}
	vm := agentVM("guest-fstrim")
	vm.Disks = []model.Disk{{Dev: "vda", Source: "/dev/zvol/tank/vm", Discard: "unmap"}}
	s, _ := newTestStore(snapWith(vm), &fakeConn{doms}, time.Second)
	job, err := s.Submit("14_alpine_test", ActionTrim)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	if !doms.has(`agent:{"execute":"guest-fstrim"}`) {
		t.Errorf("calls = %v", doms.calls)
	}
	want := "trimmed 1.5 GiB: / 1.5 GiB, /boot: not supported"
	if got.Detail != want {
		t.Errorf("detail = %q, want %q", got.Detail, want)
	}
}

func TestTrimWarnsWithoutDiscard(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":{"paths":[{"path":"C:\\"}]}}`}
	vm := agentVM("guest-fstrim")
	vm.Disks = []model.Disk{{Dev: "vda", Source: "/dev/zvol/tank/vm"}}
	s, _ := newTestStore(snapWith(vm), &fakeConn{doms}, time.Second)
	job, _ := s.Submit("14_alpine_test", ActionTrim)
	got := waitForJob(t, s, job.ID, StateOK)
	if !strings.Contains(got.Detail, "does not report amounts") || !strings.Contains(got.Detail, "does not pass discards") {
		t.Errorf("detail = %q, want the amounts note and the discard warning", got.Detail)
	}
}

func TestDiscardOn(t *testing.T) {
	cases := []struct {
		disks []model.Disk
		want  bool
	}{
		{nil, true},
		{[]model.Disk{{Source: "/mnt/tank/disk.qcow2"}}, true},
		{[]model.Disk{{Source: "/dev/zvol/a"}}, false},
		{[]model.Disk{{Source: "/dev/zvol/a"}, {Source: "/dev/zvol/b", Discard: "unmap"}}, true},
	}
	for i, tc := range cases {
		if got := discardOn(tc.disks); got != tc.want {
			t.Errorf("case %d: discardOn = %v, want %v", i, got, tc.want)
		}
	}
}

func TestSyncClockSendsHostTime(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"return":{}}`}
	now := time.Unix(1700000000, 5)
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		Snapshot: snapWith(agentVM("guest-set-time")),
		Conn:     &fakeConn{doms},
		Timeout:  time.Second,
		Now:      func() time.Time { return now },
	})
	job, err := s.Submit("14_alpine_test", ActionSyncClock)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	waitForJob(t, s, job.ID, StateOK)
	want := `agent:{"execute":"guest-set-time","arguments":{"time":1700000000000000005}}`
	if !doms.has(want) {
		t.Errorf("calls = %v, want %s", doms.calls, want)
	}
}

func TestSyncClockAgentErrorFails(t *testing.T) {
	doms := &fakeDomains{agentReply: `{"error":{"class":"GenericError","desc":"no permission"}}`}
	s, _ := newTestStore(snapWith(agentVM("guest-set-time")), &fakeConn{doms}, time.Second)
	job, _ := s.Submit("14_alpine_test", ActionSyncClock)
	got := waitForJob(t, s, job.ID, StateFailed)
	if !strings.Contains(got.Detail, "no permission") {
		t.Errorf("detail = %q, want the agent error", got.Detail)
	}
}

func TestResumeSyncsClock(t *testing.T) {
	doms := &fakeDomains{}
	vm := runningVM(model.AgentError) // a paused guest's agent does not answer
	vm.State, vm.Running = "paused", false
	s, _ := newTestStore(snapWith(vm), &fakeConn{doms}, time.Second)
	job, _ := s.Submit("14_alpine_test", ActionResume)
	got := waitForJob(t, s, job.ID, StateOK)
	if len(doms.calls) != 2 || doms.calls[0] != "resume" || !strings.Contains(doms.calls[1], "guest-set-time") {
		t.Errorf("calls = %v, want resume, then guest-set-time", doms.calls)
	}
	if !strings.Contains(got.Detail, "clock set") {
		t.Errorf("detail = %q", got.Detail)
	}
}

func TestResumeClockFailureKeepsResume(t *testing.T) {
	doms := &fakeDomains{agentErr: errors.New("agent not responding")}
	vm := runningVM(model.AgentError)
	vm.State, vm.Running = "paused", false
	s, _ := newTestStore(snapWith(vm), &fakeConn{doms}, time.Second)
	job, _ := s.Submit("14_alpine_test", ActionResume)
	got := waitForJob(t, s, job.ID, StateOK)
	if !strings.Contains(got.Detail, "sync failed") {
		t.Errorf("detail = %q, want the sync failure note", got.Detail)
	}
}

func TestResumeWithoutAgentSkipsClock(t *testing.T) {
	doms := &fakeDomains{}
	vm := runningVM(model.AgentAbsent)
	vm.State, vm.Running = "paused", false
	s, _ := newTestStore(snapWith(vm), &fakeConn{doms}, time.Second)
	job, _ := s.Submit("14_alpine_test", ActionResume)
	waitForJob(t, s, job.ID, StateOK)
	if !doms.has("resume") {
		t.Errorf("calls = %v, want only resume", doms.calls)
	}
}

// TestGuestPasswordNeverStored checks that the password goes only to the
// agent, in base64. It must not be in a job, the JSON of the job list,
// or a log line.
func TestGuestPasswordNeverStored(t *testing.T) {
	const password = "s3cret-Hunter2!"
	var logs bytes.Buffer
	doms := &fakeDomains{}
	s := New(Config{
		Log:      slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Snapshot: snapWith(agentVM("guest-set-user-password")),
		Conn:     &fakeConn{doms},
		Timeout:  time.Second,
	})
	job, err := s.SubmitGuestPassword("14_alpine_test", "alice", password)
	if err != nil {
		t.Fatalf("SubmitGuestPassword: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	if got.Detail != "password changed for alice" {
		t.Errorf("detail = %q", got.Detail)
	}
	if len(doms.calls) != 1 {
		t.Fatalf("calls = %v, want one agent call", doms.calls)
	}
	var sent struct {
		Execute   string `json:"execute"`
		Arguments struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Crypted  bool   `json:"crypted"`
		} `json:"arguments"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(doms.calls[0], "agent:")), &sent); err != nil {
		t.Fatalf("decode the agent command: %v", err)
	}
	if sent.Execute != "guest-set-user-password" || sent.Arguments.Username != "alice" || sent.Arguments.Crypted ||
		sent.Arguments.Password != base64.StdEncoding.EncodeToString([]byte(password)) {
		t.Errorf("agent command = %+v", sent)
	}
	if strings.Contains(doms.calls[0], password) {
		t.Error("the agent command has the clear password; it must be base64")
	}
	list, _ := json.Marshal(s.List())
	if strings.Contains(string(list), password) {
		t.Error("the job list has the password")
	}
	if strings.Contains(logs.String(), password) {
		t.Error("a log line has the password")
	}
	// run drops the request in a defer, after the job is done.
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		left := len(s.guest)
		s.mu.Unlock()
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the store keeps %d guest requests after the run", left)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGuestPasswordChecks(t *testing.T) {
	s, _ := newTestStore(snapWith(agentVM("guest-set-user-password")), &fakeConn{&fakeDomains{}}, time.Second)
	bad := []struct{ user, password string }{
		{"", "x"},
		{"al ice", "x"},
		{"alice\n", "x"},
		{strings.Repeat("a", 65), "x"},
		{"alice", ""},
		{"alice", strings.Repeat("x", 257)},
		{"alice", "a\x00b"},
	}
	for _, tc := range bad {
		if _, err := s.SubmitGuestPassword("14_alpine_test", tc.user, tc.password); !errors.Is(err, ErrBadGuestRequest) {
			t.Errorf("user %q: err = %v, want ErrBadGuestRequest", tc.user, err)
		}
	}
	s2, _ := newTestStore(snapWith(agentVM("guest-ping")), &fakeConn{&fakeDomains{}}, time.Second)
	if _, err := s2.SubmitGuestPassword("14_alpine_test", "alice", "x"); !errors.Is(err, ErrAgentUnsupported) {
		t.Errorf("unsupported agent: err = %v, want ErrAgentUnsupported", err)
	}
	stopped := agentVM("guest-set-user-password")
	stopped.State = "stopped"
	s3, _ := newTestStore(snapWith(stopped), &fakeConn{&fakeDomains{}}, time.Second)
	if _, err := s3.SubmitGuestPassword("14_alpine_test", "alice", "x"); !errors.Is(err, ErrInvalidState) {
		t.Errorf("stopped VM: err = %v, want ErrInvalidState", err)
	}
}

func TestSSHKeysAdd(t *testing.T) {
	doms := &fakeDomains{}
	s, _ := newTestStore(snapWith(agentVM("guest-ssh-add-authorized-keys")), &fakeConn{doms}, time.Second)
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample alice@laptop"
	job, err := s.SubmitSSHKeys("14_alpine_test", "alice", []string{"", "# a comment", key})
	if err != nil {
		t.Fatalf("SubmitSSHKeys: %v", err)
	}
	got := waitForJob(t, s, job.ID, StateOK)
	want := `agent:{"execute":"guest-ssh-add-authorized-keys","arguments":{"keys":["` + key + `"],"reset":false,"username":"alice"}}`
	if !doms.has(want) {
		t.Errorf("calls = %v, want %s", doms.calls, want)
	}
	if got.Detail != "1 key(s) added for alice" {
		t.Errorf("detail = %q", got.Detail)
	}
}

func TestFilterSSHKeys(t *testing.T) {
	good := []string{
		"ssh-rsa AAAAB3Nza bob",
		"ecdsa-sha2-nistp256 AAAAE2Vj",
		"sk-ssh-ed25519@openssh.com AAAAGnNr yubikey",
	}
	if out, err := FilterSSHKeys(good); err != nil || len(out) != 3 {
		t.Errorf("good keys: out = %v, err = %v", out, err)
	}
	bad := [][]string{
		{"-----BEGIN OPENSSH PRIVATE KEY-----"},
		{"b3BlbnNzaC1rZXktdjEAAAAABG5vbmU"}, // a line of a private key body
		{"ssh-ed25519"},                     // no key data
		{""},
		{"# only a comment"},
	}
	for _, lines := range bad {
		_, err := FilterSSHKeys(lines)
		if !errors.Is(err, ErrBadGuestRequest) {
			t.Errorf("%q: err = %v, want ErrBadGuestRequest", lines, err)
			continue
		}
		if strings.Contains(err.Error(), "b3BlbnNz") {
			t.Errorf("the error repeats the key text: %v", err)
		}
	}
	many := make([]string, maxSSHKeys+1)
	for i := range many {
		many[i] = "ssh-ed25519 AAAA k"
	}
	if _, err := FilterSSHKeys(many); !errors.Is(err, ErrBadGuestRequest) {
		t.Errorf("too many keys: err = %v", err)
	}
}

func TestTrimmable(t *testing.T) {
	if !Trimmable(ptr(agentVM("guest-fstrim"))) {
		t.Error("a running VM with guest-fstrim must be trimmable")
	}
	stopped := agentVM("guest-fstrim")
	stopped.State = "stopped"
	for _, vm := range []model.VM{agentVM(), stopped, runningVM(model.AgentAbsent)} {
		if Trimmable(&vm) {
			t.Errorf("%+v must not be trimmable", vm)
		}
	}
}

func ptr(vm model.VM) *model.VM { return &vm }

func TestTrimDetailNoPaths(t *testing.T) {
	if got := trimDetail(agent.TrimReply{}); !strings.Contains(got, "no filesystems") {
		t.Errorf("detail = %q", got)
	}
}
