package main

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/tuikit/account"
)

// testApp is the commands against a fake iCloud, on Saturday 10 October
// 2026 at 11:20 in Amsterdam.
type testApp struct {
	*app
	f   *fakeICloud
	out *strings.Builder
	t   *testing.T
}

func newTestApp(t *testing.T) *testApp {
	isolateConfig(t)
	f := newFakeICloud(t)
	signIn(t, kindICloud, f.user)
	out := &strings.Builder{}
	a := &app{out: out, err: &strings.Builder{}, in: bufio.NewReader(strings.NewReader("")),
		now:     func() time.Time { return time.Date(2026, 10, 10, 11, 20, 0, 0, ams) },
		connect: func(Config, Account) (*Client, error) { return NewClient(f.front.URL, f.user, f.pass), nil }}
	return &testApp{app: a, f: f, out: out, t: t}
}

// cmd runs a command and returns what it printed.
func (ta *testApp) cmd(line ...string) (string, error) {
	ta.out.Reset()
	ok, err := ta.run(line[0], line[1:])
	if !ok {
		ta.t.Fatalf("no command %q", line[0])
	}
	return ta.out.String(), err
}

func (ta *testApp) must(line ...string) string {
	ta.t.Helper()
	out, err := ta.cmd(line...)
	if err != nil {
		ta.t.Fatalf("%v: %v\n%s", line, err, out)
	}
	return out
}

func (ta *testApp) events(line ...string) []jsonEvent {
	ta.t.Helper()
	var ev []jsonEvent
	if err := json.Unmarshal([]byte(ta.must(append(line, "--json")...)), &ev); err != nil {
		ta.t.Fatal(err)
	}
	return ev
}

func TestCommands(t *testing.T) {
	ta := newTestApp(t)

	if out := ta.must("today"); !strings.Contains(out, "Today, Saturday 10 October: nothing") {
		t.Fatalf("an empty today:\n%s", out)
	}
	if out := ta.must("calendars"); out != "● Home\n● Work\n" {
		t.Fatalf("calendars:\n%q", out)
	}

	// Words of the title around the flags, the way people type.
	out := ta.must("add", "Lunch", "with", "Ali", "--at", "mon 1pm", "--where", "Café Loetje", "--alert", "15m", "--cal", "work")
	if !strings.Contains(out, "Added:") || !strings.Contains(out, "13:00-14:00") || !strings.Contains(out, "Lunch with Ali  @ Café Loetje") {
		t.Fatalf("add:\n%s", out)
	}
	if len(ta.f.objects["work"]) != 1 {
		t.Fatalf("the event did not reach iCloud: %v", ta.f.objects)
	}
	ta.must("add", "Dentist", "--at", "2026-10-12 9:30", "--until", "10:15")
	ta.must("add", "Trip to Ghent", "--at", "oct 20", "--for", "3 days")
	ta.must("add", "Standup", "--at", "mon 9:00", "--for", "15m", "--repeat", "weekly")

	ev := ta.events("show", "monday")
	if len(ev) != 3 || ev[0].Title != "Standup" || ev[1].Title != "Dentist" || ev[2].Title != "Lunch with Ali" {
		t.Fatalf("monday: %+v", ev)
	}
	if l := ev[2]; l.CalendarName != "Work" || len(l.Alerts) != 1 || l.Alerts[0] != 15 || l.Location != "Café Loetje" {
		t.Fatalf("lunch: %+v", l)
	}
	if d := ev[1]; !d.End.Equal(time.Date(2026, 10, 12, 10, 15, 0, 0, ams)) || d.CalendarName != "Home" {
		t.Fatalf("dentist until 10:15 in the default calendar: %+v", d)
	}

	trip := ta.events("show", "oct 21")
	if len(trip) != 1 || !trip[0].AllDay || !trip[0].End.Equal(time.Date(2026, 10, 23, 0, 0, 0, 0, ams)) {
		t.Fatalf("the trip: %+v", trip)
	}
	agenda := ta.must("agenda", "--days", "14")
	if strings.Count(agenda, "Standup") != 2 || !strings.Contains(agenda, "Monday 19 October") || !strings.Contains(agenda, "all-day") {
		t.Fatalf("agenda:\n%s", agenda)
	}

	if out := ta.must("next"); out != "Mon 09:00 Standup (in 1 day 21h)\n" {
		t.Fatalf("next: %q", out)
	}
	if found := ta.events("search", "standup"); len(found) != 1 || found[0].Start.Day() != 12 {
		t.Fatalf("a repeat is found once, at its next time: %+v", found)
	}
	if found := ta.events("search", "loetje"); len(found) != 1 {
		t.Fatalf("search by place: %+v", found)
	}

	// Delete one Standup, then all of them.
	week2 := ta.events("show", "oct 19")
	if _, err := ta.cmd("delete", week2[0].ID); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("delete must ask (or need --yes): %v", err)
	}
	ta.must("delete", week2[0].ID, "--yes")
	if left := ta.events("show", "oct 19"); len(left) != 0 {
		t.Fatalf("that Standup should be gone: %+v", left)
	}
	if again := ta.events("show", "oct 26"); len(again) != 1 {
		t.Fatalf("the other Standups stay: %+v", again)
	}
	mon := ta.events("show", "monday")
	ta.must("delete", mon[0].ID, "--all", "--yes")
	if again := ta.events("agenda", "--days", "30"); strings.Contains(ta.out.String(), "Standup") || len(again) != 3 {
		t.Fatalf("every Standup should be gone: %+v", again)
	}

	// Mistakes give a useful message.
	for _, bad := range [][]string{
		{"add", "--at", "mon 1pm"},
		{"add", "Lunch"},
		{"add", "Lunch", "--at", "blah"},
		{"add", "Lunch", "--at", "mon 1pm", "--cal", "nope"},
		{"add", "Lunch", "--at", "mon 1pm", "--for", "1h", "--until", "15:00"},
		{"delete", "nope", "--yes"},
		{"show"},
	} {
		if _, err := ta.cmd(bad...); err == nil {
			t.Errorf("%v should fail", bad)
		}
	}
}

