package truenas

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pademelon/internal/schedule"
)

// SnapshotTask is one TrueNAS periodic snapshot task, as
// pool.snapshottask.query sends it on 25.10.
type SnapshotTask struct {
	ID            int               `json:"id"`
	Dataset       string            `json:"dataset"`
	Recursive     bool              `json:"recursive"`
	Exclude       []string          `json:"exclude"`
	LifetimeValue int               `json:"lifetime_value"`
	LifetimeUnit  string            `json:"lifetime_unit"`
	Enabled       bool              `json:"enabled"`
	NamingSchema  string            `json:"naming_schema"`
	AllowEmpty    bool              `json:"allow_empty"`
	Schedule      schedule.Schedule `json:"schedule"`
	State         TaskState         `json:"state"`
}

// The runners of a snapshot task.
const (
	RunnerTrueNAS   = "truenas"   // enabled: TrueNAS runs it, without a guest freeze
	RunnerPademelon = "pademelon" // disabled, pademelon- schema: Pademelon runs it with a freeze
	RunnerOff       = "off"       // disabled: nothing runs it
)

// PademelonSchemaPrefix marks the naming schema of a task that
// Pademelon runs. The marker lives in TrueNAS, so it needs no state in
// Pademelon and shows in the TrueNAS UI.
const PademelonSchemaPrefix = "pademelon-"

// Runner tells who takes the task's snapshots.
func (t SnapshotTask) Runner() string {
	switch {
	case t.Enabled:
		return RunnerTrueNAS
	case strings.HasPrefix(t.NamingSchema, PademelonSchemaPrefix):
		return RunnerPademelon
	default:
		return RunnerOff
	}
}

// Covers tells if the task snapshots the dataset. That is true for the
// dataset of the task. It is also true for a child of it, if the task is
// recursive and does not exclude the child.
func (t SnapshotTask) Covers(dataset string) bool {
	if dataset == t.Dataset {
		return true
	}
	if !t.Recursive || !strings.HasPrefix(dataset, t.Dataset+"/") {
		return false
	}
	for _, ex := range t.Exclude {
		if dataset == ex || strings.HasPrefix(dataset, ex+"/") {
			return false
		}
	}
	return true
}

// TaskState is the last-run state that TrueNAS keeps for a task. The
// 25.10 schema leaves it untyped, so the decode is tolerant: a shape it
// cannot read leaves the fields empty.
type TaskState struct {
	State string    `json:"state"`
	Error string    `json:"error,omitempty"`
	When  time.Time `json:"when,omitempty"`
}

