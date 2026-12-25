package truenas

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestParseRoles(t *testing.T) {
	cases := []struct {
		name  string
		reply string
		want  []string
		ok    bool
	}{
		{"set", `{"pw_name":"admin","privilege":{"roles":{"$set":["FULL_ADMIN","READONLY_ADMIN"]}}}`, []string{"FULL_ADMIN", "READONLY_ADMIN"}, true},
		{"list", `{"privilege":{"roles":["SNAPSHOT_READ","SNAPSHOT_WRITE"]}}`, []string{"SNAPSHOT_READ", "SNAPSHOT_WRITE"}, true},
		{"empty set", `{"privilege":{"roles":{"$set":[]}}}`, []string{}, true},
		{"no roles", `{"privilege":{}}`, nil, false},
		{"odd shape", `{"privilege":{"roles":"FULL_ADMIN"}}`, nil, false},
	}
	for _, tc := range cases {
		got, err := parseRoles(json.RawMessage(tc.reply))
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok %v", tc.name, err, tc.ok)
			continue
		}
		if tc.ok && !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: roles = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestStatusCarriesRoles checks the login path end to end: the roles
// from auth.me reach Status, and FULL_ADMIN sets FullAdmin.
func TestStatusCarriesRoles(t *testing.T) {
	f := newFake(t, false)
	f.meReply = json.RawMessage(`{"privilege":{"roles":{"$set":["FULL_ADMIN"]}}}`)
	c, cancel := connectFake(t, f)
	defer cancel()
	waitFor(t, c, func(s Status) bool { return s.RolesKnown })
	if st := c.Status(); !st.FullAdmin {
		t.Errorf("status = %+v, want FullAdmin", st)
	}
}

// TestStatusWithoutAuthMe keeps the connection when TrueNAS refuses
// auth.me, and leaves the roles unknown, so Pademelon stays locked.
func TestStatusWithoutAuthMe(t *testing.T) {
	f := newFake(t, false)
	c, cancel := connectFake(t, f)
	defer cancel()
	st := c.Status()
	if !st.Connected || st.RolesKnown || st.FullAdmin {
		t.Errorf("status = %+v, want connected with unknown roles", st)
	}
}