func TestCommandsOfflineAndLoggedOut(t *testing.T) {
	ta := newTestApp(t)
	ta.must("sync")
	down := NewClient(ta.f.front.URL, ta.f.user, ta.f.pass)
	down.SetTransport(downNetwork{})
	ta.connect = func(Config, Account) (*Client, error) { return down, nil }

	out := ta.must("add", "Haircut", "--at", "tomorrow 10:00")
	if !strings.Contains(out, "offline") || !strings.Contains(out, "Haircut") {
		t.Fatalf("offline add:\n%s", out)
	}
	if ev := ta.events("show", "tomorrow"); len(ev) != 1 {
		t.Fatalf("an offline event shows: %+v", ev)
	}
	ta.connect = func(Config, Account) (*Client, error) { return NewClient(ta.f.front.URL, ta.f.user, ta.f.pass), nil }
	ta.must("today") // any command sends the outbox
	if len(ta.f.objects["home"]) != 1 {
		t.Fatal("the outbox was not sent")
	}

	account.Remove(account.Account{Kind: kindICloud, User: ta.f.user})
	if _, err := ta.cmd("today"); err == nil || !strings.Contains(err.Error(), "caltui login") {
		t.Fatalf("logged out: %v", err)
	}
}

func TestEditCommand(t *testing.T) {
	ta := newTestApp(t)
	ta.must("add", "Dentist", "--at", "mon 14:00", "--for", "1h", "--alert", "1h")
	id := ta.events("show", "monday")[0].ID

	ta.must("edit", id, "--at", "tue")
	ev := ta.events("show", "tuesday")
	if len(ev) != 1 || ev[0].Start.Hour() != 14 || ev[0].End.Sub(ev[0].Start) != time.Hour || len(ev[0].Alerts) != 1 {
		t.Fatalf("a new day keeps the time, length and alert: %+v", ev)
	}
	id = ev[0].ID
	ta.must("edit", id, "--until", "16:30", "--where", "Main St", "--alert", "none", "--cal", "Work")
	ev = ta.events("show", "tuesday")
	if e := ev[0]; e.End.Hour() != 16 || e.Location != "Main St" || len(e.Alerts) != 0 || e.CalendarName != "Work" {
		t.Fatalf("until, where, alert, cal: %+v", e)
	}
	if len(ta.f.objects["home"]) != 0 || len(ta.f.objects["work"]) != 1 {
		t.Fatalf("moving should leave one copy, in Work: %v", ta.f.objects)
	}
	ta.must("edit", ev[0].ID, "--all-day")
	if ev = ta.events("show", "tuesday"); !ev[0].AllDay {
		t.Fatalf("all-day: %+v", ev)
	}

	// A repeat: one occurrence, or (--all) the series.
	ta.must("add", "Gym", "--at", "mon 7:00", "--repeat", "daily")
	wed := ta.events("show", "wed")
	var gym Event
	for _, e := range wed {
		if e.Title == "Gym" {
			gym = e.Event
		}
	}
	if _, err := ta.cmd("edit", gym.ID, "--repeat", "weekly"); err == nil {
		t.Fatal("--repeat on one occurrence needs --all")
	}
	ta.must("edit", gym.ID, "--at", "8:00")
	for _, e := range ta.events("agenda", "--from", "mon", "--days", "4") {
		if e.Title != "Gym" {
			continue
		}
		want := 7
		if e.Start.Weekday() == time.Wednesday {
			want = 8
		}
		if e.Start.Hour() != want {
			t.Fatalf("only Wednesday moves: %s %v", e.Start.Weekday(), e.Start)
		}
	}
	thu := ta.events("show", "thu")
	for _, e := range thu {
		if e.Title == "Gym" {
			ta.must("edit", e.ID, "--at", "6:30", "--all")
		}
	}
	for _, e := range ta.events("agenda", "--from", "mon", "--days", "4") {
		if e.Title == "Gym" && e.Start.Weekday() != time.Wednesday && (e.Start.Hour() != 6 || e.Start.Minute() != 30) {
			t.Fatalf("--all moves the series: %s %v", e.Start.Weekday(), e.Start)
		}
	}
	if _, err := ta.cmd("edit", gym.ID); err == nil {
		t.Fatal("edit with nothing to change should say so")
	}
}

