package schedule

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// A naming schema is the snapshot name pattern of a TrueNAS periodic
// snapshot task, for example "auto-%Y-%m-%d_%H-%M". TrueNAS uses strftime
// codes. Pademelon supports the codes that make a time: %Y %m %d %H %M
// %S, and %% for a percent sign. Other codes are refused, because
// Pademelon could not read the time back for pruning.

var codes = map[byte]struct {
	layout string // the Go time layout
	re     string
}{
	'Y': {"2006", `\d{4}`},
	'm': {"01", `\d{2}`},
	'd': {"02", `\d{2}`},
	'H': {"15", `\d{2}`},
	'M': {"04", `\d{2}`},
	'S': {"05", `\d{2}`},
}

// Naming is a checked naming schema.
type Naming struct {
	schema string
	layout string         // the schema as a Go time layout
	re     *regexp.Regexp // matches a full snapshot name made by the schema
}

// ParseNaming checks a schema. It must hold %Y, %m, %d, %H and %M, so
// that two runs in different minutes never make the same name.
func ParseNaming(schema string) (*Naming, error) {
	var layout, re strings.Builder
	seen := map[byte]bool{}
	for i := 0; i < len(schema); i++ {
		c := schema[i]
		if c != '%' {
			lit := string(c)
			// A literal that Go reads as a layout element would corrupt
			// the layout, so refuse digits and the layout words.
			if strings.ContainsAny(lit, "0123456789") {
				return nil, fmt.Errorf("naming schema %q: digits outside a %% code are not supported", schema)
			}
			layout.WriteString(lit)
			re.WriteString(regexp.QuoteMeta(lit))
			continue
		}
		if i+1 >= len(schema) {
			return nil, fmt.Errorf("naming schema %q ends with a lone %%", schema)
		}
		i++
		if schema[i] == '%' {
			layout.WriteString("%")
			re.WriteString("%")
			continue
		}
		code, ok := codes[schema[i]]
		if !ok {
			return nil, fmt.Errorf("naming schema %q: %%%c is not supported (use %%Y %%m %%d %%H %%M %%S)", schema, schema[i])
		}
		seen[schema[i]] = true
		layout.WriteString(code.layout)
		re.WriteString(code.re)
	}
	for _, need := range []byte("YmdHM") {
		if !seen[need] {
			return nil, fmt.Errorf("naming schema %q needs %%%c", schema, need)
		}
	}
	if strings.ContainsAny(schema, "/@ ") {
		return nil, fmt.Errorf("naming schema %q holds a character a snapshot name cannot have", schema)
	}
	for _, word := range []string{"Jan", "Mon", "MST", "PM", "pm"} {
		if strings.Contains(layout.String(), word) {
			return nil, fmt.Errorf("naming schema %q holds %q, which Pademelon cannot use as a literal", schema, word)
		}
	}
	return &Naming{schema: schema, layout: layout.String(), re: regexp.MustCompile("^" + re.String() + "$")}, nil
}

// Name makes the snapshot name for time t.
func (n *Naming) Name(t time.Time) string {
	return t.Format(n.layout)
}

// Time reads the time back from a snapshot name. ok is false when the
// name was not made by this schema; such a snapshot must never be pruned
// by this task.
func (n *Naming) Time(name string, loc *time.Location) (time.Time, bool) {
	if !n.re.MatchString(name) {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(n.layout, name, loc)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}
