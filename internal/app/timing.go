package app

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no zone database of its own

	"github.com/teambition/rrule-go"
)

// Timing says when a schedule runs. Only the fields of its kind are set.
type Timing struct {
	Kind         string `json:"kind"` // after, at, every, daily, weekly, cron, rrule
	AfterSeconds int64  `json:"afterSeconds,omitempty"`
	EverySeconds int64  `json:"everySeconds,omitempty"`
	Time         string `json:"time,omitempty"`
	TimeZone     string `json:"timeZone,omitempty"`
	Weekdays     []int  `json:"weekdays,omitempty"` // 1 Monday to 7 Sunday
	Expression   string `json:"expression,omitempty"`
	RRule        string `json:"rrule,omitempty"` // DTSTART and RRULE lines
}

// timingInput is what the Automation tasks page sends.
type timingInput struct {
	Kind         string  `json:"kind"`
	AfterSeconds float64 `json:"after_seconds"`
	EverySeconds float64 `json:"every_seconds"`
	At           any     `json:"at"`
	RRule        string  `json:"rrule"`
	Daily        *clock  `json:"daily"`
	Weekly       *clock  `json:"weekly"`
	Cron         *clock  `json:"cron"`
}

type clock struct {
	Time       string `json:"time"`
	TimeZone   string `json:"time_zone"`
	Weekdays   []int  `json:"weekdays"`
	Expression string `json:"expression"`
}

const year = 365 * 24 * 3600

func zone(name string) (*time.Location, error) {
	if name == "" {
		return time.Local, nil
	}
	return time.LoadLocation(name)
}

func clockOf(s string) (h, m, sec int, err error) {
	for _, layout := range []string{"15:04", "15:04:05", "15:04:05.000"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Hour(), t.Minute(), t.Second(), nil
		}
	}
	return 0, 0, 0, errors.New("the time must look like 09:30")
}

// parseTiming validates the input and returns the first run after from.
func parseTiming(in timingInput, from time.Time) (Timing, time.Time, error) {
	t := Timing{Kind: in.Kind}
	fail := func(msg string) (Timing, time.Time, error) { return t, time.Time{}, errors.New(msg) }
	var c *clock
	switch in.Kind {
	case "after":
		if in.AfterSeconds < 1 || in.AfterSeconds > year {
			return fail("the delay must be between 1 second and a year")
		}
		t.AfterSeconds = int64(in.AfterSeconds)
		return t, from.Add(time.Duration(t.AfterSeconds) * time.Second), nil
	case "every":
		if in.EverySeconds < 60 || in.EverySeconds > year {
			return fail("the interval must be at least a minute")
		}
		t.EverySeconds = int64(in.EverySeconds)
		return t, from.Add(time.Duration(t.EverySeconds) * time.Second), nil
	case "at":
		var when time.Time
		switch v := in.At.(type) {
		case string:
			parsed, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return fail("the date must be RFC 3339")
			}
			when = parsed
		case map[string]any:
			date, _ := v["date"].(string)
			at, _ := v["time"].(string)
			name, _ := v["time_zone"].(string)
			loc, err := zone(name)
			if err != nil {
				return fail("unknown time zone " + name)
			}
			h, m, sec, err := clockOf(at)
			if err != nil {
				return t, when, err
			}
			day, err := time.ParseInLocation("2006-01-02", date, loc)
			if err != nil {
				return fail("the date must look like 2027-01-31")
			}
			when = time.Date(day.Year(), day.Month(), day.Day(), h, m, sec, 0, loc)
		default:
			return fail("a date is required")
		}
		if !when.After(from) {
			return fail("that time is in the past")
		}
		return t, when, nil
	case "rrule":
		t.RRule = in.RRule
		next, err := nextRun(t, from)
		if err != nil {
			return t, next, err
		}
		if second, err := nextRun(t, next); err == nil && second.Sub(next) < time.Minute {
			return fail("run at most once a minute")
		}
		return t, next, nil
	case "daily":
		c = in.Daily
	case "weekly":
		c = in.Weekly
	case "cron":
		c = in.Cron
	default:
		return fail("this kind of schedule is not supported")
	}
	if c == nil {
		return fail("the schedule is incomplete")
	}
	t.TimeZone, t.Time, t.Expression = c.TimeZone, c.Time, c.Expression
	if in.Kind == "weekly" {
		t.Weekdays = slices.Clone(c.Weekdays)
		slices.Sort(t.Weekdays)
		t.Weekdays = slices.Compact(t.Weekdays)
		if len(t.Weekdays) == 0 || t.Weekdays[0] < 1 || t.Weekdays[len(t.Weekdays)-1] > 7 {
			return fail("choose days from 1 (Monday) to 7 (Sunday)")
		}
	}
	next, err := nextRun(t, from)
	return t, next, err
}