func TestCommandHelp(t *testing.T) {
	ta := newTestApp(t)
	for _, name := range cliCommands {
		out, err := ta.cmd(name, "--help")
		if err != nil || !strings.HasPrefix(out, "caltui "+name) {
			t.Errorf("%s --help: %v %q", name, err, out)
		}
	}
}

func TestEditAndDeleteByName(t *testing.T) {
	ta := newTestApp(t)
	ta.must("add", "Dentist", "--at", "mon 14:00")
	ta.must("add", "Lunch with Ali", "--at", "tue 13:00")
	ta.must("add", "Lunch with Sara", "--at", "wed 13:00")
	ta.must("edit", "dentist", "--at", "15:00")
	if ev := ta.events("show", "monday"); ev[0].Start.Hour() != 15 {
		t.Fatalf("edit by name: %+v", ev)
	}
	if _, err := ta.cmd("edit", "lunch", "--at", "12:00"); err == nil || !strings.Contains(err.Error(), "matches 2 events") {
		t.Fatalf("two events of that name must be named better: %v", err)
	}
	ta.must("edit", "Lunch", "with", "Sara", "--at", "12:00")
	if ev := ta.events("show", "wed"); ev[0].Start.Hour() != 12 {
		t.Fatalf("a name in plain words: %+v", ev)
	}
	ta.must("delete", "Lunch with Ali", "--yes")
	if ev := ta.events("show", "tue"); len(ev) != 0 {
		t.Fatalf("delete by name: %+v", ev)
	}
}
