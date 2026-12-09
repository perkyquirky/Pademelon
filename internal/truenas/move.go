package truenas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DatasetInfo is the part of pool.dataset.query that a zvol move needs.
// Sizes are bytes.
type DatasetInfo struct {
	ID        string
	Type      string // FILESYSTEM or VOLUME
	Used      int64
	Available int64
	Volsize   int64
}

// Dataset returns ErrNoDataset when the dataset does not exist.
var ErrNoDataset = errors.New("dataset does not exist")

// zfsNumber reads a {parsed, rawvalue, value} property as a number.
func zfsNumber(raw json.RawMessage) int64 {
	var prop struct {
		Parsed   json.RawMessage `json:"parsed"`
		Rawvalue *string         `json:"rawvalue"`
	}
	if json.Unmarshal(raw, &prop) != nil {
		return 0
	}
	var n float64
	if json.Unmarshal(prop.Parsed, &n) == nil {
		return int64(n)
	}
	if prop.Rawvalue != nil {
		var v int64
		if _, err := fmt.Sscan(*prop.Rawvalue, &v); err == nil {
			return v
		}
	}
	return 0
}

// Dataset reads one dataset's type and sizes. A missing dataset gives
// ErrNoDataset.
func (c *Client) Dataset(ctx context.Context, id string) (DatasetInfo, error) {
	res, err := c.Call(ctx, "pool.dataset.query", [][]any{{"id", "=", id}})
	if err != nil {
		return DatasetInfo{}, err
	}
	var rows []struct {
		ID        string          `json:"id"`
		Type      string          `json:"type"`
		Used      json.RawMessage `json:"used"`
		Available json.RawMessage `json:"available"`
		Volsize   json.RawMessage `json:"volsize"`
	}
	if err := json.Unmarshal(res, &rows); err != nil {
		return DatasetInfo{}, fmt.Errorf("decode pool.dataset.query: %w", err)
	}
	if len(rows) == 0 {
		return DatasetInfo{}, fmt.Errorf("%w: %s", ErrNoDataset, id)
	}
	r := rows[0]
	return DatasetInfo{ID: r.ID, Type: r.Type, Used: zfsNumber(r.Used),
		Available: zfsNumber(r.Available), Volsize: zfsNumber(r.Volsize)}, nil
}

// WaitJob polls a middleware job until it ends, and returns its error
// when it did not succeed. It polls core.get_jobs instead of holding
// core.job_wait open, so a long copy survives a dropped connection.
func (c *Client) WaitJob(ctx context.Context, id int64, every time.Duration) error {
	for {
		raw, err := c.Call(ctx, "core.get_jobs", [][]any{{"id", "=", id}})
		if err == nil {
			var jobs []struct {
				State string  `json:"state"`
				Error *string `json:"error"`
			}
			if json.Unmarshal(raw, &jobs) == nil && len(jobs) > 0 {
				switch jobs[0].State {
				case "SUCCESS":
					return nil
				case "FAILED", "ABORTED":
					msg := jobs[0].State
					if jobs[0].Error != nil && *jobs[0].Error != "" {
						msg = *jobs[0].Error
					}
					return fmt.Errorf("middleware job %d: %s", id, msg)
				}
			}
		}
		// A read error is often a reconnect; the next round retries.
		select {
		case <-ctx.Done():
			return fmt.Errorf("middleware job %d: %w", id, ctx.Err())
		case <-time.After(every):
		}
	}
}

// jobID reads a job id from a call reply. Calls that run as jobs reply
// with the id; others reply with a result.
func jobID(res json.RawMessage) (int64, bool) {
	var id int64
	if json.Unmarshal(res, &id) == nil && id > 0 {
		return id, true
	}
	return 0, false
}

func renameBody(newName string) map[string]any {
	return map[string]any{"new_name": newName, "recursive": false, "force": false}
}

func replicateBody(source, target string) map[string]any {
	return map[string]any{
		"direction":         "PUSH",
		"transport":         "LOCAL",
		"source_datasets":   []string{source},
		"target_dataset":    target,
		"recursive":         false,
		"properties":        true,
		"name_regex":        ".*",
		"retention_policy":  "NONE",
		"only_from_scratch": true,
		// The default SET would make the copy read-only, and the VM
		// could not write to its disk.
		"readonly": "IGNORE",
		"mount":    false,
	}
}

// RenameDataset renames a dataset in its pool. The snapshots go with
// it. force stays false, so the middleware refuses a dataset in use.
func (c *Client) RenameDataset(ctx context.Context, id, newName string) error {
	res, err := c.Call(ctx, "pool.dataset.rename", id, renameBody(newName))
	if err != nil {
		return fmt.Errorf("rename %s to %s: %w", id, newName, err)
	}
	if job, ok := jobID(res); ok {
		if err := c.WaitJob(ctx, job, 2*time.Second); err != nil {
			return fmt.Errorf("rename %s to %s: %w", id, newName, err)
		}
	}
	return nil
}

// ReplicateLocal copies a zvol and all its snapshots to a new path,
// in the same pool or another one, with a TrueNAS local replication.
// It waits for the copy. The target must not exist yet.
func (c *Client) ReplicateLocal(ctx context.Context, source, target string) error {
	res, err := c.Call(ctx, "replication.run_onetime", replicateBody(source, target))
	if err != nil {
		return fmt.Errorf("copy %s to %s: %w", source, target, err)
	}
	job, ok := jobID(res)
	if !ok {
		return fmt.Errorf("copy %s to %s: no job id in the reply %.120s", source, target, res)
	}
	if err := c.WaitJob(ctx, job, 5*time.Second); err != nil {
		return fmt.Errorf("copy %s to %s: %w", source, target, err)
	}
	return nil
}

// DeleteZvol destroys a zvol and its snapshots. The caller must make
// sure no VM uses it.
func (c *Client) DeleteZvol(ctx context.Context, id string) error {
	if err := ValidDatasetName(id); err != nil || !strings.Contains(id, "/") {
		return fmt.Errorf("refuse to delete %q: not a dataset under a pool", id)
	}
	res, err := c.Call(ctx, "pool.dataset.delete", id, map[string]any{"recursive": true, "force": false})
	if err != nil {
		return fmt.Errorf("delete %s: %w", id, err)
	}
	if job, ok := jobID(res); ok {
		if err := c.WaitJob(ctx, job, 2*time.Second); err != nil {
			return fmt.Errorf("delete %s: %w", id, err)
		}
	}
	return nil
}

// Spec returns the editable part of a task, for an update that changes
// one field.
func (t SnapshotTask) Spec() TaskSpec {
	return TaskSpec{Dataset: t.Dataset, Recursive: t.Recursive, Exclude: t.Exclude,
		LifetimeValue: t.LifetimeValue, LifetimeUnit: t.LifetimeUnit, Enabled: t.Enabled,
		NamingSchema: t.NamingSchema, AllowEmpty: t.AllowEmpty, Schedule: t.Schedule}
}
