// Package trimloop runs the global trim schedule. When the schedule is
// due, it trims each running VM whose agent supports guest-fstrim. It
// trims one VM at a time, so the pool gets one burst of IO at a time.
// The schedule is a setting, not a TrueNAS task, so the loop keeps no
// state.
package trimloop

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
)

// JobRunner submits a trim job and reads its state.
type JobRunner interface {
	Submit(domain string, action actions.Action) (*actions.Job, error)
	Job(id string) (actions.Job, bool)
}

// Config wires the loop.
type Config struct {
	Schedule *schedule.Matcher
	Jobs     JobRunner
	VMs      func() []model.VM // the poller's last view
	Now      func() time.Time
	Log      *slog.Logger
	// Poll is the job-state poll interval. Zero is one second.
	Poll time.Duration
	// JobWait bounds the wait for one trim job. Zero is TrimTimeout
	// plus two minutes.
	JobWait time.Duration
}

// Loop runs the trim schedule. Make one with New, start it with Run.
type Loop struct {
	cfg Config
}

// New returns a Loop with the defaults filled in.
func New(cfg Config) *Loop {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Poll <= 0 {
		cfg.Poll = time.Second
	}
	if cfg.JobWait <= 0 {
		cfg.JobWait = 12 * time.Minute
	}
	return &Loop{cfg: cfg}
}

// Run checks the schedule one time each minute until ctx ends. A run
// that is longer than one minute does not start a second run, because
// the loop checks again only after the run ends. The loop does not
// repeat the runs that it missed.
func (l *Loop) Run(ctx context.Context) {
	for {
		now := l.cfg.Now()
		next := now.Truncate(time.Minute).Add(time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		if t := l.cfg.Now(); l.cfg.Schedule.Due(t) {
			l.TrimAll(ctx)
		}
	}
}

// Candidates gives the VMs that a scheduled trim includes: running, with
// an agent that answers and supports guest-fstrim.
func Candidates(vms []model.VM) []string {
	var out []string
	for i := range vms {
		if actions.Trimmable(&vms[i]) {
			out = append(out, vms[i].Domain)
		}
	}
	return out
}

// TrimAll trims the candidate VMs one at a time. It returns the number of
// trims that finished well.
func (l *Loop) TrimAll(ctx context.Context) int {
	domains := Candidates(l.cfg.VMs())
	l.cfg.Log.Info("trim schedule: run started", "vms", len(domains))
	ok := 0
	for _, domain := range domains {
		if ctx.Err() != nil {
			return ok
		}
		job, err := l.cfg.Jobs.Submit(domain, actions.ActionTrim)
		switch {
		case errors.Is(err, actions.ErrInFlight):
			l.cfg.Log.Info("trim schedule: skipped, a trim of the VM is running", "domain", domain)
			continue
		case err != nil:
			l.cfg.Log.Warn("trim schedule: submit failed", "domain", domain, "err", err)
			continue
		}
		final := l.wait(ctx, job.ID)
		if final.State == actions.StateOK {
			ok++
			l.cfg.Log.Info("trim schedule: VM trimmed", "domain", domain, "detail", final.Detail)
		} else {
			l.cfg.Log.Warn("trim schedule: trim failed", "domain", domain, "state", final.State, "detail", final.Detail)
		}
	}
	return ok
}

// wait polls the job until it ends, or until JobWait or ctx ends.
func (l *Loop) wait(ctx context.Context, id string) actions.Job {
	deadline := time.Now().Add(l.cfg.JobWait)
	for {
		j, ok := l.cfg.Jobs.Job(id)
		if ok && j.State != actions.StatePending && j.State != actions.StateRunning {
			return j
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return actions.Job{ID: id, State: actions.StateTimeout, Detail: "the trim loop stopped its wait"}
		}
		select {
		case <-ctx.Done():
		case <-time.After(l.cfg.Poll):
		}
	}
}
