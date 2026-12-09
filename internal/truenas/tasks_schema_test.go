package truenas

import (
	"encoding/json"
	"os"
	"testing"
)

// tasksSchemaFile holds the 25.10 schemas of the snapshot-task,
// replication, dataset and auth calls, saved with core.get_methods (the
// command is in documentation/TROUBLESHOOTING.md). Save a new copy after
// each TrueNAS upgrade.
const tasksSchemaFile = "testdata/tasks-schema-25.10.json"

// methodArgs reads the argument schemas of one method: each argument as
// its property names (nil for a scalar argument).
func methodArgs(t *testing.T, method string) [][]string {
	t.Helper()
	raw, err := os.ReadFile(tasksSchemaFile)
	if err != nil {
		t.Fatalf("read %s: %v", tasksSchemaFile, err)
	}
	var file map[string][]struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("decode %s: %v", tasksSchemaFile, err)
	}
	args, ok := file[method]
	if !ok || args == nil {
		t.Fatalf("%s has no schema for %s", tasksSchemaFile, method)
	}
	out := make([][]string, len(args))
	for i, a := range args {
		for name := range a.Properties {
			out[i] = append(out[i], name)
		}
	}
	return out
}

func allowed(names []string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// TestTaskBodyMatchesSchema checks that the create and update bodies use
// only fields that the 25.10 middleware accepts. It also checks that they
// send every create field, so no middleware default changes a task.
func TestTaskBodyMatchesSchema(t *testing.T) {
	body := TaskSpec{}.body()
	create := methodArgs(t, "pool.snapshottask.create")
	update := methodArgs(t, "pool.snapshottask.update")
	if len(update) != 2 || update[0] != nil {
		t.Fatalf("pool.snapshottask.update args = %v, want (id, data)", update)
	}
	for name, label := range map[string][]string{"create": create[0], "update": update[1]} {
		ok := allowed(label)
		for key := range body {
			if !ok[key] {
				t.Errorf("%s does not accept %q", name, key)
			}
		}
	}
	for _, key := range create[0] {
		if _, sent := body[key]; !sent {
			t.Errorf("the task body leaves out create field %q", key)
		}
	}
	del := methodArgs(t, "pool.snapshottask.delete")
	if len(del) != 2 || !allowed(del[1])["fixate_removal_date"] {
		t.Errorf("pool.snapshottask.delete args = %v, want (id, {fixate_removal_date})", del)
	}
	run := methodArgs(t, "pool.snapshottask.run")
	if len(run) != 1 || run[0] != nil {
		t.Errorf("pool.snapshottask.run args = %v, want (id)", run)
	}
}

// TestMoveBodiesMatchSchema checks the rename and copy bodies against
// the 25.10 schema, and that the copy sends every required field.
func TestMoveBodiesMatchSchema(t *testing.T) {
	rename := methodArgs(t, "pool.dataset.rename")
	if len(rename) != 2 {
		t.Fatalf("pool.dataset.rename args = %v", rename)
	}
	ok := allowed(rename[1])
	for key := range renameBody("x") {
		if !ok[key] {
			t.Errorf("pool.dataset.rename does not accept %q", key)
		}
	}
	run := methodArgs(t, "replication.run_onetime")
	ok = allowed(run[0])
	body := replicateBody("a/b", "c/b")
	for key := range body {
		if !ok[key] {
			t.Errorf("replication.run_onetime does not accept %q", key)
		}
	}
	for _, need := range []string{"direction", "transport", "source_datasets", "target_dataset", "recursive", "retention_policy"} {
		if _, sent := body[need]; !sent {
			t.Errorf("the copy body leaves out required field %q", need)
		}
	}
	if body["readonly"] != "IGNORE" {
		t.Error("the copy must send readonly IGNORE, or the moved disk is read-only")
	}
}
