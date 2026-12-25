package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"pademelon/internal/actions"
	"pademelon/internal/model"
	"pademelon/internal/schedule"
	"pademelon/internal/truenas"
)

type fakeTasks struct {
	snaps []truenas.SnapshotTask
	reps  []truenas.ReplicationTask
}

func (f *fakeTasks) SnapshotTasks(context.Context) ([]truenas.SnapshotTask, error) {
	return f.snaps, nil
}
func (f *fakeTasks) ReplicationTasks(context.Context) ([]truenas.ReplicationTask, error) {
	return f.reps, nil
}

type fakeRuns map[int]schedule.Run

func (f fakeRuns) LastRun(id int) (schedule.Run, bool) { r, ok := f[id]; return r, ok }
func (f fakeRuns) RunNow(_ context.Context, id int) error {
	f[id] = schedule.Run{State: "RUNNING"}
	return nil
}

type fakeTaskJobs struct {
	created actions.TaskOpts
	updated int
	deleted int
	fixate  bool
	ran     int
}

func (f *fakeTaskJobs) SubmitTaskCreate(o actions.TaskOpts) (*actions.Job, error) {
	if o.Dataset == "" {
		return nil, fmt.Errorf("%w: dataset", actions.ErrBadTask)
	}
	f.created = o
	return &actions.Job{ID: "t1"}, nil
}
func (f *fakeTaskJobs) SubmitTaskUpdate(_ context.Context, id int, _ actions.TaskOpts) (*actions.Job, error) {
	f.updated = id
	return &actions.Job{ID: "t2"}, nil
}
func (f *fakeTaskJobs) SubmitTaskDelete(_ context.Context, id int, fixate bool) (*actions.Job, error) {
	f.deleted, f.fixate = id, fixate
	return &actions.Job{ID: "t3"}, nil
}
func (f *fakeTaskJobs) SubmitTaskRun(_ context.Context, id int) (*actions.Job, error) {
	f.ran = id
	return &actions.Job{ID: "t4"}, nil
}

