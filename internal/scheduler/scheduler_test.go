package scheduler

import (
	"context"
	"io"
	"log/slog"
	"sort"
	"sync"
	"testing"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

type fakeTasks []truenas.SnapshotTask

func (f fakeTasks) SnapshotTasks(context.Context) ([]truenas.SnapshotTask, error) { return f, nil }

type fakeSnaps struct {
	mu      sync.Mutex
	list    map[string][]truenas.Snapshot
	created []string // dataset@name
	deleted []string
}

func (f *fakeSnaps) Snapshots(_ context.Context, ds string) ([]truenas.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.list[ds], nil
}
func (f *fakeSnaps) CreateSnapshot(_ context.Context, ds, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, ds+"@"+name)
	return ds + "@" + name, nil
}
func (f *fakeSnaps) DeleteSnapshot(_ context.Context, ds, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, ds+"@"+name)
	return true, nil
}

type fakeJobs struct {
	mu        sync.Mutex
	submitted []string // domain|name|datasets
	err       error
	state     string
}

func (f *fakeJobs) SubmitScheduledSnapshot(domain, name string, datasets []string) (*actions.Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	sorted := append([]string(nil), datasets...)
	sort.Strings(sorted)
	key := domain + "|" + name
	for _, d := range sorted {
		key += "|" + d
	}
	f.submitted = append(f.submitted, key)
	return &actions.Job{ID: "j1"}, nil
}
func (f *fakeJobs) Job(string) (actions.Job, bool) {
	state := f.state
	if state == "" {
		state = actions.StateOK
	}
	return actions.Job{ID: "j1", State: state, Detail: "frozen, snapshotted, thawed"}, true
}

var alpine = model.VM{Domain: "4_alpine", Disks: []model.Disk{
	{Source: "/dev/zvol/tank/vms/a-disk1"}, {Source: "/dev/zvol/tank/vms/a-disk2"},
}}

func freezeTask(id int, ds string, sched schedule.Schedule) truenas.SnapshotTask {
	return truenas.SnapshotTask{ID: id, Dataset: ds, NamingSchema: "pademelon-auto-%Y-%m-%d_%H-%M",
		LifetimeValue: 1, LifetimeUnit: "DAY", Schedule: sched}
}

func newTest(tasks fakeTasks, snaps *fakeSnaps, jobs *fakeJobs) *Scheduler {
	return New(Config{
		Tasks: tasks, Snapshots: snaps, Jobs: jobs,
		VMs:      func() []model.VM { return []model.VM{alpine} },
		Location: time.UTC,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Poll:     time.Millisecond,
		JobWait:  time.Second,
	})
}

// waitDone waits until every given task has a final run record.
func waitDone(t *testing.T, s *Scheduler, ids ...int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		done := true
		for _, id := range ids {
			if r, ok := s.LastRun(id); !ok || r.State == StateRunning {
				done = false
			}
		}
		if done {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("tasks %v did not finish", ids)
}

func TestTickRunsDueTasksUnderOneFreeze(t *testing.T) {
	daily := schedule.Schedule{Minute: "0", Hour: "3"}
	tasks := fakeTasks{
		freezeTask(1, "tank/vms/a-disk1", daily),
		freezeTask(2, "tank/vms/a-disk2", daily),
		freezeTask(3, "tank/vms/a-disk1", schedule.Schedule{Minute: "30", Hour: "3"}), // not due
		{ID: 4, Dataset: "tank/vms/a-disk1", Enabled: true, NamingSchema: "auto-%Y-%m-%d_%H-%M", Schedule: daily},
	}
	snaps := &fakeSnaps{list: map[string][]truenas.Snapshot{
		"tank/vms/a-disk1": {
			{Name: "pademelon-auto-2026-12-01_03-00"},   // older than a day: pruned
			{Name: "pademelon-auto-2026-12-07_03-30"},   // inside the day: kept
			{Name: "auto-2026-11-01_03-00"},             // another schema: kept
			{Name: "pademelon-alpine-2026-11-01_03-00"}, // a manual snapshot: kept
		},
	}}
	jobs := &fakeJobs{}
	s := newTest(tasks, snaps, jobs)
	now := time.Date(2026, 12, 8, 3, 0, 20, 0, time.UTC)

	s.Tick(context.Background(), now)
	s.Tick(context.Background(), now.Add(10*time.Second)) // same minute: no second run
	waitDone(t, s, 1, 2)

	want := "4_alpine|pademelon-auto-2026-12-08_03-00|tank/vms/a-disk1|tank/vms/a-disk2"
	if len(jobs.submitted) != 1 || jobs.submitted[0] != want {
		t.Errorf("submitted = %v, want one freeze job: %s", jobs.submitted, want)
	}
	if _, ok := s.LastRun(3); ok {
		t.Error("task 3 ran, but it was not due")
	}
	if _, ok := s.LastRun(4); ok {
		t.Error("the TrueNAS-run task 4 ran in Pademelon")
	}
	if len(snaps.deleted) != 1 || snaps.deleted[0] != "tank/vms/a-disk1@pademelon-auto-2026-12-01_03-00" {
		t.Errorf("deleted = %v, want only the expired pademelon-auto snapshot", snaps.deleted)
	}
	if r, _ := s.LastRun(1); r.State != StateFinished {
		t.Errorf("task 1 run = %+v, want FINISHED", r)
	}
}

func TestTickSkipsWhenASnapshotRuns(t *testing.T) {
	jobs := &fakeJobs{err: actions.ErrInFlight}
	snaps := &fakeSnaps{}
	s := newTest(fakeTasks{freezeTask(1, "tank/vms/a-disk1", schedule.Schedule{Minute: "*"})}, snaps, jobs)
	s.Tick(context.Background(), time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC))
	waitDone(t, s, 1)
	if r, _ := s.LastRun(1); r.State != StateSkipped {
		t.Errorf("run = %+v, want SKIPPED", r)
	}
	if len(snaps.deleted) != 0 {
		t.Error("a skipped run pruned snapshots")
	}
}

