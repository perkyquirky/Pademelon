package libvirtsrc

import (
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/digitalocean/go-libvirt"

	"pademelon/internal/model"
)

// TestCollectStuckDomainDoesNotStallPoll is the bug of 2026-12-11. One VM
// did not answer while libvirt killed its QEMU process, and the poll of
// all VMs took 1m13s. Now the poll returns at the budget, the stuck VM
// shows as "not responding" with its last data, and the next poll does
// not send new calls to it.
func TestCollectStuckDomainDoesNotStallPoll(t *testing.T) {
	s := New(Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	s.inspectBudget = 50 * time.Millisecond

	good := libvirt.Domain{Name: "1_good"}
	stuck := libvirt.Domain{Name: "2_stuck"}
	domains := []libvirt.Domain{good, stuck}

	release := make(chan struct{})
	var stuckCalls int32
	var block atomic.Bool
	inspect := func(d libvirt.Domain) model.VM {
		vm := baseRow(d)
		vm.State = "running"
		vm.Running = true
		if d.Name == stuck.Name {
			atomic.AddInt32(&stuckCalls, 1)
			if block.Load() {
				<-release
			}
		}
		return vm
	}

	// Poll 1: both answer, so the poller has a last row for each.
	vms, _, _ := s.collect(domains, inspect)
	if vms[1].State != "running" {
		t.Fatalf("poll 1 stuck state = %q, want running", vms[1].State)
	}

	// Poll 2: the stuck VM blocks.
	block.Store(true)
	start := time.Now()
	vms, _, _ = s.collect(domains, inspect)
	if took := time.Since(start); took > time.Second {
		t.Fatalf("poll 2 took %s, want about the budget", took)
	}
	if vms[0].State != "running" {
		t.Errorf("good VM state = %q, want running", vms[0].State)
	}
	if vms[1].State != model.StateNotResponding {
		t.Errorf("stuck VM state = %q, want %q", vms[1].State, model.StateNotResponding)
	}
	if !vms[1].Running || vms[1].Name != "stuck" {
		t.Errorf("stuck VM row = %+v, want the last row with Running and its name", vms[1])
	}

	// Poll 3: the first inspect still runs, so no second one starts.
	vms, _, _ = s.collect(domains, inspect)
	if got := atomic.LoadInt32(&stuckCalls); got != 2 {
		t.Errorf("inspect calls on the stuck VM = %d, want 2 (no stacking)", got)
	}
	if vms[1].State != model.StateNotResponding {
		t.Errorf("poll 3 stuck state = %q", vms[1].State)
	}

	// The call returns. The next poll inspects the VM again.
	block.Store(false)
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		_, busy := s.inspecting[stuck.Name]
		s.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the stuck inspect never cleared its mark")
		}
		time.Sleep(2 * time.Millisecond)
	}
	vms, _, _ = s.collect(domains, inspect)
	if vms[1].State != "running" {
		t.Errorf("poll 4 stuck state = %q, want running", vms[1].State)
	}
}

// TestCollectSlowAgentKeepsLastRow makes sure that a slow guest agent does
// not make a VM "not responding". Only libvirt calls count.
func TestCollectSlowAgentKeepsLastRow(t *testing.T) {
	s := New(Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	s.inspectBudget = 50 * time.Millisecond
	d := libvirt.Domain{Name: "3_slow"}

	var once sync.Once
	release := make(chan struct{})
	slow := false
	inspect := func(d libvirt.Domain) model.VM {
		vm := baseRow(d)
		vm.State = "running"
		vm.Running = true
		if slow {
			s.setPhase(d.Name, phaseAgent)
			<-release
		}
		return vm
	}
	_, _, _ = s.collect([]libvirt.Domain{d}, inspect)
	slow = true
	vms, _, _ := s.collect([]libvirt.Domain{d}, inspect)
	once.Do(func() { close(release) })
	if vms[0].State != "running" {
		t.Errorf("state = %q, want running (the last row)", vms[0].State)
	}
}

// TestNoteReadLogsOnce checks that a read that fails in each poll writes
// one debug line, not one line for each poll.
func TestNoteReadLogsOnce(t *testing.T) {
	var buf strings.Builder
	s := New(Config{Log: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	fail := errors.New("command guest-get-users not supported")

	for i := 0; i < 5; i++ {
		s.noteRead("1_win", "guest users", fail)
	}
	if n := strings.Count(buf.String(), "read failed"); n != 1 {
		t.Errorf("5 equal failures wrote %d lines, want 1:\n%s", n, buf.String())
	}
	s.noteRead("1_win", "guest users", errors.New("another error"))
	if n := strings.Count(buf.String(), "read failed"); n != 2 {
		t.Errorf("a new error wrote no line:\n%s", buf.String())
	}
	s.noteRead("1_win", "guest users", nil)
	s.noteRead("1_win", "guest users", nil)
	if n := strings.Count(buf.String(), "read works again"); n != 1 {
		t.Errorf("recovery lines = %d, want 1:\n%s", n, buf.String())
	}
}

// TestLogPollLevels checks that a normal poll logs at debug level, and
// that the first poll, a change in the number of VMs and a slow poll log
// above it.
func TestLogPollLevels(t *testing.T) {
	var buf strings.Builder
	s := New(Config{Log: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))})

	s.logPoll(3, 1, time.Millisecond, "1_a", time.Millisecond)
	if !strings.Contains(buf.String(), "first poll ok") {
		t.Errorf("first poll did not log at info:\n%s", buf.String())
	}
	buf.Reset()
	s.logPoll(3, 1, time.Millisecond, "1_a", time.Millisecond)
	if buf.Len() != 0 {
		t.Errorf("a normal poll logged at info:\n%s", buf.String())
	}
	s.logPoll(4, 1, time.Millisecond, "1_a", time.Millisecond)
	if !strings.Contains(buf.String(), "number of VMs changed") {
		t.Errorf("a new VM did not log at info:\n%s", buf.String())
	}
	buf.Reset()
	s.logPoll(4, 1, 6*time.Second, "2_slow", 6*time.Second)
	if !strings.Contains(buf.String(), "level=WARN msg=\"slow poll\"") || !strings.Contains(buf.String(), "slowest=2_slow") {
		t.Errorf("a slow poll did not warn with the slowest VM:\n%s", buf.String())
	}
}
