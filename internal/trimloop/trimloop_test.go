package trimloop

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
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

// fakeStore is the TrueNAS cron job store.
type fakeStore struct {
	set   truenas.TrimSetting
	err   error
	saved int
}

func (f *fakeStore) TrimSchedule(context.Context) (truenas.TrimSetting, error) { return f.set, f.err }
func (f *fakeStore) SaveTrimSchedule(_ context.Context, on bool, s schedule.Schedule) error {
	if f.err != nil {
		return f.err
	}
	f.saved++
	f.set = truenas.TrimSetting{Found: true, On: on, Schedule: s}
	return nil
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestScheduleSources(t *testing.T) {
	env := schedule.Schedule{Minute: "0", Hour: "3", Dom: "*", Month: "*", Dow: "0"}
	sunday3 := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)

	// Only the environment.
	l := New(Config{Env: &env, Log: quietLog()})
	if st := l.Current(); st.Source != SourceEnv || !st.On || !l.due(sunday3) || l.CanSave() {
		t.Errorf("env only = %+v, canSave %v", st, l.CanSave())
	}

	// TrueNAS has the job: it wins over the environment.
	store := &fakeStore{set: truenas.TrimSetting{Found: true, On: true,
		Schedule: schedule.Schedule{Minute: "30", Hour: "1", Dom: "*", Month: "*", Dow: "*"}}}
	l = New(Config{Env: &env, Store: store, Log: quietLog()})
	l.refresh(context.Background(), true)
	if st := l.Current(); st.Source != SourceTrueNAS || l.due(sunday3) || !l.due(time.Date(2026, 12, 13, 1, 30, 0, 0, time.UTC)) {
		t.Errorf("truenas on = %+v", st)
	}

	// The job says off: no trim, also with an environment schedule.
	store.set.On = false
	l.refresh(context.Background(), true)
	if st := l.Current(); st.On || st.Text != "" || l.due(time.Date(2026, 12, 13, 1, 30, 0, 0, time.UTC)) {
		t.Errorf("truenas off = %+v", st)
	}

	// A read error keeps the schedule that applies.
	store.err = errors.New("offline")
	l.refresh(context.Background(), true)
	if st := l.Current(); st.Source != SourceTrueNAS || st.On {
		t.Errorf("after a read error = %+v", st)
	}
}

func TestSaveChecksAndApplies(t *testing.T) {
	store := &fakeStore{}
	l := New(Config{Store: store, Log: quietLog()})
	if st := l.Current(); st.Source != SourceNone || st.On {
		t.Errorf("new loop = %+v", st)
	}
	for _, bad := range []schedule.Schedule{
		{Minute: "*", Hour: "3"},
		{Minute: "*/15", Hour: "*"},
		{Minute: "0", Hour: "25"},
		{Minute: "0", Hour: "3", Begin: "01:00", End: "02:00"},
	} {
		if _, err := l.Save(context.Background(), true, bad); !errors.Is(err, ErrBadSchedule) {
			t.Errorf("Save(%+v) = %v, want ErrBadSchedule", bad, err)
		}
	}
	if store.saved != 0 {
		t.Fatal("a bad schedule went to TrueNAS")
	}
	good := schedule.Schedule{Minute: "15", Hour: "2", Dom: "*", Month: "*", Dow: "6"}
	st, err := l.Save(context.Background(), true, good)
	if err != nil || store.saved != 1 || st.Source != SourceTrueNAS || !st.On || st.Text == "" {
		t.Fatalf("Save = %+v, %v", st, err)
	}
	if !l.due(time.Date(2026, 12, 12, 2, 15, 0, 0, time.UTC)) {
		t.Error("the saved schedule does not apply at once")
	}

	noStore := New(Config{Log: quietLog()})
	if _, err := noStore.Save(context.Background(), true, good); !errors.Is(err, ErrBadSchedule) {
		t.Errorf("save without TrueNAS = %v", err)
	}
}
