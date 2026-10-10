package main

import (
	"testing"
	"time"
)

func TestParseWhen(t *testing.T) {
	// Saturday 10 October 2026, 11:20 in Amsterdam.
	now := time.Date(2026, 10, 10, 11, 20, 0, 0, ams)
	at := func(m time.Month, d, h, min int) time.Time { return time.Date(2026, m, d, h, min, 0, 0, ams) }
	for _, c := range []struct {
		in      string
		want    time.Time
		hasTime bool
	}{
		{"tomorrow 10:00", at(10, 11, 10, 0), true},
		{"10am tomorrow", at(10, 11, 10, 0), true},
		{"tomorrow at 9 pm", at(10, 11, 21, 0), true},
		{"fri 14:30", at(10, 16, 14, 30), true},
		{"saturday", at(10, 10, 0, 0), false},
		{"next saturday", at(10, 17, 0, 0), false},
		{"next mon 9am", at(10, 12, 9, 0), true},
		{"2026-10-12 9am", at(10, 12, 9, 0), true},
		{"2026-10-12T09:15", at(10, 12, 9, 15), true},
		{"oct 12", at(10, 12, 0, 0), false},
		{"12 october 13:00", at(10, 12, 13, 0), true},
		{"jan 3", time.Date(2027, 1, 3, 0, 0, 0, 0, ams), false},
		{"jan 3 2026", at(1, 3, 0, 0), false},
		{"in 2 hours", at(10, 10, 13, 20), true},
		{"in 30m", at(10, 10, 11, 50), true},
		{"in 3 days", at(10, 13, 11, 20), true},
		{"noon", at(10, 10, 12, 0), true},
		{"9am", at(10, 11, 9, 0), true}, // already past today
		{"today 18:00", at(10, 10, 18, 0), true},
		{"12am", at(10, 11, 0, 0), true},
		{"12pm", at(10, 10, 12, 0), true},
		{"now", now, true},
	} {
		got, hasTime, err := parseWhen(c.in, now)
		if err != nil || !got.Equal(c.want) || hasTime != c.hasTime {
			t.Errorf("%q: got %v (time %v, err %v), want %v (time %v)", c.in, got, hasTime, err, c.want, c.hasTime)
		}
	}
	for _, bad := range []string{"", "blah", "25:00", "13pm", "feb 30", "tomorrow 7", "2026-13-01"} {
		if got, _, err := parseWhen(bad, now); err == nil {
			t.Errorf("%q should not parse, got %v", bad, got)
		}
	}
}

func TestParseWhenAcrossDST(t *testing.T) {
	// "in 1 day" across the end of summer time is the same clock time.
	now := time.Date(2026, 10, 24, 10, 0, 0, 0, ams)
	got, _, _ := parseWhen("in 1 day", now)
	if want := time.Date(2026, 10, 25, 10, 0, 0, 0, ams); !got.Equal(want) {
		t.Fatalf("in 1 day across DST: %v, want %v", got, want)
	}
}

func TestParseDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"1h": time.Hour, "90m": 90 * time.Minute, "1h30m": 90 * time.Minute, "2 hours": 2 * time.Hour,
		"30 min": 30 * time.Minute, "1 day": 24 * time.Hour, "1.5h": 90 * time.Minute,
		"1 hour and 15 minutes": 75 * time.Minute, "2w": 14 * 24 * time.Hour,
	} {
		if got, err := parseDuration(in); err != nil || got != want {
			t.Errorf("%q: %v %v, want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "soon", "5 parsecs", "1h later"} {
		if _, err := parseDuration(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}
}
