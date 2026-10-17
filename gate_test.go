package main

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"gitlab.com/koushamad/tuikit/approve"
)

func init() { changeFromAgent = func() bool { return false } }

var askRe = regexp.MustCompile(`--yesno (".*")\)`)

// question is the question an agent is told to put to Kousha.
func question(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected a refusal")
	}
	m := askRe.FindStringSubmatch(err.Error())
	if m == nil {
		t.Fatalf("no question in the refusal: %v", err)
	}
	q, uerr := strconv.Unquote(m[1])
	if uerr != nil {
		t.Fatal(uerr)
	}
	return q
}

// A change to the calendar for an agent needs Kousha's yes to that exact
// change; his own shell is not held up.
func TestAgentCalendarChangesNeedKoushasYes(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	ta := newTestApp(t)
	ta.must("add", "Dentist", "--at", "mon 14:00") // Kousha's shell

	changeFromAgent = func() bool { return true }
	t.Cleanup(func() { changeFromAgent = func() bool { return false } })

	_, err := ta.cmd("add", "Lunch with Ali", "--at", "tue 13:00")
	q := question(t, err)
	if !strings.HasPrefix(q, "Add to calendar: 'Lunch with Ali' on Tue 13 Oct 13:00 in ") {
		t.Fatal(q)
	}
	approve.Add(q)
	if _, err := ta.cmd("add", "Lunch with Mallory", "--at", "tue 13:00"); err == nil {
		t.Fatal("another event went through on that yes")
	}
	if _, err := ta.cmd("add", "Lunch with Ali", "--at", "tue 14:00"); err == nil {
		t.Fatal("another time went through on that yes")
	}
	if _, err := ta.cmd("add", "Lunch with Ali", "--at", "tue 13:00", "--where", "Somewhere"); err == nil {
		t.Fatal("another place went through on that yes")
	}
	if _, err := ta.cmd("add", "Lunch with Ali", "--at", "tue 13:00"); err != nil {
		t.Fatalf("with his yes it goes: %v", err)
	}
	if _, err := ta.cmd("add", "Lunch with Ali", "--at", "tue 13:00"); err == nil {
		t.Fatal("one yes, one event")
	}

	_, err = ta.cmd("edit", "dentist", "--at", "15:00")
	eq := question(t, err)
	if !strings.HasPrefix(eq, "Change calendar event 'Dentist' on Mon 12 Oct 14:00") {
		t.Fatal(eq)
	}
	approve.Add(eq)
	if _, err := ta.cmd("edit", "dentist", "--at", "16:00"); err == nil {
		t.Fatal("another change went through on that yes")
	}
	if _, err := ta.cmd("edit", "dentist", "--at", "15:00"); err != nil {
		t.Fatalf("the approved edit: %v", err)
	}

	_, err = ta.cmd("delete", "Dentist", "--yes")
	dq := question(t, err)
	if !strings.HasPrefix(dq, "Delete calendar event 'Dentist' on Mon 12 Oct 15:00") {
		t.Fatal(dq)
	}
	if _, err := ta.cmd("delete", "Lunch with Ali", "--yes"); err == nil {
		t.Fatal("a delete needs its own yes")
	}
	approve.Add(dq)
	if _, err := ta.cmd("delete", "Dentist", "--yes"); err != nil {
		t.Fatalf("the approved delete: %v", err)
	}
	if ev := ta.events("show", "monday"); len(ev) != 0 {
		t.Fatalf("not deleted: %+v", ev)
	}
}
