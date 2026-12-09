// Package schedule reads the schedule of a TrueNAS periodic snapshot
// task and the names of the snapshots it makes. TrueNAS stores the
// schedule as cron fields plus a begin and end time. Pademelon runs the
// tasks that freeze a guest, so it must decide "is this task due now"
// the same way TrueNAS does.
package schedule

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is the schedule object of a TrueNAS periodic snapshot task.
// Begin and End limit the runs to a window of the day, "HH:MM", both
// included. Empty Begin and End mean the whole day.
type Schedule struct {
	Minute string `json:"minute"`
	Hour   string `json:"hour"`
	Dom    string `json:"dom"`
	Month  string `json:"month"`
	Dow    string `json:"dow"`
	Begin  string `json:"begin"`
	End    string `json:"end"`
}

// Matcher is a parsed Schedule. Use Parse to make one.
type Matcher struct {
	minute, hour, dom, month, dow field
	domAny, dowAny                bool
	begin, end                    int // minutes after midnight
}

// field is the set of the values a cron field allows.
type field map[int]bool

var monthNames = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var dayNames = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

// Parse checks a Schedule and returns its Matcher. An empty field means
// "*", as in TrueNAS.
func Parse(s Schedule) (*Matcher, error) {
	m := &Matcher{}
	var err error
	if m.minute, err = parseField(s.Minute, 0, 59, nil); err != nil {
		return nil, fmt.Errorf("minute: %w", err)
	}
	if m.hour, err = parseField(s.Hour, 0, 23, nil); err != nil {
		return nil, fmt.Errorf("hour: %w", err)
	}
	if m.dom, err = parseField(s.Dom, 1, 31, nil); err != nil {
		return nil, fmt.Errorf("day of month: %w", err)
	}
	if m.month, err = parseField(s.Month, 1, 12, monthNames); err != nil {
		return nil, fmt.Errorf("month: %w", err)
	}
	// Day of week allows 7 for Sunday, as cron does.
	if m.dow, err = parseField(s.Dow, 0, 7, dayNames); err != nil {
		return nil, fmt.Errorf("day of week: %w", err)
	}
	if m.dow[7] {
		m.dow[0] = true
	}
	m.domAny = isAny(s.Dom)
	m.dowAny = isAny(s.Dow)
	if m.begin, err = parseClock(s.Begin, 0); err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	if m.end, err = parseClock(s.End, 23*60+59); err != nil {
		return nil, fmt.Errorf("end: %w", err)
	}
	return m, nil
}

// Due tells if the task runs in the minute that holds t. It ignores the
// seconds. As in cron, if the day of month and the day of week both have
// limits, a match on one of them is sufficient.
func (m *Matcher) Due(t time.Time) bool {
	if !m.minute[t.Minute()] || !m.hour[t.Hour()] || !m.month[int(t.Month())] {
		return false
	}
	var day bool
	switch {
	case m.domAny && m.dowAny:
		day = true
	case m.domAny:
		day = m.dow[int(t.Weekday())]
	case m.dowAny:
		day = m.dom[t.Day()]
	default:
		day = m.dom[t.Day()] || m.dow[int(t.Weekday())]
	}
	if !day {
		return false
	}
	now := t.Hour()*60 + t.Minute()
	if m.begin <= m.end {
		return now >= m.begin && now <= m.end
	}
	// A window that crosses midnight, for example 22:00 to 02:00.
	return now >= m.begin || now <= m.end
}

func isAny(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || s == "*"
}

// parseField reads one cron field: "*", "*/n", "a", "a-b", "a-b/n" and
// comma lists of these. names maps words (jan, mon) to numbers.
func parseField(s string, lo, hi int, names map[string]int) (field, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		s = "*"
	}
	out := field{}
	for _, part := range strings.Split(s, ",") {
		step := 1
		if base, st, ok := strings.Cut(part, "/"); ok {
			n, err := strconv.Atoi(st)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("step %q is not a whole number above 0", st)
			}
			part, step = base, n
		}
		from, to := lo, hi
		switch {
		case part == "*":
		case strings.Contains(part, "-"):
			a, b, _ := strings.Cut(part, "-")
			var err error
			if from, err = value(a, names); err != nil {
				return nil, err
			}
			if to, err = value(b, names); err != nil {
				return nil, err
			}
		default:
			v, err := value(part, names)
			if err != nil {
				return nil, err
			}
			from, to = v, v
			if step > 1 { // "5/15" means from 5 to the end, every 15
				to = hi
			}
		}
		if from < lo || to > hi || from > to {
			return nil, fmt.Errorf("%q is not inside %d to %d", part, lo, hi)
		}
		for v := from; v <= to; v += step {
			out[v] = true
		}
	}
	return out, nil
}

func value(s string, names map[string]int) (int, error) {
	if v, ok := names[s]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number or a known name", s)
	}
	return v, nil
}

// parseClock reads "HH:MM" as minutes after midnight. Empty gives def.
func parseClock(s string, def int) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return def, nil
	}
	h, m, ok := strings.Cut(s, ":")
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if !ok || err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("%q is not a time of day like 08:30", s)
	}
	return hh*60 + mm, nil
}

// ParseCron reads a 5-field cron line, "minute hour day-of-month month
// day-of-week", for example "0 3 * * 0". It returns the Schedule for the
// whole day, and checks it with Parse.
func ParseCron(line string) (Schedule, error) {
	f := strings.Fields(line)
	if len(f) != 5 {
		return Schedule{}, fmt.Errorf("a cron line needs 5 fields (minute hour day month weekday), got %d", len(f))
	}
	s := Schedule{Minute: f[0], Hour: f[1], Dom: f[2], Month: f[3], Dow: f[4]}
	if _, err := Parse(s); err != nil {
		return Schedule{}, err
	}
	return s, nil
}
