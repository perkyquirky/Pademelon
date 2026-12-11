package web

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

// TasksSource is the set of middleware reads for the tasks dialog.
type TasksSource interface {
	SnapshotTasks(ctx context.Context) ([]truenas.SnapshotTask, error)
	ReplicationTasks(ctx context.Context) ([]truenas.ReplicationTask, error)
}

// TaskScheduler is the scheduler that runs freeze tasks: their last
// run, and "run now". Nil means no scheduler; only the TrueNAS state is
// shown, and a freeze task cannot run.
type TaskScheduler interface {
	LastRun(taskID int) (schedule.Run, bool)
	RunNow(ctx context.Context, taskID int) error
}

// TaskSubmitter is the actions store's task jobs.
type TaskSubmitter interface {
	SubmitTaskCreate(opts actions.TaskOpts) (*actions.Job, error)
	SubmitTaskUpdate(ctx context.Context, id int, opts actions.TaskOpts) (*actions.Job, error)
	SubmitTaskDelete(ctx context.Context, id int, fixate bool) (*actions.Job, error)
	SubmitTaskRun(ctx context.Context, id int) (*actions.Job, error)
}

// vmZvols maps each VM's zvol datasets to the VM's domain name.
func vmZvols(vms []model.VM) map[string]string {
	out := map[string]string{}
	for _, vm := range vms {
		for _, d := range vm.Disks {
			if ds, ok := truenas.DatasetFromDiskSource(d.Source); ok {
				out[ds] = vm.Domain
			}
		}
	}
	return out
}

// coveredVMs lists the domains whose zvols the covers function accepts.
func coveredVMs(zvols map[string]string, covers func(string) bool) []string {
	seen := map[string]bool{}
	out := []string{}
	for ds, domain := range zvols {
		if covers(ds) && !seen[domain] {
			seen[domain] = true
			out = append(out, domain)
		}
	}
	sort.Strings(out)
	return out
}

func stateView(st truenas.TaskState) map[string]any {
	v := map[string]any{"state": st.State, "error": st.Error}
	if !st.When.IsZero() {
		v["when"] = st.When.Format(time.RFC3339)
	}
	return v
}

// handleTasks serves every periodic snapshot task and replication task,
// each with the VMs it covers, a short schedule text and who runs it.
// A middleware failure answers 502 with its reason.
func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	if s.tasks == nil {
		http.Error(w, "middleware integration is off", http.StatusServiceUnavailable)
		return
	}
	snaps, err := s.tasks.SnapshotTasks(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	reps, err := s.tasks.ReplicationTasks(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	zvols := vmZvols(s.cache.Get().VMs)

	taskRows := []map[string]any{}
	for _, t := range snaps {
		state := stateView(t.State)
		runner := t.Runner()
		// TrueNAS keeps no run state for a disabled task, so a task that
		// Pademelon runs shows the scheduler's own record.
		if runner == truenas.RunnerPademelon && s.taskRuns != nil {
			if run, ok := s.taskRuns.LastRun(t.ID); ok {
				state = map[string]any{"state": run.State, "error": run.Error, "when": run.When.Format(time.RFC3339)}
			}
		}
		exclude := t.Exclude
		if exclude == nil {
			exclude = []string{}
		}
		taskRows = append(taskRows, map[string]any{
			"id":            t.ID,
			"dataset":       t.Dataset,
			"recursive":     t.Recursive,
			"exclude":       exclude,
			"lifetimeValue": t.LifetimeValue,
			"lifetimeUnit":  t.LifetimeUnit,
			"enabled":       t.Enabled,
			"namingSchema":  t.NamingSchema,
			"allowEmpty":    t.AllowEmpty,
			"schedule":      t.Schedule,
			"scheduleText":  schedule.Describe(t.Schedule),
			"keepText":      schedule.DescribeLifetime(t.LifetimeValue, t.LifetimeUnit),
			"runner":        runner,
			"vms":           coveredVMs(zvols, t.Covers),
			"state":         state,
		})
	}

	repRows := []map[string]any{}
	for _, rt := range reps {
		sched := "on demand"
		if rt.Schedule != nil {
			sched = schedule.Describe(*rt.Schedule)
		} else if rt.Auto {
			sched = "after its snapshot tasks"
		}
		sources := rt.SourceDatasets
		if sources == nil {
			sources = []string{}
		}
		repRows = append(repRows, map[string]any{
			"id":           rt.ID,
			"name":         rt.Name,
			"direction":    rt.Direction,
			"transport":    rt.Transport,
			"sources":      sources,
			"target":       rt.TargetDataset,
			"recursive":    rt.Recursive,
			"enabled":      rt.Enabled,
			"scheduleText": sched,
			// The page writes the schedule in words in the chosen
			// language. It needs the fields, not only the English text.
			"schedule": rt.Schedule,
			"auto":     rt.Auto,
			"vms":      coveredVMs(zvols, rt.Covers),
			"state":    stateView(rt.State),
		})
	}

	// TrueNAS runs its snapshot tasks in the time zone of the NAS, and
	// the schedule preview shows the runs in that zone. Pademelon runs
	// the freeze tasks on the clock of the container.
	zone := ""
	if tz, ok := s.tasks.(interface {
		SystemTimezone(ctx context.Context) (string, error)
	}); ok {
		zone, _ = tz.SystemTimezone(r.Context())
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, map[string]any{"tasks": taskRows, "replications": repRows,
		"timezone": zone, "containerTimezone": containerZone()})
}

// taskID reads the {id} path segment.
func (s *Server) taskID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "task id is not a positive number"})
		return 0, false
	}
	return id, true
}

