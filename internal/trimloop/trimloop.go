// Package trimloop runs the global trim schedule. When the schedule is
// due, it trims each running VM whose agent supports guest-fstrim. It
// trims one VM at a time, so the pool gets one burst of IO at a time.
//
// The schedule comes from two places. TrueNAS keeps the schedule that a
// user sets in the page, as a disabled cron job. Without that job, the
// schedule of PADAMELON_TRIM_SCHEDULE applies. The loop reads TrueNAS
// again every few minutes, so a change in TrueNAS also applies.
package trimloop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

// Store keeps the trim schedule in TrueNAS. *truenas.Client is one.
type Store interface {
	TrimSchedule(ctx context.Context) (truenas.TrimSetting, error)
	SaveTrimSchedule(ctx context.Context, on bool, s schedule.Schedule) error
}

// Sources of the schedule.
const (
	SourceTrueNAS = "truenas"
	SourceEnv     = "env"
	SourceNone    = "none"
)

// State is the trim schedule that applies now.
type State struct {
	On       bool              `json:"on"`
	Schedule schedule.Schedule `json:"schedule"`
	Text     string            `json:"text"`   // the schedule in words; empty when off
	Source   string            `json:"source"` // SourceTrueNAS, SourceEnv or SourceNone
}

// ErrBadSchedule marks a schedule that the loop refuses.
var ErrBadSchedule = errors.New("bad trim schedule")

// refreshEvery is the interval of the reads from TrueNAS.
const refreshEvery = 5 * time.Minute

// JobRunner submits a trim job and reads its state.
type JobRunner interface {
	Submit(domain string, action actions.Action) (*actions.Job, error)
	Job(id string) (actions.Job, bool)
}

// Config wires the loop.
type Config struct {
	// Env is the schedule of PADAMELON_TRIM_SCHEDULE. Nil means none.
	Env *schedule.Schedule
	// Store keeps the schedule in TrueNAS. Nil means that only Env
	// applies, and the page cannot change the schedule.
	Store Store
	Jobs  JobRunner
	VMs   func() []model.VM // the poller's last view
	Now   func() time.Time
	Log   *slog.Logger
	// Poll is the job-state poll interval. Zero is one second.
	Poll time.Duration
	// JobWait bounds the wait for one trim job. Zero is TrimTimeout
	// plus two minutes.
	JobWait time.Duration
}

// Loop runs the trim schedule. Make one with New, start it with Run.
type Loop struct {
	cfg Config

	mu      sync.Mutex
	state   State
	matcher *schedule.Matcher // nil when the schedule is off
	read    time.Time         // the last read from TrueNAS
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
	l := &Loop{cfg: cfg}
	l.useEnv()
	return l
}

// useEnv makes the schedule of PADAMELON_TRIM_SCHEDULE apply. The caller
// holds mu, or the loop is new.
func (l *Loop) useEnv() {
	l.state, l.matcher = State{Source: SourceNone}, nil
	if l.cfg.Env == nil {
		return
	}
	m, err := schedule.Parse(*l.cfg.Env)
	if err != nil {
		return
	}
	l.state = State{On: true, Schedule: *l.cfg.Env, Text: schedule.Describe(*l.cfg.Env), Source: SourceEnv}
	l.matcher = m
}

// CanSave tells if the page can change the schedule.
func (l *Loop) CanSave() bool { return l.cfg.Store != nil }

// Current gives the schedule that applies now.
func (l *Loop) Current() State {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state
}

// Check validates a trim schedule. A trim runs at most one time in each
// hour, so the minute field must be one number.
func Check(s schedule.Schedule) error {
	if _, err := schedule.Parse(s); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSchedule, err)
	}
	if n, err := strconv.Atoi(s.Minute); err != nil || n < 0 || n > 59 {
		return fmt.Errorf("%w: the minute must be one number from 0 to 59, because a trim runs at most one time each hour", ErrBadSchedule)
	}
	if s.Begin != "" || s.End != "" {
		return fmt.Errorf("%w: a trim schedule has no time window", ErrBadSchedule)
	}
	return nil
}

// Save writes the schedule to TrueNAS, and applies it at once.
func (l *Loop) Save(ctx context.Context, on bool, s schedule.Schedule) (State, error) {
	if l.cfg.Store == nil {
		return State{}, fmt.Errorf("%w: the schedule can change only with the TrueNAS middleware", ErrBadSchedule)
	}
	if err := Check(s); err != nil {
		return State{}, err
	}
	if err := l.cfg.Store.SaveTrimSchedule(ctx, on, s); err != nil {
		return State{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.apply(truenas.TrimSetting{Found: true, On: on, Schedule: s})
	l.read = time.Now()
	l.cfg.Log.Info("trim schedule saved in TrueNAS", "on", on, "schedule", l.state.Text)
	return l.state, nil
}

// apply makes a TrueNAS setting apply. The caller holds mu.
func (l *Loop) apply(set truenas.TrimSetting) {
	if !set.Found {
		l.useEnv()
		return
	}
	m, err := schedule.Parse(set.Schedule)
	if err != nil {
		l.cfg.Log.Warn("trim schedule in TrueNAS is not valid; the trim is off", "err", err)
		l.state, l.matcher = State{Schedule: set.Schedule, Source: SourceTrueNAS}, nil
		return
	}
	l.state = State{On: set.On, Schedule: set.Schedule, Source: SourceTrueNAS}
	l.matcher = nil
	if set.On {
		l.state.Text = schedule.Describe(set.Schedule)
		l.matcher = m
	}
}

// refresh reads the schedule from TrueNAS, at most one time in each
// refreshEvery. A read error keeps the schedule that applies now.
func (l *Loop) refresh(ctx context.Context, force bool) {
	if l.cfg.Store == nil {
		return
	}
	l.mu.Lock()
	due := force || time.Since(l.read) >= refreshEvery
	l.mu.Unlock()
	if !due {
		return
	}
	set, err := l.cfg.Store.TrimSchedule(ctx)
	if err != nil {
		l.cfg.Log.Debug("trim schedule: read from TrueNAS failed; the schedule does not change", "err", err)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.read = time.Now()
	before := l.state
	l.apply(set)
	if l.state != before {
		l.cfg.Log.Info("trim schedule changed", "source", l.state.Source, "on", l.state.On, "schedule", l.state.Text)
	}
}

// due tells if the schedule is due at t.
func (l *Loop) due(t time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.matcher != nil && l.matcher.Due(t)
}

// Run checks the schedule one time each minute until ctx ends. A run
// that is longer than one minute does not start a second run, because
// the loop checks again only after the run ends. The loop does not
// repeat the runs that it missed.
func (l *Loop) Run(ctx context.Context) {
	l.refresh(ctx, true)
	for {
		now := l.cfg.Now()
		next := now.Truncate(time.Minute).Add(time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-time.After(next.Sub(now)):
		}
		l.refresh(ctx, false)
		if t := l.cfg.Now(); l.due(t) {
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