// TestTaskWriteRoutes checks the task write routes. The login guards
// them, and the body reaches the store. "Run now" goes to the scheduler
// for a freeze task, and to TrueNAS for all other tasks.
func TestTaskWriteRoutes(t *testing.T) {
	runs := fakeRuns{}
	jobs := &fakeTaskJobs{}
	s := New(Config{Truenas: adminKey(), Cache: model.NewCache(), Log: discardLogger(), Theme: DefaultTheme, Token: "tok-1",
		Tasks: &fakeTasks{snaps: []truenas.SnapshotTask{
			{ID: 1, Dataset: "tank", Enabled: true, NamingSchema: "auto-%Y-%m-%d_%H-%M"},
			{ID: 2, Dataset: "tank/vms/a-disk1", NamingSchema: "pademelon-auto-%Y-%m-%d_%H-%M"},
		}},
		TaskJobs: jobs, TaskRuns: runs})
	cookie := loginCookie(t, s, "tok-1")

	if rec := postJSON(s, "/api/tasks", "", `{"dataset":"tank"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("create without login = %d, want 401", rec.Code)
	}
	if rec := postJSON(s, "/api/tasks", cookie, `{"dataset":"tank","freeze":true,"lifetimeValue":2}`); rec.Code != http.StatusAccepted || jobs.created.Dataset != "tank" || !jobs.created.Freeze {
		t.Errorf("create = %d %s, store got %+v", rec.Code, rec.Body.String(), jobs.created)
	}
	if rec := postJSON(s, "/api/tasks", cookie, `{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("refused create = %d, want 400", rec.Code)
	}
	if rec := postJSON(s, "/api/tasks/7/update", cookie, `{"dataset":"tank"}`); rec.Code != http.StatusAccepted || jobs.updated != 7 {
		t.Errorf("update = %d, store got %d", rec.Code, jobs.updated)
	}
	if rec := postJSON(s, "/api/tasks/x/update", cookie, `{}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad id = %d, want 400", rec.Code)
	}
	if rec := postJSON(s, "/api/tasks/7/delete", cookie, `{"fixate":true}`); rec.Code != http.StatusAccepted || jobs.deleted != 7 || !jobs.fixate {
		t.Errorf("delete = %d, store got %d %v", rec.Code, jobs.deleted, jobs.fixate)
	}
	if rec := postJSON(s, "/api/tasks/1/run", cookie, `{}`); rec.Code != http.StatusAccepted || jobs.ran != 1 {
		t.Errorf("run TrueNAS task = %d, store ran %d", rec.Code, jobs.ran)
	}
	if rec := postJSON(s, "/api/tasks/2/run", cookie, `{}`); rec.Code != http.StatusAccepted {
		t.Errorf("run freeze task = %d %s", rec.Code, rec.Body.String())
	}
	if _, ok := runs[2]; !ok || jobs.ran == 2 {
		t.Error("the freeze task did not go to the scheduler")
	}
}

func TestTasksRoute(t *testing.T) {
	cache := model.NewCache()
	cache.Set(model.Snapshot{VMs: []model.VM{
		{Domain: "4_alpine", Disks: []model.Disk{{Source: "/dev/zvol/tank/vms/alpine-disk1"}}},
		{Domain: "5_win", Disks: []model.Disk{{Source: "/dev/zvol/nvme/win-disk1"}}},
	}})
	when := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	s := New(Config{Token: testToken, Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme,
		Tasks: &fakeTasks{
			snaps: []truenas.SnapshotTask{
				{ID: 1, Dataset: "tank/vms", Recursive: true, Enabled: true, NamingSchema: "auto-%Y-%m-%d_%H-%M",
					LifetimeValue: 2, LifetimeUnit: "WEEK", Schedule: schedule.Schedule{Minute: "0", Hour: "3"}},
				{ID: 2, Dataset: "nvme/win-disk1", NamingSchema: "pademelon-auto-%Y-%m-%d_%H-%M",
					LifetimeValue: 1, LifetimeUnit: "DAY", Schedule: schedule.Schedule{Minute: "0"}},
			},
			reps: []truenas.ReplicationTask{{ID: 9, Name: "offsite", SourceDatasets: []string{"tank/vms"}, Recursive: true}},
		},
		TaskRuns: fakeRuns{2: {When: when, State: "FINISHED"}},
	})
	code, _, body := doGetBody(s, "/api/tasks", bearer())
	if code != http.StatusOK {
		t.Fatalf("tasks = %d %s", code, body)
	}
	var got struct {
		Tasks        []map[string]any `json:"tasks"`
		Replications []map[string]any `json:"replications"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 2 || len(got.Replications) != 1 {
		t.Fatalf("got %d tasks, %d replications", len(got.Tasks), len(got.Replications))
	}
	first, second := got.Tasks[0], got.Tasks[1]
	if first["runner"] != "truenas" || first["scheduleText"] != "every day at 03:00" || first["keepText"] != "2 weeks" {
		t.Errorf("task 1 = %v", first)
	}
	if vms := first["vms"].([]any); len(vms) != 1 || vms[0] != "4_alpine" {
		t.Errorf("task 1 covers %v, want 4_alpine", vms)
	}
	if second["runner"] != "pademelon" {
		t.Errorf("task 2 runner = %v, want pademelon", second["runner"])
	}
	if st := second["state"].(map[string]any); st["state"] != "FINISHED" || st["when"] != when.Format(time.RFC3339) {
		t.Errorf("task 2 state = %v, want the scheduler's record", st)
	}
	if vms := got.Replications[0]["vms"].([]any); len(vms) != 1 || vms[0] != "4_alpine" {
		t.Errorf("replication covers %v, want 4_alpine", vms)
	}

	off := New(Config{Token: testToken, Truenas: adminKey(), Cache: cache, Log: discardLogger(), Theme: DefaultTheme})
	if code, _, _ := doGetBody(off, "/api/tasks", bearer()); code != http.StatusServiceUnavailable {
		t.Errorf("no tasks source = %d, want 503", code)
	}
}
