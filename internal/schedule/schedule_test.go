package schedule

import (
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04 Mon", s, time.UTC)
	if err != nil {
		panic(err)
	}
	return t
}

func TestDue(t *testing.T) {
	cases := []struct {
		name string
		s    Schedule
		yes  []string
		no   []string
	}{
		{"hourly (TrueNAS preset)", Schedule{Minute: "0", Hour: "*", Dom: "*", Month: "*", Dow: "*", Begin: "00:00", End: "23:59"},
			[]string{"2026-12-08 00:00 Tue", "2026-12-08 13:00 Tue"},
			[]string{"2026-12-08 13:01 Tue"}},
		{"daily at 03:30", Schedule{Minute: "30", Hour: "3"},
			[]string{"2026-12-08 03:30 Tue"},
			[]string{"2026-12-08 03:31 Tue", "2026-12-08 04:30 Tue"}},
		{"every 15 minutes in a window", Schedule{Minute: "*/15", Begin: "09:00", End: "17:00"},
			[]string{"2026-12-08 09:00 Tue", "2026-12-08 16:45 Tue", "2026-12-08 17:00 Tue"},
			[]string{"2026-12-08 08:45 Tue", "2026-12-08 17:15 Tue", "2026-12-08 09:10 Tue"}},
		{"weekdays by name", Schedule{Minute: "0", Hour: "0", Dow: "mon-fri"},
			[]string{"2026-12-07 00:00 Mon", "2026-12-11 00:00 Fri"},
			[]string{"2026-12-12 00:00 Sat", "2026-12-13 00:00 Sun"}},
		{"Sunday as 7", Schedule{Minute: "0", Hour: "0", Dow: "7"},
			[]string{"2026-12-13 00:00 Sun"},
			[]string{"2026-12-12 00:00 Sat"}},
		{"monthly on the 1st and 15th", Schedule{Minute: "0", Hour: "2", Dom: "1,15"},
			[]string{"2027-01-01 02:00 Fri", "2026-12-15 02:00 Tue"},
			[]string{"2026-12-08 02:00 Tue"}},
		{"dom or dow, as cron does", Schedule{Minute: "0", Hour: "0", Dom: "1", Dow: "sun"},
			[]string{"2027-01-01 00:00 Fri", "2026-12-13 00:00 Sun"},
			[]string{"2026-12-08 00:00 Tue"}},
		{"window across midnight", Schedule{Minute: "0", Begin: "22:00", End: "02:00"},
			[]string{"2026-12-08 23:00 Tue", "2026-12-08 01:00 Tue"},
			[]string{"2026-12-08 12:00 Tue"}},
		{"month names with a step", Schedule{Minute: "0", Hour: "0", Dom: "1", Month: "jan-dec/3"},
			[]string{"2027-01-01 00:00 Fri", "2027-04-01 00:00 Thu"},
			[]string{"2027-02-01 00:00 Mon"}},
	}
	for _, tc := range cases {
		m, err := Parse(tc.s)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, s := range tc.yes {
			if !m.Due(at(s)) {
				t.Errorf("%s: not due at %s, want due", tc.name, s)
			}
		}
		for _, s := range tc.no {
			if m.Due(at(s)) {
				t.Errorf("%s: due at %s, want not due", tc.name, s)
			}
		}
	}
}

func TestParseRefuses(t *testing.T) {
	for _, s := range []Schedule{
		{Minute: "60"},
		{Hour: "24"},
		{Dom: "0"},
		{Month: "13"},
		{Dow: "funday"},
		{Minute: "*/0"},
		{Minute: "5-1"},
		{Begin: "25:00"},
		{End: "noon"},
	} {
		if _, err := Parse(s); err == nil {
			t.Errorf("Parse(%+v) = nil error, want a refusal", s)
		}
	}
}

func TestNamingRoundTrip(t *testing.T) {
	when := time.Date(2026, 12, 8, 3, 30, 0, 0, time.UTC)
	cases := map[string]string{
		"auto-%Y-%m-%d_%H-%M":      "auto-2026-12-08_03-30",
		"pademelon-%Y-%m-%d_%H-%M": "pademelon-2026-12-08_03-30",
		"daily_%Y%m%d.%H%M":        "daily_20261208.0330",
		"hourly-%Y-%m-%d_%H-%M-%S": "hourly-2026-12-08_03-30-00",
	}
	for schema, want := range cases {
		n, err := ParseNaming(schema)
		if err != nil {
			t.Fatalf("%s: %v", schema, err)
		}
		if got := n.Name(when); got != want {
			t.Errorf("%s: Name = %q, want %q", schema, got, want)
		}
		back, ok := n.Time(want, time.UTC)
		if !ok || !back.Equal(when) {
			t.Errorf("%s: Time(%q) = %v %v, want %v", schema, want, back, ok, when)
		}
	}
}

