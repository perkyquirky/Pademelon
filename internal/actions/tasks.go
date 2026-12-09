package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

// The snapshot-task jobs. A task belongs to no VM, so the job's Domain
// field carries "task <dataset>" for the job list.
const (
	ActionTaskCreate Action = "task-create"
	ActionTaskUpdate Action = "task-update"
	ActionTaskDelete Action = "task-delete"
	ActionTaskRun    Action = "task-run"
)

// FreezeSchema is the naming schema of the tasks Pademelon makes to run
// with a guest freeze.
const FreezeSchema = truenas.PademelonSchemaPrefix + "auto-%Y-%m-%d_%H-%M"

// ErrBadTask marks a task request that fails validation.
var ErrBadTask = errors.New("bad task request")

// TaskManager is the set of middleware calls for the task jobs.
type TaskManager interface {
	SnapshotTasks(ctx context.Context) ([]truenas.SnapshotTask, error)
	CreateSnapshotTask(ctx context.Context, spec truenas.TaskSpec) (int, error)
	UpdateSnapshotTask(ctx context.Context, id int, spec truenas.TaskSpec) error
	DeleteSnapshotTask(ctx context.Context, id int, fixate bool) error
	RunSnapshotTask(ctx context.Context, id int) error
}

// TaskOpts is a task as the tasks dialog sends it.
//
// Freeze true makes a task that Pademelon runs with a guest freeze.
// TrueNAS keeps it disabled, with a pademelon- naming schema. Thus TrueNAS
// never takes a snapshot without a freeze for it. Freeze false makes an
// ordinary TrueNAS task, and Enabled turns it on or off.
type TaskOpts struct {
	Dataset       string            `json:"dataset"`
	Recursive     bool              `json:"recursive"`
	Exclude       []string          `json:"exclude"`
	LifetimeValue int               `json:"lifetimeValue"`
	LifetimeUnit  string            `json:"lifetimeUnit"`
	Freeze        bool              `json:"freeze"`
	Enabled       bool              `json:"enabled"`
	NamingSchema  string            `json:"namingSchema"`
	AllowEmpty    *bool             `json:"allowEmpty"`
	Schedule      schedule.Schedule `json:"schedule"`
}

// taskSpec checks the options and builds the middleware body.
func taskSpec(opts TaskOpts) (truenas.TaskSpec, error) {
	if err := truenas.ValidDatasetName(opts.Dataset); err != nil {
		return truenas.TaskSpec{}, fmt.Errorf("%w: dataset: %v", ErrBadTask, err)
	}
	for _, ex := range opts.Exclude {
		if !strings.HasPrefix(ex, opts.Dataset+"/") {
			return truenas.TaskSpec{}, fmt.Errorf("%w: exclude %q is not under %s", ErrBadTask, ex, opts.Dataset)
		}
	}
	if opts.LifetimeValue < 1 {
		return truenas.TaskSpec{}, fmt.Errorf("%w: keep the snapshots for at least 1 %s", ErrBadTask, strings.ToLower(opts.LifetimeUnit))
	}
	switch opts.LifetimeUnit {
	case "HOUR", "DAY", "WEEK", "MONTH", "YEAR":
	default:
		return truenas.TaskSpec{}, fmt.Errorf("%w: lifetime unit %q is not HOUR, DAY, WEEK, MONTH or YEAR", ErrBadTask, opts.LifetimeUnit)
	}
	sched := opts.Schedule
	for _, f := range []*string{&sched.Minute, &sched.Hour, &sched.Dom, &sched.Month, &sched.Dow} {
		if strings.TrimSpace(*f) == "" {
			*f = "*"
		}
	}
	if sched.Begin == "" {
		sched.Begin = "00:00"
	}
	if sched.End == "" {
		sched.End = "23:59"
	}
	if _, err := schedule.Parse(sched); err != nil {
		return truenas.TaskSpec{}, fmt.Errorf("%w: schedule: %v", ErrBadTask, err)
	}

	schema := opts.NamingSchema
	enabled := opts.Enabled
	if opts.Freeze {
		// Pademelon snapshots VM zvols one by one under a freeze, so a
		// freeze task names one zvol, not a parent.
		if opts.Recursive || len(opts.Exclude) > 0 {
			return truenas.TaskSpec{}, fmt.Errorf("%w: a freeze task covers one zvol; pick the zvol, not a parent dataset", ErrBadTask)
		}
		if schema == "" {
			schema = FreezeSchema
		}
		if !strings.HasPrefix(schema, truenas.PademelonSchemaPrefix) {
			return truenas.TaskSpec{}, fmt.Errorf("%w: a freeze task's naming schema must start with %q", ErrBadTask, truenas.PademelonSchemaPrefix)
		}
		// Pademelon reads the time back from the name when it prunes.
		if _, err := schedule.ParseNaming(schema); err != nil {
			return truenas.TaskSpec{}, fmt.Errorf("%w: %v", ErrBadTask, err)
		}
		enabled = false
	} else {
		if schema == "" {
			schema = "auto-%Y-%m-%d_%H-%M"
		}
		// A disabled task with this prefix reads as Pademelon-run, so an
		// ordinary task must not use it.
		if strings.HasPrefix(schema, truenas.PademelonSchemaPrefix) {
			return truenas.TaskSpec{}, fmt.Errorf("%w: the %q prefix is kept for freeze tasks", ErrBadTask, truenas.PademelonSchemaPrefix)
		}
		for _, code := range []string{"%Y", "%m", "%d", "%H", "%M"} {
			if !strings.Contains(schema, code) {
				return truenas.TaskSpec{}, fmt.Errorf("%w: naming schema %q needs %s", ErrBadTask, schema, code)
			}
		}
	}
	allowEmpty := true
	if opts.AllowEmpty != nil {
		allowEmpty = *opts.AllowEmpty
	}
	return truenas.TaskSpec{
		Dataset:       opts.Dataset,
		Recursive:     opts.Recursive,
		Exclude:       opts.Exclude,
		LifetimeValue: opts.LifetimeValue,
		LifetimeUnit:  opts.LifetimeUnit,
		Enabled:       enabled,
		NamingSchema:  schema,
		AllowEmpty:    allowEmpty,
		Schedule:      sched,
	}, nil
}

