package main

import (
	"strings"
	"testing"
	"time"
)

func TestWatchEvents(t *testing.T) {
	ams, _ := time.LoadLocation("Europe/Amsterdam")
	now := time.Date(2026, 10, 12, 9, 0, 0, 0, ams) // a Monday
	dentist := Event{ID: "d1", UID: "u-dentist", Calendar: "cal", Title: "Dentist", Location: "Tandarts\nStreet 1",
		Start: now.Add(30 * time.Minute), End: now.Add(90 * time.Minute), Alerts: []int{15, 0}}
	old := Event{ID: "o1", UID: "u-old", Calendar: "cal", Title: "Standup", Start: now.Add(-3 * time.Hour), End: now.Add(-2 * time.Hour), Alerts: []int{10}}
	st := watchState{Known: map[string]time.Time{}, Reminded: map[string]time.Time{}}

	// the first look learns what is there: nothing is new yet
	if got := watchEvents([]Event{dentist, old}, &st, now); len(got) != 0 {
		t.Fatalf("first look: %+v", got)
	}
	// a new event appears
	lunch := Event{ID: "l1", UID: "u-lunch", Calendar: "cal", Title: "Lunch with Sara", Start: time.Date(2026, 10, 16, 12, 30, 0, 0, ams), End: time.Date(2026, 10, 16, 13, 30, 0, 0, ams)}
	got := watchEvents([]Event{dentist, old, lunch}, &st, now)
	if len(got) != 1 || got[0].Title != "New in your calendar: Lunch with Sara, Friday at 12:30 PM." || got[0].Urgent {
		t.Fatalf("new: %+v", got)
	}
	if got := watchEvents([]Event{dentist, old, lunch}, &st, now); len(got) != 0 {
		t.Fatal("told twice")
	}
	// 15 minutes before the dentist: one urgent reminder, with the clock time and the place
	at := now.Add(16 * time.Minute)
	got = watchEvents([]Event{dentist, lunch}, &st, at)
	if len(got) != 1 || !got[0].Urgent || got[0].Title != "Reminder: Dentist at 9:30 AM, at Tandarts." || !got[0].Expires.Equal(dentist.Start) {
		t.Fatalf("reminder: %+v", got)
	}
	// at the start: "starting now"
	got = watchEvents([]Event{dentist, lunch}, &st, dentist.Start.Add(time.Minute))
	if len(got) != 1 || !strings.Contains(got[0].Title, "Dentist is starting now") {
		t.Fatalf("start: %+v", got)
	}
	// alerts missed while caltui was not running are not told late
	st2 := watchState{Started: true, Known: map[string]time.Time{"cal#u-dentist": dentist.Start}, Reminded: map[string]time.Time{}}
	if got := watchEvents([]Event{dentist}, &st2, dentist.Start.Add(10*time.Minute)); len(got) != 0 {
		t.Fatalf("late: %+v", got)
	}
}
