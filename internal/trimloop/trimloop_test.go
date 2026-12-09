package trimloop

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
)

// fakeJobs records the trims and ends each job at once. busy makes the
// submit of one domain fail with ErrInFlight.
type fakeJobs struct {
	submitted []string
	busy      string
	fail      string
}

func (f *fakeJobs) Submit(domain string, action actions.Action) (*actions.Job, error) {
	if action != actions.ActionTrim {
		panic("the loop submitted " + string(action))
	}
	if domain == f.busy {
		return &actions.Job{ID: "busy"}, actions.ErrInFlight
	}
	f.submitted = append(f.submitted, domain)
	return &actions.Job{ID: domain}, nil
}

func (f *fakeJobs) Job(id string) (actions.Job, bool) {
	if id == f.fail {
		return actions.Job{ID: id, State: actions.StateFailed}, true
	}
	return actions.Job{ID: id, State: actions.StateOK}, true
}

func vm(domain, state string, agent model.AgentState, commands ...string) model.VM {
	return model.VM{Domain: domain, State: state, Agent: agent, AgentCommands: commands}
}

func TestCandidates(t *testing.T) {
	vms := []model.VM{
		vm("1_a", "running", model.AgentOK, "guest-fstrim"),
		vm("2_b", "stopped", model.AgentOK, "guest-fstrim"),
		vm("3_c", "running", model.AgentAbsent),
		vm("4_d", "running", model.AgentOK, "guest-ping"),
		vm("5_e", "running", model.AgentOK, "guest-ping", "guest-fstrim"),
	}
	got := Candidates(vms)
	if len(got) != 2 || got[0] != "1_a" || got[1] != "5_e" {
		t.Errorf("candidates = %v, want [1_a 5_e]", got)
	}
}

func TestTrimAllRunsEachVMOnce(t *testing.T) {
	jobs := &fakeJobs{busy: "2_b", fail: "3_c"}
	vms := []model.VM{
		vm("1_a", "running", model.AgentOK, "guest-fstrim"),
		vm("2_b", "running", model.AgentOK, "guest-fstrim"),
		vm("3_c", "running", model.AgentOK, "guest-fstrim"),
	}
	l := New(Config{
		Jobs: jobs,
		VMs:  func() []model.VM { return vms },
		Log:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Poll: time.Millisecond,
	})
	if ok := l.TrimAll(context.Background()); ok != 1 {
		t.Errorf("ok = %d, want 1 (one busy, one failed)", ok)
	}
	if len(jobs.submitted) != 2 || jobs.submitted[0] != "1_a" || jobs.submitted[1] != "3_c" {
		t.Errorf("submitted = %v, want [1_a 3_c]", jobs.submitted)
	}
}
