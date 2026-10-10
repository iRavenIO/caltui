package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Dates and times as they are said: "tomorrow 10:00", "fri 14:30",
// "2026-10-12 9am", "oct 12", "next monday", "in 2 hours", "noon".

// parseWhen reads a moment. hasTime is false when only a day was given
// (the result is then that day's midnight).
func parseWhen(s string, now time.Time) (t time.Time, hasTime bool, err error) {
	t, _, hasTime, err = parseWhenParts(s, now)
	return t, hasTime, err
}

// parseWhenParts is parseWhen, also saying whether a day was named (a
// time alone, "10:00", names none).
func parseWhenParts(s string, now time.Time) (t time.Time, hasDay, hasTime bool, err error) {
	loc := now.Location()
	in := strings.ToLower(strings.Join(strings.Fields(s), " "))
	if in == "" {
		return time.Time{}, false, false, fmt.Errorf("no date given")
	}
	if in == "now" {
		return now, true, true, nil
	}
	if rest, ok := strings.CutPrefix(in, "in "); ok {
		d, err := parseDuration(rest)
		if err != nil {
			return time.Time{}, false, false, fmt.Errorf("%q: %v", s, err)
		}
		if d%(24*time.Hour) == 0 && d > 0 {
			return now.AddDate(0, 0, int(d/(24*time.Hour))), true, true, nil
		}
		return now.Add(d), true, true, nil
	}
	// ISO forms, as scripts write them.
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true, true, nil
		}
	}

	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	var gotDay, gotTime bool
	hour, minute := 0, 0
	words := strings.Fields(in)
	for i := 0; i < len(words); i++ {
		w := strings.TrimSuffix(words[i], ",")
		next := ""
		if i+1 < len(words) {
			next = strings.TrimSuffix(words[i+1], ",")
		}
		switch {
		case w == "at" || w == "on":
			continue
		case w == "today":
			gotDay = true
		case w == "tomorrow" || w == "tmrw":
			day, gotDay = day.AddDate(0, 0, 1), true
		case w == "yesterday":
			day, gotDay = day.AddDate(0, 0, -1), true
		case w == "next" && weekdayOf(next) >= 0:
			day, gotDay = nextWeekday(day, time.Weekday(weekdayOf(next)), true), true
			i++
		case weekdayOf(w) >= 0:
			day, gotDay = nextWeekday(day, time.Weekday(weekdayOf(w)), false), true
		case isDate(w):
			d, err := time.ParseInLocation("2006-01-02", w, loc)
			if err != nil {
				return time.Time{}, false, false, fmt.Errorf("%q is not a date", w)
			}
			day, gotDay = d, true
		case monthOf(w) > 0 && isNumber(next):
			d, err := monthDay(monthOf(w), next, words, i+2, now)
			if err != nil {
				return time.Time{}, false, false, err
			}
			day, gotDay = d, true
			i++
			if i+1 < len(words) && isYear(words[i+1]) {
				i++
			}
		case isNumber(w) && monthOf(next) > 0:
			d, err := monthDay(monthOf(next), w, words, i+2, now)
			if err != nil {
				return time.Time{}, false, false, err
			}
			day, gotDay = d, true
			i++
			if i+1 < len(words) && isYear(words[i+1]) {
				i++
			}
		default:
			// A time, maybe written as two words ("9 am").
			word := w
			if next == "am" || next == "pm" {
				word += next
				i++
			}
			h, m, ok := clockTime(word)
			if !ok {
				return time.Time{}, false, false, fmt.Errorf("%q: did not understand %q", s, w)
			}
			hour, minute, gotTime = h, m, true
		}
	}
	if !gotDay && !gotTime {
		return time.Time{}, false, false, fmt.Errorf("%q is not a date or time", s)
	}
	t = time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, loc)
	if gotTime && !gotDay && t.Before(now.Add(-time.Minute)) {
		// "9am" said at noon means tomorrow.
		t = t.AddDate(0, 0, 1)
	}
	return t, gotDay, gotTime, nil
}

var (
	clockRe = regexp.MustCompile(`^(\d{1,2})(?:[:.](\d{2}))?(am|pm|a|p)?$`)
	dateRe  = regexp.MustCompile(`^\d{4}-\d{1,2}-\d{1,2}$`)
)

