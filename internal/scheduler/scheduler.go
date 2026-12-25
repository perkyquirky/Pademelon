// Package scheduler runs the TrueNAS periodic snapshot tasks that need
// a guest freeze. TrueNAS cannot freeze a guest before a snapshot. Thus
// TrueNAS keeps such a task disabled, with a pademelon- naming schema.
// This scheduler runs it on the schedule of the task. It freezes,
// snapshots and thaws through the actions store. Then it prunes the old
// snapshots of the task by its lifetime. Only TrueNAS stores the task.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

// TaskLister reads the periodic snapshot tasks.
type TaskLister interface {
	SnapshotTasks(ctx context.Context) ([]truenas.SnapshotTask, error)
}

// SnapshotStore lists, makes and deletes snapshots.
type SnapshotStore interface {
	Snapshots(ctx context.Context, dataset string) ([]truenas.Snapshot, error)
	CreateSnapshot(ctx context.Context, dataset, name string) (string, error)
	DeleteSnapshot(ctx context.Context, dataset, name string) (bool, error)
}

// JobRunner runs the freeze, snapshot and thaw job for one VM.
type JobRunner interface {
	SubmitScheduledSnapshot(domain, name string, datasets []string) (*actions.Job, error)
	Job(id string) (actions.Job, bool)
}

// Config wires the scheduler.
type Config struct {
	Tasks     TaskLister
	Snapshots SnapshotStore
	Jobs      JobRunner
	VMs       func() []model.VM // the poller's last view
	// Active tells if the scheduler may run now: the middleware is
	// connected with a FULL_ADMIN key. Nil means always.
	Active   func() bool
	Now      func() time.Time
	Location *time.Location // the time zone for schedules and names; nil is time.Local
	Log      *slog.Logger
	// JobWait bounds the wait for one snapshot job. Zero is 10 minutes.
	JobWait time.Duration
	// Poll is the job-state poll interval. Zero is one second.
	Poll time.Duration
}

// Run states, as the tasks dialog shows them.
const (
	StateFinished = "FINISHED"
	StateError    = "ERROR"
	StateSkipped  = "SKIPPED"
	StateRunning  = "RUNNING"
)

// Scheduler runs freeze tasks. Make one with New, start it with Run.
type Scheduler struct {
	cfg Config

	mu       sync.Mutex
	runs     map[int]schedule.Run
	cached   []truenas.SnapshotTask
	cachedAt time.Time
	lastTick time.Time
	warned   map[int]string // task id → the last parse error logged
}

// New returns a Scheduler.
func New(cfg Config) *Scheduler {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.JobWait == 0 {
		cfg.JobWait = 10 * time.Minute
	}
	if cfg.Poll == 0 {
		cfg.Poll = time.Second
	}
	return &Scheduler{cfg: cfg, runs: map[int]schedule.Run{}, warned: map[int]string{}}
}

// LastRun tells the last run of a task, for the tasks dialog.
func (s *Scheduler) LastRun(taskID int) (schedule.Run, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[taskID]
	return r, ok
}

func (s *Scheduler) record(ids []int, run schedule.Run) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		s.runs[id] = run
	}
}