func (s *Server) decodeTaskOpts(w http.ResponseWriter, r *http.Request) (actions.TaskOpts, bool) {
	var opts actions.TaskOpts
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&opts); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "a task needs a JSON body"})
		return opts, false
	}
	return opts, true
}

func (s *Server) handleTaskCreate(w http.ResponseWriter, r *http.Request) {
	opts, ok := s.decodeTaskOpts(w, r)
	if !ok {
		return
	}
	job, err := s.taskJobs.SubmitTaskCreate(opts)
	if s.editSentinel(w, "task", job, err) {
		s.log.Info("task create submitted", "dataset", opts.Dataset, "freeze", opts.Freeze, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) handleTaskUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := s.taskID(w, r)
	if !ok {
		return
	}
	opts, ok := s.decodeTaskOpts(w, r)
	if !ok {
		return
	}
	job, err := s.taskJobs.SubmitTaskUpdate(r.Context(), id, opts)
	if s.editSentinel(w, "task", job, err) {
		s.log.Info("task update submitted", "task", id, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

func (s *Server) handleTaskDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.taskID(w, r)
	if !ok {
		return
	}
	var body struct {
		Fixate bool `json:"fixate"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "task delete needs a JSON body: {fixate}"})
		return
	}
	job, err := s.taskJobs.SubmitTaskDelete(r.Context(), id, body.Fixate)
	if s.editSentinel(w, "task", job, err) {
		s.log.Info("task delete submitted", "task", id, "fixate", body.Fixate, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}

// handleTaskRun runs a task now. A freeze task goes to the scheduler,
// which freezes the guest; any other task goes to TrueNAS.
func (s *Server) handleTaskRun(w http.ResponseWriter, r *http.Request) {
	id, ok := s.taskID(w, r)
	if !ok {
		return
	}
	if s.tasks == nil {
		s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "middleware integration is off"})
		return
	}
	tasks, err := s.tasks.SnapshotTasks(r.Context())
	if err != nil {
		s.actionJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	for _, t := range tasks {
		if t.ID != id || t.Runner() != truenas.RunnerPademelon {
			continue
		}
		if s.taskRuns == nil {
			s.actionJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the scheduler is off"})
			return
		}
		if err := s.taskRuns.RunNow(r.Context(), id); err != nil {
			s.actionJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return
		}
		s.log.Info("freeze task run requested", "task", id)
		s.actionJSON(w, http.StatusAccepted, map[string]any{"scheduler": true, "task": id})
		return
	}
	job, err := s.taskJobs.SubmitTaskRun(r.Context(), id)
	if s.editSentinel(w, "task", job, err) {
		s.log.Info("task run submitted", "task", id, "job", job.ID)
		s.actionJSON(w, http.StatusAccepted, job)
	}
}