// nextRun returns the next time of a repeating schedule after from.
func nextRun(t Timing, from time.Time) (time.Time, error) {
	if t.Kind == "every" {
		return from.Add(time.Duration(t.EverySeconds) * time.Second), nil
	}
	if t.Kind == "rrule" {
		if len(t.RRule) > 2000 || !strings.Contains(t.RRule, "DTSTART") {
			return time.Time{}, errors.New("the rule needs a DTSTART line and an RRULE line")
		}
		if strings.Contains(t.RRule, "FREQ=SECONDLY") {
			return time.Time{}, errors.New("run at most once a minute")
		}
		set, err := rrule.StrToRRuleSet(t.RRule)
		if err != nil {
			return time.Time{}, errors.New("unreadable rule: " + err.Error())
		}
		next := set.After(from, false)
		if next.IsZero() {
			return next, errors.New("the schedule never runs")
		}
		return next, nil
	}
	loc, err := zone(t.TimeZone)
	if err != nil {
		return time.Time{}, errors.New("unknown time zone " + t.TimeZone)
	}
	local := from.In(loc)
	if t.Kind == "cron" {
		return nextCron(t.Expression, local)
	}
	h, m, sec, err := clockOf(t.Time)
	if err != nil {
		return time.Time{}, err
	}
	for i := range 9 {
		day := time.Date(local.Year(), local.Month(), local.Day()+i, h, m, sec, 0, loc)
		iso := (int(day.Weekday())+6)%7 + 1
		if day.After(from) && (t.Kind == "daily" || slices.Contains(t.Weekdays, iso)) {
			return day, nil
		}
	}
	return time.Time{}, errors.New("the schedule never runs")
}

func cronField(s string, lo, hi int) (set uint64, err error) {
	bad := errors.New("unreadable cron field " + s)
	for _, part := range strings.Split(s, ",") {
		rng, stepText, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			if step, err = strconv.Atoi(stepText); err != nil || step < 1 {
				return 0, bad
			}
		}
		from, to := lo, hi
		if rng != "*" {
			a, b, isRange := strings.Cut(rng, "-")
			if from, err = strconv.Atoi(a); err != nil {
				return 0, bad
			}
			switch {
			case isRange:
				if to, err = strconv.Atoi(b); err != nil {
					return 0, bad
				}
			case !stepped:
				to = from
			}
		}
		if from < lo || to > hi || from > to {
			return 0, bad
		}
		for v := from; v <= to; v += step {
			set |= 1 << v
		}
	}
	return set, nil
}

// nextCron handles the usual five fields: minute hour day month weekday.
func nextCron(expr string, from time.Time) (time.Time, error) {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return time.Time{}, errors.New("a cron expression has five fields")
	}
	var sets [5]uint64
	for i, limit := range [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}} {
		set, err := cronField(f[i], limit[0], limit[1])
		if err != nil {
			return time.Time{}, err
		}
		sets[i] = set
	}
	if sets[4]&(1<<7) != 0 {
		sets[4] |= 1 // 7 is Sunday too
	}
	has := func(i, v int) bool { return sets[i]&(1<<v) != 0 }
	loc := from.Location()
	for d := range 5 * 366 {
		day := time.Date(from.Year(), from.Month(), from.Day()+d, 12, 0, 0, 0, loc)
		dom, dow := has(2, day.Day()), has(4, int(day.Weekday()))
		// With both day fields restricted, either one is enough.
		match := dom && dow
		if !strings.HasPrefix(f[2], "*") && !strings.HasPrefix(f[4], "*") {
			match = dom || dow
		}
		if !match || !has(3, int(day.Month())) {
			continue
		}
		for h := range 24 {
			for m := range 60 {
				if !has(1, h) || !has(0, m) {
					continue
				}
				if at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc); at.After(from) {
					return at, nil
				}
			}
		}
	}
	return time.Time{}, errors.New("the schedule never runs")
}
