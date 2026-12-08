package actions

import (
	"context"
	"errors"
	"sync"
	"testing"

	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

type fakeTaskManager struct {
	mu      sync.Mutex
	tasks   []truenas.SnapshotTask
	created []truenas.TaskSpec
	updated map[int]truenas.TaskSpec
	deleted map[int]bool
	ran     []int
}

func (f *fakeTaskManager) SnapshotTasks(context.Context) ([]truenas.SnapshotTask, error) {
	return f.tasks, nil
}
func (f *fakeTaskManager) CreateSnapshotTask(_ context.Context, spec truenas.TaskSpec) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, spec)
	return 11, nil
}
func (f *fakeTaskManager) UpdateSnapshotTask(_ context.Context, id int, spec truenas.TaskSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updated == nil {
		f.updated = map[int]truenas.TaskSpec{}
	}
	f.updated[id] = spec
	return nil
}
func (f *fakeTaskManager) DeleteSnapshotTask(_ context.Context, id int, fixate bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleted == nil {
		f.deleted = map[int]bool{}
	}
	f.deleted[id] = fixate
	return nil
}
func (f *fakeTaskManager) RunSnapshotTask(_ context.Context, id int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, id)
	return nil
}

func taskStore(tm *fakeTaskManager) *Store {
	s := newProvisionStore(&fakeProvisioner{})
	s.cfg.Tasks = tm
	return s
}

func TestTaskSpecFreezeAndPlain(t *testing.T) {
	daily := schedule.Schedule{Minute: "0", Hour: "3"}
	spec, err := taskSpec(TaskOpts{Dataset: "tank/vms/a-disk1", LifetimeValue: 2, LifetimeUnit: "WEEK", Freeze: true, Enabled: true, Schedule: daily})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Enabled || spec.NamingSchema != FreezeSchema || !spec.AllowEmpty {
		t.Errorf("freeze spec = %+v, want disabled in TrueNAS with the pademelon schema", spec)
	}
	if spec.Schedule.Dom != "*" || spec.Schedule.Begin != "00:00" || spec.Schedule.End != "23:59" {
		t.Errorf("schedule defaults = %+v", spec.Schedule)
	}
	if (truenas.SnapshotTask{Enabled: spec.Enabled, NamingSchema: spec.NamingSchema}).Runner() != truenas.RunnerPademelon {
		t.Error("a freeze spec does not read back as Pademelon-run")
	}

	plain, err := taskSpec(TaskOpts{Dataset: "tank/vms", Recursive: true, LifetimeValue: 1, LifetimeUnit: "DAY", Enabled: true, Schedule: daily})
	if err != nil {
		t.Fatal(err)
	}
	if !plain.Enabled || plain.NamingSchema != "auto-%Y-%m-%d_%H-%M" || !plain.Recursive {
		t.Errorf("plain spec = %+v", plain)
	}
}

func TestTaskSpecRefuses(t *testing.T) {
	ok := TaskOpts{Dataset: "tank/vms", LifetimeValue: 1, LifetimeUnit: "DAY", Schedule: schedule.Schedule{Minute: "0"}}
	cases := map[string]func(o *TaskOpts){
		"bad dataset":           func(o *TaskOpts) { o.Dataset = "/tank" },
		"zero lifetime":         func(o *TaskOpts) { o.LifetimeValue = 0 },
		"bad unit":              func(o *TaskOpts) { o.LifetimeUnit = "FORTNIGHT" },
		"bad schedule":          func(o *TaskOpts) { o.Schedule.Minute = "61" },
		"freeze recursive":      func(o *TaskOpts) { o.Freeze, o.Recursive = true, true },
		"freeze other schema":   func(o *TaskOpts) { o.Freeze, o.NamingSchema = true, "auto-%Y-%m-%d_%H-%M" },
		"freeze unreadable":     func(o *TaskOpts) { o.Freeze, o.NamingSchema = true, "pademelon-%Y-%m-%d_%H-%M-%j" },
		"plain pademelon":       func(o *TaskOpts) { o.NamingSchema = "pademelon-x-%Y-%m-%d_%H-%M" },
		"plain without minutes": func(o *TaskOpts) { o.NamingSchema = "auto-%Y-%m-%d" },
		"exclude outside":       func(o *TaskOpts) { o.Recursive, o.Exclude = true, []string{"other/x"} },
	}
	for name, change := range cases {
		o := ok
		change(&o)
		if _, err := taskSpec(o); !errors.Is(err, ErrBadTask) {
			t.Errorf("%s: err = %v, want ErrBadTask", name, err)
		}
	}
}

func TestTaskJobs(t *testing.T) {
	tm := &fakeTaskManager{tasks: []truenas.SnapshotTask{
		{ID: 1, Dataset: "tank/vms", Enabled: true, NamingSchema: "auto-%Y-%m-%d_%H-%M"},
		{ID: 2, Dataset: "tank/vms/a-disk1", NamingSchema: FreezeSchema},
	}}
	s := taskStore(tm)
	ctx := context.Background()
	opts := TaskOpts{Dataset: "tank/vms/a-disk1", LifetimeValue: 1, LifetimeUnit: "DAY", Freeze: true, Schedule: schedule.Schedule{Minute: "0"}}

	job, err := s.SubmitTaskCreate(opts)
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if len(tm.created) != 1 || tm.created[0].Enabled {
		t.Errorf("created = %+v", tm.created)
	}

	job, err = s.SubmitTaskUpdate(ctx, 2, opts)
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if _, ok := tm.updated[2]; !ok {
		t.Error("task 2 was not updated")
	}
	if _, err := s.SubmitTaskUpdate(ctx, 99, opts); !errors.Is(err, ErrBadTask) {
		t.Errorf("update of a missing task: err = %v", err)
	}

	job, err = s.SubmitTaskDelete(ctx, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if fixate, ok := tm.deleted[1]; !ok || !fixate {
		t.Errorf("deleted = %v, want task 1 with fixate", tm.deleted)
	}

	job, err = s.SubmitTaskRun(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, s, job.ID, StateOK)
	if len(tm.ran) != 1 || tm.ran[0] != 1 {
		t.Errorf("ran = %v", tm.ran)
	}
	if _, err := s.SubmitTaskRun(ctx, 2); !errors.Is(err, ErrBadTask) {
		t.Errorf("TrueNAS run of a freeze task: err = %v, want a refusal", err)
	}
}
