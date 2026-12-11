package libvirtsrc

import (
	"io"
	"log/slog"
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
	vms := s.collect(domains, inspect)
	if vms[1].State != "running" {
		t.Fatalf("poll 1 stuck state = %q, want running", vms[1].State)
	}

	// Poll 2: the stuck VM blocks.
	block.Store(true)
	start := time.Now()
	vms = s.collect(domains, inspect)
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
	vms = s.collect(domains, inspect)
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
	vms = s.collect(domains, inspect)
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
	s.collect([]libvirt.Domain{d}, inspect)
	slow = true
	vms := s.collect([]libvirt.Domain{d}, inspect)
	once.Do(func() { close(release) })
	if vms[0].State != "running" {
		t.Errorf("state = %q, want running (the last row)", vms[0].State)
	}
}