func TestFailedJobDoesNotPrune(t *testing.T) {
	jobs := &fakeJobs{state: actions.StateFailed}
	snaps := &fakeSnaps{list: map[string][]truenas.Snapshot{
		"tank/vms/a-disk1": {{Name: "pademelon-auto-2020-01-01_00-00"}},
	}}
	s := newTest(fakeTasks{freezeTask(1, "tank/vms/a-disk1", schedule.Schedule{Minute: "*"})}, snaps, jobs)
	s.Tick(context.Background(), time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC))
	waitDone(t, s, 1)
	if r, _ := s.LastRun(1); r.State != StateError {
		t.Errorf("run = %+v, want ERROR", r)
	}
	if len(snaps.deleted) != 0 {
		t.Errorf("a failed run pruned %v", snaps.deleted)
	}
}

func TestOrphanZvolGetsAPlainSnapshot(t *testing.T) {
	snaps := &fakeSnaps{}
	jobs := &fakeJobs{}
	s := newTest(fakeTasks{freezeTask(1, "tank/vms/old-disk", schedule.Schedule{Minute: "*"})}, snaps, jobs)
	s.Tick(context.Background(), time.Date(2026, 12, 8, 3, 5, 0, 0, time.UTC))
	waitDone(t, s, 1)
	if len(jobs.submitted) != 0 || len(snaps.created) != 1 || snaps.created[0] != "tank/vms/old-disk@pademelon-auto-2026-12-08_03-05" {
		t.Errorf("jobs %v, created %v, want one plain snapshot", jobs.submitted, snaps.created)
	}
}

func TestInactiveDoesNothing(t *testing.T) {
	jobs := &fakeJobs{}
	s := newTest(fakeTasks{freezeTask(1, "tank/vms/a-disk1", schedule.Schedule{Minute: "*"})}, &fakeSnaps{}, jobs)
	s.cfg.Active = func() bool { return false }
	s.Tick(context.Background(), time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC))
	time.Sleep(20 * time.Millisecond)
	if len(jobs.submitted) != 0 {
		t.Errorf("an inactive scheduler submitted %v", jobs.submitted)
	}
}

func TestRunNow(t *testing.T) {
	jobs := &fakeJobs{}
	tasks := fakeTasks{
		freezeTask(1, "tank/vms/a-disk1", schedule.Schedule{Minute: "0", Hour: "3"}),
		{ID: 2, Dataset: "tank", Enabled: true, NamingSchema: "auto-%Y-%m-%d_%H-%M"},
	}
	s := newTest(tasks, &fakeSnaps{}, jobs)
	s.cfg.Now = func() time.Time { return time.Date(2026, 12, 8, 14, 7, 30, 0, time.UTC) }
	if err := s.RunNow(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	waitDone(t, s, 1)
	if len(jobs.submitted) != 1 || jobs.submitted[0] != "4_alpine|pademelon-auto-2026-12-08_14-07|tank/vms/a-disk1" {
		t.Errorf("submitted = %v", jobs.submitted)
	}
	if err := s.RunNow(context.Background(), 2); err == nil {
		t.Error("RunNow accepted a TrueNAS-run task")
	}
	if err := s.RunNow(context.Background(), 9); err == nil {
		t.Error("RunNow accepted a missing task")
	}
}

func TestCutoff(t *testing.T) {
	now := time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Time{
		"HOUR":  now.Add(-2 * time.Hour),
		"DAY":   time.Date(2026, 3, 29, 12, 0, 0, 0, time.UTC),
		"WEEK":  time.Date(2026, 3, 17, 12, 0, 0, 0, time.UTC),
		"MONTH": now.AddDate(0, -2, 0),
		"YEAR":  time.Date(2024, 3, 31, 12, 0, 0, 0, time.UTC),
	}
	for unit, want := range cases {
		got, err := cutoff(now, 2, unit)
		if err != nil || !got.Equal(want) {
			t.Errorf("cutoff(2 %s) = %v %v, want %v", unit, got, err, want)
		}
	}
	if _, err := cutoff(now, 1, "DECADE"); err == nil {
		t.Error("cutoff accepted an unknown unit")
	}
}