// UnmarshalJSON reads {"state": "...", "error": "...", "datetime": ...}.
// The datetime comes as {"$date": milliseconds} or as a number of
// milliseconds.
func (s *TaskState) UnmarshalJSON(b []byte) error {
	var raw struct {
		State    string          `json:"state"`
		Error    *string         `json:"error"`
		Datetime json.RawMessage `json:"datetime"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		*s = TaskState{}
		return nil
	}
	*s = TaskState{State: raw.State}
	if raw.Error != nil {
		s.Error = *raw.Error
	}
	var ms int64
	var wrapped struct {
		Date int64 `json:"$date"`
	}
	if err := json.Unmarshal(raw.Datetime, &wrapped); err == nil && wrapped.Date > 0 {
		ms = wrapped.Date
	} else if err := json.Unmarshal(raw.Datetime, &ms); err != nil {
		ms = 0
	}
	if ms > 0 {
		s.When = time.UnixMilli(ms).UTC()
	}
	return nil
}

// ReplicationTask is the part of a TrueNAS replication task that
// Pademelon shows. Pademelon does not change replication tasks.
type ReplicationTask struct {
	ID             int                `json:"id"`
	Name           string             `json:"name"`
	Direction      string             `json:"direction"`
	Transport      string             `json:"transport"`
	SourceDatasets []string           `json:"source_datasets"`
	TargetDataset  string             `json:"target_dataset"`
	Recursive      bool               `json:"recursive"`
	Enabled        bool               `json:"enabled"`
	Auto           bool               `json:"auto"`
	Schedule       *schedule.Schedule `json:"schedule"`
	State          TaskState          `json:"state"`
}

// Covers tells if the replication task sends the dataset.
func (r ReplicationTask) Covers(dataset string) bool {
	for _, src := range r.SourceDatasets {
		if dataset == src || (r.Recursive && strings.HasPrefix(dataset, src+"/")) {
			return true
		}
	}
	return false
}

// SnapshotTasks lists every periodic snapshot task.
func (c *Client) SnapshotTasks(ctx context.Context) ([]SnapshotTask, error) {
	res, err := c.Call(ctx, "pool.snapshottask.query")
	if err != nil {
		return nil, err
	}
	var out []SnapshotTask
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, fmt.Errorf("decode pool.snapshottask.query: %w", err)
	}
	return out, nil
}

// ReplicationTasks lists every replication task.
func (c *Client) ReplicationTasks(ctx context.Context) ([]ReplicationTask, error) {
	res, err := c.Call(ctx, "replication.query")
	if err != nil {
		return nil, err
	}
	var out []ReplicationTask
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, fmt.Errorf("decode replication.query: %w", err)
	}
	return out, nil
}

// TaskSpec is the editable part of a periodic snapshot task: the body
// of pool.snapshottask.create and update.
type TaskSpec struct {
	Dataset       string
	Recursive     bool
	Exclude       []string
	LifetimeValue int
	LifetimeUnit  string
	Enabled       bool
	NamingSchema  string
	AllowEmpty    bool
	Schedule      schedule.Schedule
}

func (t TaskSpec) body() map[string]any {
	exclude := t.Exclude
	if exclude == nil {
		exclude = []string{}
	}
	return map[string]any{
		"dataset":        t.Dataset,
		"recursive":      t.Recursive,
		"exclude":        exclude,
		"lifetime_value": t.LifetimeValue,
		"lifetime_unit":  t.LifetimeUnit,
		"enabled":        t.Enabled,
		"naming_schema":  t.NamingSchema,
		"allow_empty":    t.AllowEmpty,
		"schedule": map[string]any{
			"minute": t.Schedule.Minute,
			"hour":   t.Schedule.Hour,
			"dom":    t.Schedule.Dom,
			"month":  t.Schedule.Month,
			"dow":    t.Schedule.Dow,
			"begin":  t.Schedule.Begin,
			"end":    t.Schedule.End,
		},
	}
}

// CreateSnapshotTask makes a periodic snapshot task and returns its id.
func (c *Client) CreateSnapshotTask(ctx context.Context, spec TaskSpec) (int, error) {
	res, err := c.Call(ctx, "pool.snapshottask.create", spec.body())
	if err != nil {
		return 0, fmt.Errorf("create snapshot task: %w", err)
	}
	var row struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(res, &row); err != nil || row.ID == 0 {
		return 0, fmt.Errorf("create snapshot task: no id in the reply %.120s", res)
	}
	return row.ID, nil
}

// UpdateSnapshotTask replaces the editable fields of a task.
func (c *Client) UpdateSnapshotTask(ctx context.Context, id int, spec TaskSpec) error {
	if _, err := c.Call(ctx, "pool.snapshottask.update", id, spec.body()); err != nil {
		return fmt.Errorf("update snapshot task %d: %w", id, err)
	}
	return nil
}

// DeleteSnapshotTask removes a task. With fixate true, the snapshots
// it made keep their planned removal date and still expire; with false
// they stay until someone removes them.
func (c *Client) DeleteSnapshotTask(ctx context.Context, id int, fixate bool) error {
	if _, err := c.Call(ctx, "pool.snapshottask.delete", id, map[string]any{"fixate_removal_date": fixate}); err != nil {
		return fmt.Errorf("delete snapshot task %d: %w", id, err)
	}
	return nil
}

// RunSnapshotTask asks TrueNAS to run a task now. Use it for TrueNAS-run
// tasks only: it takes the snapshot without a guest freeze.
func (c *Client) RunSnapshotTask(ctx context.Context, id int) error {
	if _, err := c.Call(ctx, "pool.snapshottask.run", id); err != nil {
		return fmt.Errorf("run snapshot task %d: %w", id, err)
	}
	return nil
}
