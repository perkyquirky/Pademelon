package schedule

import (
	"fmt"
	"strconv"
	"strings"
)

var dayWords = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}

// Describe gives a short English text for a schedule, for example
// "every day at 03:00" or "every hour at :15, 09:00 to 17:00". A
// schedule that has no short text gives its cron fields.
func Describe(s Schedule) string {
	minute, hour := norm(s.Minute), norm(s.Hour)
	dom, month, dow := norm(s.Dom), norm(s.Month), norm(s.Dow)
	m, mOK := single(minute, 59)
	h, hOK := single(hour, 23)

	var text string
	switch {
	case dom == "*" && month == "*" && dow == "*" && hour == "*" && mOK:
		text = fmt.Sprintf("every hour at :%02d", m)
	case dom == "*" && month == "*" && dow == "*" && mOK && hOK:
		text = fmt.Sprintf("every day at %02d:%02d", h, m)
	case dom == "*" && month == "*" && mOK && hOK && dayName(dow) != "":
		text = fmt.Sprintf("every %s at %02d:%02d", dayName(dow), h, m)
	case dom == "*" && month == "*" && mOK && hOK && dayList(dow) != "":
		text = fmt.Sprintf("every %s at %02d:%02d", dayList(dow), h, m)
	case month == "*" && dow == "*" && mOK && hOK && isNumber(dom):
		text = fmt.Sprintf("on day %s of every month at %02d:%02d", dom, h, m)
	case dom == "*" && month == "*" && dow == "*" && hour == "*" && strings.HasPrefix(minute, "*/"):
		text = "every " + strings.TrimPrefix(minute, "*/") + " minutes"
	default:
		text = strings.Join([]string{minute, hour, dom, month, dow}, " ")
	}
	begin, end := strings.TrimSpace(s.Begin), strings.TrimSpace(s.End)
	if (begin != "" && begin != "00:00") || (end != "" && end != "23:59") {
		if begin == "" {
			begin = "00:00"
		}
		if end == "" {
			end = "23:59"
		}
		text += ", " + begin + " to " + end
	}
	return text
}

// DescribeLifetime gives "2 weeks" for 2 and WEEK.
func DescribeLifetime(value int, unit string) string {
	word := strings.ToLower(unit)
	if word == "" {
		return strconv.Itoa(value)
	}
	if value != 1 {
		word += "s"
	}
	return fmt.Sprintf("%d %s", value, word)
}

func norm(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "*"
	}
	return s
}

func single(s string, hi int) (int, bool) {
	v, err := strconv.Atoi(s)
	return v, err == nil && v >= 0 && v <= hi
}

func isNumber(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

// dayList gives a day-of-week field with more than one day in words:
// "weekday" for Monday to Friday, else "Monday and Friday". It gives ""
// for a field that it cannot read, or for one day or all days.
func dayList(dow string) string {
	f, err := parseField(dow, 0, 7, dayNames)
	if err != nil {
		return ""
	}
	if f[7] {
		f[0] = true
	}
	var days []string
	for d := 0; d <= 6; d++ {
		if f[d] {
			days = append(days, dayWords[d])
		}
	}
	switch {
	case len(days) < 2 || len(days) == 7:
		return ""
	case len(days) == 5 && !f[0] && !f[6]:
		return "weekday"
	case len(days) == 2:
		return days[0] + " and " + days[1]
	}
	return strings.Join(days[:len(days)-1], ", ") + " and " + days[len(days)-1]
}

func dayName(dow string) string {
	if v, ok := dayNames[dow]; ok {
		return dayWords[v]
	}
	if v, err := strconv.Atoi(dow); err == nil && v >= 0 && v <= 7 {
		return dayWords[v]
	}
	return ""
}
