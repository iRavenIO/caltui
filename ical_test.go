package main

import (
	"strings"
	"testing"
	"time"
)

var ams, _ = time.LoadLocation("Europe/Amsterdam")

func ics(body string) string {
	return "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" + strings.ReplaceAll(strings.TrimSpace(body), "\n", "\r\n") + "\r\nEND:VCALENDAR\r\n"
}

func occurrences(t *testing.T, data string, from, to time.Time) []Event {
	t.Helper()
	vs, err := parseObject(data, ams)
	if err != nil {
		t.Fatal(err)
	}
	return expand(vs, Object{Href: "/c/x.ics", ETag: `"1"`}, "/c/", from, to)
}

// A weekly standup: one week skipped (EXDATE), one moved (RECURRENCE-ID),
// and across the end of summer time it stays at 09:00 local.
func TestWeeklyWithExceptionsAcrossDST(t *testing.T) {
	data := ics(`
BEGIN:VEVENT
UID:standup
DTSTART;TZID=Europe/Amsterdam:20261005T090000
DTEND;TZID=Europe/Amsterdam:20261005T091500
RRULE:FREQ=WEEKLY;BYDAY=MO
EXDATE;TZID=Europe/Amsterdam:20261012T090000
SUMMARY:Standup
BEGIN:VALARM
ACTION:DISPLAY
TRIGGER:-PT10M
END:VALARM
END:VEVENT
BEGIN:VEVENT
UID:standup
RECURRENCE-ID;TZID=Europe/Amsterdam:20261019T090000
DTSTART;TZID=Europe/Amsterdam:20261019T110000
DTEND;TZID=Europe/Amsterdam:20261019T111500
SUMMARY:Standup (moved)
END:VEVENT`)
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, ams)
	to := time.Date(2026, 11, 3, 0, 0, 0, 0, ams)
	got := occurrences(t, data, from, to)
	want := []string{"10-05 09:00 Standup", "10-19 11:00 Standup (moved)", "10-26 09:00 Standup", "11-02 09:00 Standup"}
	if len(got) != len(want) {
		t.Fatalf("got %d occurrences: %+v", len(got), got)
	}
	for i, e := range got {
		if s := e.Start.In(ams).Format("01-02 15:04") + " " + e.Title; s != want[i] {
			t.Errorf("%d: %s, want %s", i, s, want[i])
		}
		if !e.Repeats || e.End.Sub(e.Start) != 15*time.Minute {
			t.Errorf("%d: repeats %v, length %v", i, e.Repeats, e.End.Sub(e.Start))
		}
	}
	if len(got[0].Alerts) != 1 || got[0].Alerts[0] != 10 {
		t.Errorf("alert: %v", got[0].Alerts)
	}
	if got[0].ID == got[2].ID {
		t.Error("each occurrence needs its own ID")
	}
	// 26 October is after summer time ended: 09:00 local is 08:00 UTC.
	if got[2].Start.UTC().Hour() != 8 || got[0].Start.UTC().Hour() != 7 {
		t.Errorf("summer time: %v and %v", got[0].Start.UTC(), got[2].Start.UTC())
	}
}

// An all-day trip of three days: DTEND is exclusive, and no zone shifts it.
func TestAllDayMultiDay(t *testing.T) {
	data := ics(`
BEGIN:VEVENT
UID:trip
DTSTART;VALUE=DATE:20261012
DTEND;VALUE=DATE:20261015
SUMMARY:Trip to Amsterdam
END:VEVENT`)
	got := occurrences(t, data, time.Date(2026, 10, 14, 0, 0, 0, 0, ams), time.Date(2026, 10, 15, 0, 0, 0, 0, ams))
	if len(got) != 1 || !got[0].AllDay || got[0].Start.Format("2006-01-02") != "2026-10-12" || got[0].End.Format("2006-01-02") != "2026-10-15" {
		t.Fatalf("got %+v", got)
	}
	if got := occurrences(t, data, time.Date(2026, 10, 15, 0, 0, 0, 0, ams), time.Date(2026, 10, 16, 0, 0, 0, 0, ams)); len(got) != 0 {
		t.Fatal("the end date is exclusive")
	}
}

// Outlook writes Windows zone names; an unknown zone falls back to local
// time rather than failing.
func TestTimeZoneNames(t *testing.T) {
	data := ics(`
BEGIN:VEVENT
UID:outlook
DTSTART;TZID=W. Europe Standard Time:20261013T140000
DTEND;TZID=W. Europe Standard Time:20261013T150000
SUMMARY:Call
END:VEVENT
BEGIN:VEVENT
UID:weird
DTSTART;TZID=Somewhere/Unknown:20261013T160000
DURATION:PT30M
SUMMARY:Unknown zone
END:VEVENT
BEGIN:VEVENT
UID:utc
DTSTART:20261013T170000Z
DTEND:20261013T180000Z
SUMMARY:UTC
END:VEVENT`)
	got := occurrences(t, data, time.Date(2026, 10, 13, 0, 0, 0, 0, ams), time.Date(2026, 10, 14, 0, 0, 0, 0, ams))
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	if h := got[0].Start.In(ams).Hour(); h != 14 {
		t.Errorf("Windows zone: %d", h)
	}
	if h := got[1].Start.In(ams).Hour(); h != 16 || got[1].End.Sub(got[1].Start) != 30*time.Minute {
		t.Errorf("unknown zone as local: %v %v", got[1].Start, got[1].End)
	}
	if h := got[2].Start.In(ams).Hour(); h != 19 {
		t.Errorf("UTC: %d", h)
	}
}

// Several dates in one EXDATE, and an event that started before the
// window but runs into it.
func TestExdateListAndOverlap(t *testing.T) {
	data := ics(`
BEGIN:VEVENT
UID:daily
DTSTART;TZID=Europe/Amsterdam:20261010T230000
DTEND;TZID=Europe/Amsterdam:20261011T010000
RRULE:FREQ=DAILY;COUNT=5
EXDATE;TZID=Europe/Amsterdam:20261011T230000,20261012T230000
SUMMARY:Night shift
END:VEVENT`)
	got := occurrences(t, data, time.Date(2026, 10, 11, 0, 0, 0, 0, ams), time.Date(2026, 10, 14, 0, 0, 0, 0, ams))
	// the 10th runs into the 11th; the 11th and 12th are skipped; the 13th
	if len(got) != 2 || got[0].Start.Day() != 10 || got[1].Start.Day() != 13 {
		var s []string
		for _, e := range got {
			s = append(s, e.Start.Format("01-02 15:04"))
		}
		t.Fatalf("got %v", s)
	}
}