// Run ticks one time each minute until ctx ends. It does not repeat the
// runs that it missed while Pademelon was down.
func (s *Scheduler) Run(ctx context.Context) {
	for {
		now := s.cfg.Now()
		next := now.Truncate(time.Minute).Add(time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		s.Tick(ctx, s.cfg.Now())
	}
}

// tasks returns the task list, read at most once a minute.
func (s *Scheduler) tasks(ctx context.Context, now time.Time) ([]truenas.SnapshotTask, error) {
	s.mu.Lock()
	if s.cached != nil && now.Sub(s.cachedAt) < time.Minute {
		out := s.cached
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()
	tasks, err := s.cfg.Tasks.SnapshotTasks(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cached, s.cachedAt = tasks, now
	s.mu.Unlock()
	return tasks, nil
}

// Tick starts the runs due in the minute that holds now. A second call
// in the same minute does nothing. It returns without waiting for the
// runs.
func (s *Scheduler) Tick(ctx context.Context, now time.Time) {
	now = now.In(s.cfg.Location).Truncate(time.Minute)
	s.mu.Lock()
	if !now.After(s.lastTick) {
		s.mu.Unlock()
		return
	}
	s.lastTick = now
	s.mu.Unlock()
	if s.cfg.Active != nil && !s.cfg.Active() {
		return
	}
	tasks, err := s.tasks(ctx, now)
	if err != nil {
		s.cfg.Log.Warn("scheduler: cannot read the snapshot tasks", "err", err)
		return
	}
	var due []truenas.SnapshotTask
	for _, t := range tasks {
		if t.Runner() != truenas.RunnerPademelon {
			continue
		}
		m, err := schedule.Parse(t.Schedule)
		if err != nil {
			s.warnOnce(t.ID, "scheduler: task has a schedule Pademelon cannot read; it does not run", err)
			continue
		}
		if m.Due(now) {
			due = append(due, t)
		}
	}
	for _, g := range s.group(due, now) {
		go s.runGroup(ctx, g, now)
	}
}

func (s *Scheduler) warnOnce(id int, msg string, err error) {
	s.mu.Lock()
	seen := s.warned[id] == err.Error()
	s.warned[id] = err.Error()
	s.mu.Unlock()
	if !seen {
		s.cfg.Log.Warn(msg, "task", id, "err", err)
	}
}

// group is the work of one freeze: the tasks of one VM that make
// snapshots with the same name in this minute. A zvol that no VM owns
// gets a group with no domain, and a plain snapshot.
type group struct {
	domain   string
	name     string
	tasks    []truenas.SnapshotTask
	datasets []string
}

func (s *Scheduler) group(due []truenas.SnapshotTask, now time.Time) []*group {
	owner := map[string]string{}
	for _, vm := range s.cfg.VMs() {
		for _, d := range vm.Disks {
			if ds, ok := truenas.DatasetFromDiskSource(d.Source); ok {
				owner[ds] = vm.Domain
			}
		}
	}
	byKey := map[string]*group{}
	var out []*group
	for _, t := range due {
		naming, err := schedule.ParseNaming(t.NamingSchema)
		if err != nil {
			s.warnOnce(t.ID, "scheduler: task has a naming schema Pademelon cannot use; it does not run", err)
			continue
		}
		name := naming.Name(now)
		domain := owner[t.Dataset]
		key := domain + "\x00" + name
		if domain == "" {
			key += "\x00" + t.Dataset // no freeze to share: one group each
		}
		g, ok := byKey[key]
		if !ok {
			g = &group{domain: domain, name: name}
			byKey[key] = g
			out = append(out, g)
		}
		g.tasks = append(g.tasks, t)
		g.datasets = append(g.datasets, t.Dataset)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].domain+out[i].name < out[j].domain+out[j].name })
	return out
}

func taskIDs(g *group) []int {
	ids := make([]int, len(g.tasks))
	for i, t := range g.tasks {
		ids[i] = t.ID
	}
	return ids
}

// runGroup takes the group's snapshots, then prunes each task.
func (s *Scheduler) runGroup(ctx context.Context, g *group, now time.Time) {
	ids := taskIDs(g)
	s.record(ids, schedule.Run{When: now, State: StateRunning})
	detail, err := s.snapshot(ctx, g)
	switch {
	case errors.Is(err, actions.ErrInFlight):
		s.cfg.Log.Info("scheduler: skipped, another snapshot of the VM is running", "domain", g.domain, "tasks", ids)
		s.record(ids, schedule.Run{When: now, State: StateSkipped, Error: "another snapshot of the VM was running"})
		return
	case err != nil:
		s.cfg.Log.Warn("scheduler: snapshot failed", "domain", g.domain, "tasks", ids, "err", err)
		s.record(ids, schedule.Run{When: now, State: StateError, Error: err.Error()})
		return
	}
	// Prune only after a good run, so a failing task never deletes the
	// last snapshots it has.
	for _, t := range g.tasks {
		run := schedule.Run{When: now, State: StateFinished, Detail: detail}
		pruned, perr := s.prune(ctx, t, now)
		if perr != nil {
			run.Error = "prune: " + perr.Error()
			s.cfg.Log.Warn("scheduler: prune failed", "task", t.ID, "err", perr)
		}
		if pruned > 0 {
			run.Detail += fmt.Sprintf("; %d old snapshot(s) pruned", pruned)
		}
		s.record([]int{t.ID}, run)
	}
	s.cfg.Log.Info("scheduler: run finished", "domain", g.domain, "snapshot", g.name, "tasks", ids)
}

// snapshot takes the group's snapshots: through the freeze job for a VM
// zvol, or a plain create for a zvol that no VM owns.
func (s *Scheduler) snapshot(ctx context.Context, g *group) (string, error) {
	if g.domain == "" {
		for _, ds := range g.datasets {
			if _, err := s.cfg.Snapshots.CreateSnapshot(ctx, ds, g.name); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("created %q (no VM owns the zvol, so no freeze)", g.name), nil
	}
	job, err := s.cfg.Jobs.SubmitScheduledSnapshot(g.domain, g.name, g.datasets)
	if err != nil {
		return "", err
	}
	deadline := time.Now().Add(s.cfg.JobWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(s.cfg.Poll):
		}
		j, ok := s.cfg.Jobs.Job(job.ID)
		if !ok {
			return "", fmt.Errorf("job %s is gone", job.ID)
		}
		switch j.State {
		case actions.StateOK:
			return j.Detail, nil
		case actions.StateFailed, actions.StateTimeout:
			return "", fmt.Errorf("%s", j.Detail)
		}
	}
	return "", fmt.Errorf("job %s did not finish in %s", job.ID, s.cfg.JobWait)
}

// cutoff is now minus the task's lifetime.
func cutoff(now time.Time, value int, unit string) (time.Time, error) {
	switch strings.ToUpper(unit) {
	case "HOUR":
		return now.Add(-time.Duration(value) * time.Hour), nil
	case "DAY":
		return now.AddDate(0, 0, -value), nil
	case "WEEK":
		return now.AddDate(0, 0, -7*value), nil
	case "MONTH":
		return now.AddDate(0, -value, 0), nil
	case "YEAR":
		return now.AddDate(-value, 0, 0), nil
	}
	return time.Time{}, fmt.Errorf("unknown lifetime unit %q", unit)
}

// prune deletes the snapshots of the task that are older than its
// lifetime. It looks only at the names that the naming schema of the
// task made. It never touches other snapshots on the dataset.
func (s *Scheduler) prune(ctx context.Context, t truenas.SnapshotTask, now time.Time) (int, error) {
	if t.LifetimeValue < 1 {
		return 0, nil
	}
	naming, err := schedule.ParseNaming(t.NamingSchema)
	if err != nil {
		return 0, err
	}
	limit, err := cutoff(now, t.LifetimeValue, t.LifetimeUnit)
	if err != nil {
		return 0, err
	}
	snaps, err := s.cfg.Snapshots.Snapshots(ctx, t.Dataset)
	if err != nil {
		return 0, err
	}
	pruned := 0
	var errs []string
	for _, snap := range snaps {
		if snap.Dataset != "" && snap.Dataset != t.Dataset {
			continue
		}
		made, ok := naming.Time(snap.Name, s.cfg.Location)
		if !ok || !made.Before(limit) {
			continue
		}
		if _, err := s.cfg.Snapshots.DeleteSnapshot(ctx, t.Dataset, snap.Name); err != nil {
			errs = append(errs, snap.Name+": "+err.Error())
			continue
		}
		pruned++
	}
	if len(errs) > 0 {
		return pruned, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return pruned, nil
}

// RunNow runs one freeze task at once, outside its schedule. It returns
// at once; the tasks dialog shows the result.
func (s *Scheduler) RunNow(ctx context.Context, taskID int) error {
	tasks, err := s.cfg.Tasks.SnapshotTasks(ctx)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.ID != taskID {
			continue
		}
		if t.Runner() != truenas.RunnerPademelon {
			return fmt.Errorf("task %d is not a freeze task", taskID)
		}
		now := s.cfg.Now().In(s.cfg.Location).Truncate(time.Minute)
		groups := s.group([]truenas.SnapshotTask{t}, now)
		if len(groups) == 0 {
			return fmt.Errorf("task %d has a naming schema Pademelon cannot use", taskID)
		}
		// The run outlives the request that asked for it.
		go s.runGroup(context.WithoutCancel(ctx), groups[0], now)
		return nil
	}
	return fmt.Errorf("no snapshot task %d", taskID)
}