func (s *Store) taskJob(action Action, label string) *Job {
	return &Job{
		ID:        s.cfg.NewID(),
		Domain:    "task " + label,
		Action:    action,
		State:     StatePending,
		Requested: s.cfg.Now(),
	}
}

// findTask reads the live task list and returns one task.
func (s *Store) findTask(ctx context.Context, id int) (truenas.SnapshotTask, error) {
	tasks, err := s.cfg.Tasks.SnapshotTasks(ctx)
	if err != nil {
		return truenas.SnapshotTask{}, fmt.Errorf("%w: %v", ErrGuardUnavailable, err)
	}
	for _, t := range tasks {
		if t.ID == id {
			return t, nil
		}
	}
	return truenas.SnapshotTask{}, fmt.Errorf("%w: no snapshot task %d", ErrBadTask, id)
}

// SubmitTaskCreate makes a periodic snapshot task.
func (s *Store) SubmitTaskCreate(opts TaskOpts) (*Job, error) {
	if s.cfg.Tasks == nil {
		return nil, ErrMiddlewareOff
	}
	spec, err := taskSpec(opts)
	if err != nil {
		return nil, err
	}
	return s.registerProvision(s.taskJob(ActionTaskCreate, spec.Dataset), func(ctx context.Context) (string, error) {
		id, err := s.cfg.Tasks.CreateSnapshotTask(ctx, spec)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("snapshot task %d made for %s", id, spec.Dataset), nil
	})
}

// SubmitTaskUpdate replaces a task's settings. The task must exist.
func (s *Store) SubmitTaskUpdate(ctx context.Context, id int, opts TaskOpts) (*Job, error) {
	if s.cfg.Tasks == nil {
		return nil, ErrMiddlewareOff
	}
	spec, err := taskSpec(opts)
	if err != nil {
		return nil, err
	}
	if _, err := s.findTask(ctx, id); err != nil {
		return nil, err
	}
	return s.registerProvision(s.taskJob(ActionTaskUpdate, spec.Dataset), func(ctx context.Context) (string, error) {
		if err := s.cfg.Tasks.UpdateSnapshotTask(ctx, id, spec); err != nil {
			return "", err
		}
		return fmt.Sprintf("snapshot task %d saved", id), nil
	})
}

// SubmitTaskDelete removes a task. fixate keeps the planned removal date
// of the snapshots the task made, so they still expire.
func (s *Store) SubmitTaskDelete(ctx context.Context, id int, fixate bool) (*Job, error) {
	if s.cfg.Tasks == nil {
		return nil, ErrMiddlewareOff
	}
	task, err := s.findTask(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.registerProvision(s.taskJob(ActionTaskDelete, task.Dataset), func(ctx context.Context) (string, error) {
		if err := s.cfg.Tasks.DeleteSnapshotTask(ctx, id, fixate); err != nil {
			return "", err
		}
		if fixate {
			return fmt.Sprintf("snapshot task %d deleted; its snapshots expire as planned", id), nil
		}
		return fmt.Sprintf("snapshot task %d deleted; its snapshots stay until removed", id), nil
	})
}

// SubmitTaskRun asks TrueNAS to run a TrueNAS-run task now. A task that
// Pademelon runs goes through the scheduler instead, which freezes the
// guest; this refuses it.
func (s *Store) SubmitTaskRun(ctx context.Context, id int) (*Job, error) {
	if s.cfg.Tasks == nil {
		return nil, ErrMiddlewareOff
	}
	task, err := s.findTask(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.Runner() == truenas.RunnerPademelon {
		return nil, fmt.Errorf("%w: task %d runs with a freeze; the scheduler runs it", ErrBadTask, id)
	}
	return s.registerProvision(s.taskJob(ActionTaskRun, task.Dataset), func(ctx context.Context) (string, error) {
		if err := s.cfg.Tasks.RunSnapshotTask(ctx, id); err != nil {
			return "", err
		}
		return fmt.Sprintf("snapshot task %d started on TrueNAS", id), nil
	})
}