// TestNamingNeverClaimsOtherNames protects pruning: a snapshot that the
// schema did not make must not read as one of its own.
func TestNamingNeverClaimsOtherNames(t *testing.T) {
	n, err := ParseNaming("pademelon-%Y-%m-%d_%H-%M")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"auto-2026-12-08_03-30",
		"pademelon-2026-12-08_03-30-manual",
		"pademelon-alpine-2026-12-08_03-30",
		"xpademelon-2026-12-08_03-30",
		"pademelon-2026-13-08_03-30",
	} {
		if _, ok := n.Time(name, time.UTC); ok {
			t.Errorf("Time(%q) matched, want no match", name)
		}
	}
}

func TestParseNamingRefuses(t *testing.T) {
	for _, schema := range []string{
		"auto-%Y-%m-%d",          // no hour or minute
		"auto-%Y-%m-%d_%H-%M-%j", // unsupported code
		"auto 1-%Y-%m-%d_%H-%M",  // a space and a digit
		"auto/%Y-%m-%d_%H-%M",    // a slash
		"Mon-%Y-%m-%d_%H-%M",     // a Go layout word
		"auto-%Y-%m-%d_%H-%M%",   // a lone percent
	} {
		if _, err := ParseNaming(schema); err == nil {
			t.Errorf("ParseNaming(%q) = nil error, want a refusal", schema)
		}
	}
}

func TestDescribe(t *testing.T) {
	cases := map[string]Schedule{
		"every hour at :00":                             {Minute: "00", Hour: "*", Dom: "*", Month: "*", Dow: "*", Begin: "00:00", End: "23:59"},
		"every day at 03:30":                            {Minute: "30", Hour: "3"},
		"every Sunday at 00:00":                         {Minute: "0", Hour: "0", Dow: "7"},
		"every Monday at 02:00":                         {Minute: "0", Hour: "2", Dow: "mon"},
		"on day 1 of every month at 01:00":              {Minute: "0", Hour: "1", Dom: "1"},
		"every 15 minutes, 09:00 to 17:00":              {Minute: "*/15", Begin: "09:00", End: "17:00"},
		"every weekday at 02:00":                        {Minute: "0", Hour: "2", Dow: "1-5"},
		"every Monday and Friday at 02:00":              {Minute: "0", Hour: "2", Dow: "mon,fri"},
		"every Sunday, Wednesday and Saturday at 04:15": {Minute: "15", Hour: "4", Dow: "7,3,sat"},
	}
	for want, s := range cases {
		if got := Describe(s); got != want {
			t.Errorf("Describe(%+v) = %q, want %q", s, got, want)
		}
	}
	// A field that the describer cannot read gives the cron fields. This
	// case is outside the map: its short key made gofmt 1.26 and 1.27
	// align the map in two different ways.
	odd := Schedule{Minute: "0", Hour: "2", Dow: "x"}
	if got := Describe(odd); got != "0 2 * * x" {
		t.Errorf("Describe(%+v) = %q, want the cron fields", odd, got)
	}
	if got := DescribeLifetime(2, "WEEK"); got != "2 weeks" {
		t.Errorf("DescribeLifetime = %q", got)
	}
	if got := DescribeLifetime(1, "DAY"); got != "1 day" {
		t.Errorf("DescribeLifetime = %q", got)
	}
}

func TestParseCron(t *testing.T) {
	s, err := ParseCron("0 3 * * 0")
	if err != nil {
		t.Fatalf("ParseCron: %v", err)
	}
	if got := Describe(s); got != "every Sunday at 03:00" {
		t.Errorf("Describe = %q", got)
	}
	m, _ := Parse(s)
	sunday := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	if !m.Due(sunday) || m.Due(sunday.Add(24*time.Hour)) {
		t.Error("the schedule must be due on Sunday at 03:00 only")
	}
	for _, bad := range []string{"", "0 3 * *", "61 3 * * 0", "0 3 * * 0 extra"} {
		if _, err := ParseCron(bad); err == nil {
			t.Errorf("ParseCron(%q) accepted a bad line", bad)
		}
	}
}