func clockTime(w string) (h, m int, ok bool) {
	switch w {
	case "noon", "midday":
		return 12, 0, true
	case "midnight":
		return 0, 0, true
	}
	g := clockRe.FindStringSubmatch(w)
	if g == nil {
		return 0, 0, false
	}
	h, _ = strconv.Atoi(g[1])
	if g[2] != "" {
		m, _ = strconv.Atoi(g[2])
	} else if g[3] == "" {
		return 0, 0, false // a bare number is not a time
	}
	switch g[3] {
	case "am", "a":
		if h < 1 || h > 12 {
			return 0, 0, false
		}
		if h == 12 {
			h = 0
		}
	case "pm", "p":
		if h < 1 || h > 12 {
			return 0, 0, false
		}
		if h != 12 {
			h += 12
		}
	}
	if h > 23 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func isDate(w string) bool { return dateRe.MatchString(w) }
func isNumber(w string) bool {
	_, err := strconv.Atoi(strings.TrimRight(w, "stndrh"))
	return err == nil && w != ""
}
func isYear(w string) bool { n, err := strconv.Atoi(w); return err == nil && n >= 1970 && n <= 2200 }

// monthDay is the day of a month; without a year, the next one to come.
func monthDay(month int, dayWord string, words []string, yearAt int, now time.Time) (time.Time, error) {
	d, _ := strconv.Atoi(strings.TrimRight(dayWord, "stndrh"))
	year := now.Year()
	explicit := yearAt < len(words) && isYear(words[yearAt])
	if explicit {
		year, _ = strconv.Atoi(words[yearAt])
	}
	t := time.Date(year, time.Month(month), d, 0, 0, 0, 0, now.Location())
	if t.Month() != time.Month(month) || d < 1 {
		return time.Time{}, fmt.Errorf("%s %d is not a day", time.Month(month), d)
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if !explicit && t.Before(today) {
		t = t.AddDate(1, 0, 0)
	}
	return t, nil
}

func weekdayOf(w string) int {
	for i, names := range [][]string{
		{"sun", "sunday"}, {"mon", "monday"}, {"tue", "tues", "tuesday"}, {"wed", "wednesday"},
		{"thu", "thur", "thurs", "thursday"}, {"fri", "friday"}, {"sat", "saturday"}} {
		for _, n := range names {
			if w == n {
				return i
			}
		}
	}
	return -1
}

func monthOf(w string) int {
	w = strings.TrimSuffix(w, ".")
	for i, m := range []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"} {
		if w == m || (len(w) > 3 && strings.HasPrefix(time.Month(i+1).String(), strings.ToUpper(w[:1])+w[1:])) || (w == "sept" && m == "sep") {
			return i + 1
		}
	}
	return 0
}

// nextWeekday is the coming day with that weekday: today counts, unless
// after "next", which always means a later one.
func nextWeekday(day time.Time, wd time.Weekday, strictlyLater bool) time.Time {
	n := (int(wd) - int(day.Weekday()) + 7) % 7
	if n == 0 && strictlyLater {
		n = 7
	}
	return day.AddDate(0, 0, n)
}

var durRe = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*([a-z]+)`)

// parseDuration reads "1h", "90m", "1h30m", "2 hours", "30 min", "1 day",
// "1.5h".
func parseDuration(s string) (time.Duration, error) {
	in := strings.ToLower(strings.TrimSpace(s))
	if in == "" {
		return 0, fmt.Errorf("no length given")
	}
	if d, err := time.ParseDuration(in); err == nil {
		return d, nil
	}
	in = strings.ReplaceAll(strings.ReplaceAll(in, " and ", " "), ",", " ")
	matches := durRe.FindAllStringSubmatch(in, -1)
	rest := strings.TrimSpace(durRe.ReplaceAllString(in, ""))
	if len(matches) == 0 || rest != "" {
		return 0, fmt.Errorf("%q is not a length of time like 1h or 30m", s)
	}
	var total time.Duration
	for _, m := range matches {
		n, _ := strconv.ParseFloat(m[1], 64)
		var unit time.Duration
		switch m[2] {
		case "m", "min", "mins", "minute", "minutes":
			unit = time.Minute
		case "h", "hr", "hrs", "hour", "hours":
			unit = time.Hour
		case "d", "day", "days":
			unit = 24 * time.Hour
		case "w", "wk", "week", "weeks":
			unit = 7 * 24 * time.Hour
		default:
			return 0, fmt.Errorf("%q: unknown unit %q", s, m[2])
		}
		total += time.Duration(n * float64(unit))
	}
	return total, nil
}
