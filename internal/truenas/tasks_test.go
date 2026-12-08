package truenas

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTaskCoversAndRunner(t *testing.T) {
	task := SnapshotTask{Dataset: "tank/vms", Recursive: true, Exclude: []string{"tank/vms/scratch"}}
	for ds, want := range map[string]bool{
		"tank/vms":               true,
		"tank/vms/alpine-disk1":  true,
		"tank/vms/scratch":       false,
		"tank/vms/scratch/a":     false,
		"tank/vmsx/alpine-disk1": false,
		"tank":                   false,
	} {
		if got := task.Covers(ds); got != want {
			t.Errorf("recursive Covers(%q) = %v, want %v", ds, got, want)
		}
	}
	flat := SnapshotTask{Dataset: "tank/vms"}
	if flat.Covers("tank/vms/alpine-disk1") {
		t.Error("a non-recursive task covers a child")
	}

	for _, tc := range []struct {
		task SnapshotTask
		want string
	}{
		{SnapshotTask{Enabled: true, NamingSchema: "auto-%Y"}, RunnerTrueNAS},
		{SnapshotTask{Enabled: true, NamingSchema: "pademelon-auto-%Y"}, RunnerTrueNAS},
		{SnapshotTask{NamingSchema: "pademelon-auto-%Y"}, RunnerPademelon},
		{SnapshotTask{NamingSchema: "auto-%Y"}, RunnerOff},
	} {
		if got := tc.task.Runner(); got != tc.want {
			t.Errorf("Runner(%+v) = %q, want %q", tc.task, got, tc.want)
		}
	}
}

func TestTaskStateDecode(t *testing.T) {
	var tasks []SnapshotTask
	raw := `[
	 {"id":1,"dataset":"tank/vms","state":{"state":"FINISHED","datetime":{"$date":1765170000000}}},
	 {"id":2,"dataset":"tank/a","state":{"state":"ERROR","error":"pool is busy","datetime":1765170000000}},
	 {"id":3,"dataset":"tank/b","state":{"state":"PENDING"}},
	 {"id":4,"dataset":"tank/c","state":null}
	]`
	if err := json.Unmarshal([]byte(raw), &tasks); err != nil {
		t.Fatal(err)
	}
	want := time.UnixMilli(1765170000000).UTC()
	if s := tasks[0].State; s.State != "FINISHED" || !s.When.Equal(want) {
		t.Errorf("task 1 state = %+v", s)
	}
	if s := tasks[1].State; s.State != "ERROR" || s.Error != "pool is busy" || !s.When.Equal(want) {
		t.Errorf("task 2 state = %+v", s)
	}
	if s := tasks[2].State; s.State != "PENDING" || !s.When.IsZero() {
		t.Errorf("task 3 state = %+v", s)
	}
	if s := tasks[3].State; s.State != "" {
		t.Errorf("task 4 state = %+v", s)
	}
}

func TestReplicationCovers(t *testing.T) {
	r := ReplicationTask{SourceDatasets: []string{"tank/vms"}, Recursive: true}
	if !r.Covers("tank/vms/a") || r.Covers("tank/other") {
		t.Error("recursive replication coverage is wrong")
	}
	r.Recursive = false
	if r.Covers("tank/vms/a") || !r.Covers("tank/vms") {
		t.Error("flat replication coverage is wrong")
	}
}
