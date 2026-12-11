package web

import (
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"pademelon/internal/actions"
)

// pageFieldTable returns the key and id pairs of one CREATE_*_FIELDS
// table in the page.
func pageFieldTable(t *testing.T, name string) map[string]string {
	t.Helper()
	block := regexp.MustCompile(`(?s)const ` + name + ` = \[(.*?)\n\];`).FindSubmatch(indexHTML)
	if block == nil {
		t.Fatalf("%s not found in index.html; did the markup change shape?", name)
	}
	rows := regexp.MustCompile(`\{ key: "(\w+)", id: "([\w-]+)", kind: "[\w-]+" \}`).FindAllStringSubmatch(string(block[1]), -1)
	if len(rows) == 0 {
		t.Fatalf("%s has no rows; did the markup change shape?", name)
	}
	table := map[string]string{}
	for _, row := range rows {
		if _, dup := table[row[1]]; dup {
			t.Errorf("%s lists key %q twice", name, row[1])
		}
		table[row[1]] = row[2]
	}
	return table
}

// jsonTags lists the JSON keys of a struct, leaving out the ones in skip.
func jsonTags(v any, skip ...string) []string {
	var tags []string
	typ := reflect.TypeOf(v)
	for i := 0; i < typ.NumField(); i++ {
		tag := strings.Split(typ.Field(i).Tag.Get("json"), ",")[0]
		if tag == "" || tag == "-" || contains(skip, tag) {
			continue
		}
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	return tags
}

func contains(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// TestPageCreateFieldsMatchServer checks the create form against the Go
// option structs. A field that the server accepts but that the page never
// sends is a feature that silently does nothing. The server silently
// drops a page key that it does not know. This test finds both.
func TestPageCreateFieldsMatchServer(t *testing.T) {
	cases := []struct {
		table string
		want  []string
	}{
		// name, the three sub-objects and the clone id are not plain rows:
		// the page builds them in the submit handler.
		{"CREATE_VM_FIELDS", jsonTags(actions.CreateVMOpts{}, "name", "disk", "iso", "nic", "display", "cloneOf", "cloneDisks")},
		// image is an object, like iso: the submit handler builds it.
		{"CREATE_DISK_FIELDS", jsonTags(actions.CreateDisk{}, "image")},
		{"CREATE_NIC_FIELDS", jsonTags(actions.CreateNIC{})},
		{"CREATE_DISPLAY_FIELDS", jsonTags(actions.CreateDisplay{})},
	}
	page := string(indexHTML)
	for _, tc := range cases {
		table := pageFieldTable(t, tc.table)
		var got []string
		for key, id := range table {
			got = append(got, key)
			if !strings.Contains(page, `id="`+id+`"`) {
				t.Errorf("%s row %q names element id %q, which the markup lacks", tc.table, key, id)
			}
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s keys = %v, want the server's %v", tc.table, got, tc.want)
		}
	}
}

// TestPageDisplayResolutionsMatchServer keeps the resolution picker in
// step with the list the server validates against.
func TestPageDisplayResolutionsMatchServer(t *testing.T) {
	block := regexp.MustCompile(`(?s)<select id="create-display-resolution".*?</select>`).Find(indexHTML)
	if block == nil {
		t.Fatal("create-display-resolution not found in index.html; did the markup change shape?")
	}
	var page []string
	for _, m := range regexp.MustCompile(`<option value="(\d+x\d+)"`).FindAllSubmatch(block, -1) {
		page = append(page, string(m[1]))
	}
	want := append([]string(nil), actions.DisplayResolutions...)
	sort.Strings(page)
	sort.Strings(want)
	if !reflect.DeepEqual(page, want) {
		t.Errorf("page resolutions = %v, want the server's %v", page, want)
	}
}

// TestPageEditFieldsMatchServer checks the save body of the edit form to
// UpdateVMOpts, as TestPageCreateFieldsMatchServer does for create.
func TestPageEditFieldsMatchServer(t *testing.T) {
	block := regexp.MustCompile(`(?s)if \(e\.target\.id === "edit-save"\) \{.*?const opts = \{(.*?)\n    \};`).FindSubmatch(indexHTML)
	if block == nil {
		t.Fatal("the edit-save body was not found in index.html; did the markup change shape?")
	}
	var got []string
	for _, row := range regexp.MustCompile(`(?m)^\s+(\w+):`).FindAllSubmatch(block[1], -1) {
		got = append(got, string(row[1]))
	}
	sort.Strings(got)
	want := jsonTags(actions.UpdateVMOpts{}, "domain", "id")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("edit-save sends %v, UpdateVMOpts takes %v", got, want)
	}
}

// TestPageAddDeviceFieldsMatchServer checks that the add form sends
// every field of the four device shapes. A field the server accepts
// but the form never sends is a setting the user cannot reach.
func TestPageAddDeviceFieldsMatchServer(t *testing.T) {
	block := regexp.MustCompile(`(?s)function addDeviceBody\(type\) \{(.*?)\n\}`).FindSubmatch(indexHTML)
	if block == nil {
		t.Fatal("addDeviceBody was not found in index.html; did the markup change shape?")
	}
	body := string(block[1])
	for _, shape := range []any{actions.CreateISO{}, actions.CreateDisk{}, actions.CreateNIC{}, actions.CreateDisplay{}} {
		for _, tag := range jsonTags(shape) {
			if !regexp.MustCompile(`\b` + tag + `[:,]|\.` + tag + ` =`).MatchString(body) {
				t.Errorf("addDeviceBody never sends %T field %q", shape, tag)
			}
		}
	}
}
