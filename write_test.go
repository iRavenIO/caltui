package main

import (
	"strings"
	"testing"
	"time"
)

func TestNewEventRoundTrip(t *testing.T) {
	start := time.Date(2026, 10, 14, 13, 0, 0, 0, ams)
	uid, data, err := newEventICS(Draft{Title: "Lunch with Ali", Start: start, End: start.Add(time.Hour),
		Location: "Café, Amsterdam", Alert: 15}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, "TZID=Europe/Amsterdam") || !strings.Contains(data, "UID:"+uid) {
		t.Fatalf("data:\n%s", data)
	}
	got := occurrences(t, data, start.Add(-time.Hour), start.Add(2*time.Hour))
	if len(got) != 1 || got[0].Title != "Lunch with Ali" || !got[0].Start.Equal(start) ||
		got[0].Location != "Café, Amsterdam" || len(got[0].Alerts) != 1 || got[0].Alerts[0] != 15 {
		t.Fatalf("read back: %+v", got)
	}
	if _, _, err := newEventICS(Draft{Title: " ", Start: start, End: start.Add(time.Hour)}, time.Now()); err == nil {
		t.Error("an empty title was accepted")
	}
	if _, _, err := newEventICS(Draft{Title: "x", Start: start, End: start}, time.Now()); err == nil {
		t.Error("an event ending as it starts was accepted")
	}
	day := time.Date(2026, 10, 20, 0, 0, 0, 0, ams)
	_, data, _ = newEventICS(Draft{Title: "Holiday", Start: day, End: day.AddDate(0, 0, 2), AllDay: true, Alert: -1}, time.Now())
	if got := occurrences(t, data, day, day.AddDate(0, 0, 3)); len(got) != 1 || !got[0].AllDay {
		t.Fatalf("all-day: %+v\n%s", got, data)
	}
}

// Editing keeps what caltui does not know about (Apple's own properties).
func TestEditKeepsAppleProperties(t *testing.T) {
	data := ics(`
BEGIN:VEVENT
UID:meet
DTSTART;TZID=Europe/Amsterdam:20261013T100000
DTEND;TZID=Europe/Amsterdam:20261013T110000
SUMMARY:Meeting
X-APPLE-TRAVEL-ADVISORY-BEHAVIOR:AUTOMATIC
X-APPLE-STRUCTURED-LOCATION;VALUE=URI;X-TITLE=Office:geo:52.37,4.89
SEQUENCE:2
END:VEVENT`)
	e := occurrences(t, data, time.Date(2026, 10, 13, 0, 0, 0, 0, ams), time.Date(2026, 10, 14, 0, 0, 0, 0, ams))[0]
	out, err := editEventICS(data, e, Draft{Title: "Meeting (moved)", Start: e.Start.Add(time.Hour), End: e.End.Add(time.Hour), Alert: alertKeep, Repeat: repeatKeep})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"X-APPLE-TRAVEL-ADVISORY-BEHAVIOR:AUTOMATIC", "X-APPLE-STRUCTURED-LOCATION", "SEQUENCE:3", "Meeting (moved)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in:\n%s", want, out)
		}
	}
}

// One occurrence of a repeating event: an edit becomes an override, a
// delete becomes an EXDATE; the other occurrences stay as they were.
func TestEditAndDeleteOneOccurrence(t *testing.T) {
	data := ics(`
BEGIN:VEVENT
UID:standup
DTSTART;TZID=Europe/Amsterdam:20261005T090000
DTEND;TZID=Europe/Amsterdam:20261005T091500
RRULE:FREQ=WEEKLY;BYDAY=MO
SUMMARY:Standup
END:VEVENT`)
	from, to := time.Date(2026, 10, 1, 0, 0, 0, 0, ams), time.Date(2026, 10, 27, 0, 0, 0, 0, ams)
	occ := occurrences(t, data, from, to)
	second := occ[1] // 10-12
	edited, err := editEventICS(data, second, Draft{Title: "Standup (late)", Start: second.Start.Add(2 * time.Hour), End: second.End.Add(2 * time.Hour), Alert: alertKeep})
	if err != nil {
		t.Fatal(err)
	}
	after := occurrences(t, edited, from, to)
	if len(after) != 4 || after[1].Title != "Standup (late)" || after[1].Start.In(ams).Hour() != 11 || after[2].Title != "Standup" {
		t.Fatalf("after edit: %+v", after)
	}
	if !strings.Contains(edited, "RECURRENCE-ID") || strings.Count(edited, "RRULE") != 1 {
		t.Fatalf("an override needs a RECURRENCE-ID and no rule of its own:\n%s", edited)
	}
	deleted, err := deleteOccurrenceICS(edited, after[1])
	if err != nil {
		t.Fatal(err)
	}
	left := occurrences(t, deleted, from, to)
	if len(left) != 3 {
		t.Fatalf("after deleting one: %+v", left)
	}
	for _, e := range left {
		if e.Start.Day() == 12 {
			t.Fatal("the deleted occurrence is still there")
		}
	}
}

func TestEditRepeatAndAlertChoices(t *testing.T) {
	start := time.Date(2026, 10, 12, 9, 0, 0, 0, ams)
	_, data, _ := newEventICS(Draft{Title: "Gym", Start: start, End: start.Add(time.Hour), Alert: 10, Repeat: "weekly"}, time.Now())
	data = strings.Replace(data, "FREQ=WEEKLY", "FREQ=WEEKLY;BYDAY=MO,WE", 1)
	master := occurrences(t, data, start, start.AddDate(0, 0, 1))[0]
	master.Recurrence = time.Time{}

	kept, err := editEventICS(data, master, Draft{Title: "Gym!", Start: start, End: start.Add(time.Hour), Alert: alertKeep, Repeat: repeatKeep})
	if err != nil || !strings.Contains(kept, "BYDAY=MO,WE") || !strings.Contains(kept, "TRIGGER") {
		t.Fatalf("keep must leave the rule and the alert:\n%s", kept)
	}
	none, _ := editEventICS(data, master, Draft{Title: "Gym", Start: start, End: start.Add(time.Hour), Alert: alertNone, Repeat: ""})
	if strings.Contains(none, "RRULE") || strings.Contains(none, "VALARM") {
		t.Fatalf("none must remove the rule and the alerts:\n%s", none)
	}
}
