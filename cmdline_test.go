package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/cmdline"
)

func TestSplitArgs(t *testing.T) {
	for in, want := range map[string][]string{
		`add Lunch with Ali --at "mon 1pm"`: {"add", "Lunch", "with", "Ali", "--at", "mon 1pm"},
		`add 'Ali''s day' --where ""`:       {"add", "Alis day", "--where", ""},
		`edit --title Tea\ time`:            {"edit", "--title", "Tea time"},
		`  goto   oct  12 `:                 {"goto", "oct", "12"},
	} {
		got, err := cmdline.SplitArgs(in)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, err := cmdline.SplitArgs(`add "open`); err == nil {
		t.Error("an open quote must be an error")
	}
}

// typeLine opens the command line and types a line, then enter.
func typeLine(m *model, line string) {
	key(m, ":")
	for _, r := range line {
		if r == ' ' {
			key(m, " ")
		} else {
			key(m, string(r))
		}
	}
	key(m, "enter")
}

func TestCommandLine(t *testing.T) {
	m, f := uiFixture(t, 140, 44)

	typeLine(m, "goto oct 20")
	if !m.day.Equal(time.Date(2026, 10, 20, 0, 0, 0, 0, ams)) {
		t.Fatalf(":goto: %v (%s)", m.day, m.status)
	}
	typeLine(m, "month")
	if m.view != vMonth {
		t.Fatal(":month")
	}
	key(m, "g")
	if m.popup != popCmdline || m.cmd.Text != "goto " {
		t.Fatalf("g should open :goto, got %q", m.cmd.Text)
	}
	key(m, "t", "o", "d", "a", "y", "enter") // :goto today
	if !m.day.Equal(time.Date(2026, 10, 10, 0, 0, 0, 0, ams)) {
		t.Fatalf(":goto today: %v", m.day)
	}

	// A caltui command, as in the terminal.
	typeLine(m, `add Haircut --at "mon 9:30" --for 30m --cal Home`)
	if !strings.Contains(m.status, "Added: ") || !strings.Contains(m.status, "Haircut") {
		t.Fatalf(":add: %q", m.status)
	}
	found := false
	for _, o := range f.objects["home"] {
		found = found || strings.Contains(o.data, "SUMMARY:Haircut")
	}
	if !found {
		t.Fatal(":add did not reach iCloud")
	}

	// :edit without an ID changes the selected event.
	typeLine(m, "goto mon")
	typeLine(m, "week")
	for _, e := range m.dayEvents(m.day) {
		if e.Title == "Haircut" {
			m.sel = e.ID
		}
	}
	typeLine(m, `edit --title "Hair and beard" --at 10:00`)
	evs := m.dayEvents(time.Date(2026, 10, 12, 0, 0, 0, 0, ams))
	var hb Event
	for _, e := range evs {
		if e.Title == "Hair and beard" {
			hb = e
		}
	}
	if hb.Start.Hour() != 10 || hb.End.Sub(hb.Start) != 30*time.Minute {
		t.Fatalf(":edit: %q %+v", m.status, evs)
	}

	// :delete asks first, like x.
	m.sel = hb.ID
	typeLine(m, "delete")
	if m.popup != popConfirm {
		t.Fatalf(":delete should ask (status %q)", m.status)
	}
	key(m, "y")
	for _, e := range m.dayEvents(time.Date(2026, 10, 12, 0, 0, 0, 0, ams)) {
		if e.Title == "Hair and beard" {
			t.Fatal("it should be gone")
		}
	}

	// A listing opens in a box; :help add explains add.
	typeLine(m, "agenda --days 3")
	if m.popup != popOutput || !strings.Contains(strings.Join(m.output.lines, "\n"), "Learning Dutch") {
		t.Fatalf(":agenda: %v %q", m.popup, m.status)
	}
	key(m, "esc")
	typeLine(m, "help add")
	if m.popup != popOutput || !strings.Contains(strings.Join(m.output.lines, "\n"), "--repeat") {
		t.Fatal(":help add")
	}
	key(m, "esc")

	typeLine(m, "hide Work")
	if !m.calendarNamed("Work").Hidden {
		t.Fatal(":hide Work")
	}
	typeLine(m, "unhide work")
	if m.calendarNamed("Work").Hidden {
		t.Fatal(":unhide work")
	}
	typeLine(m, "frobnicate")
	if !m.bad || !strings.Contains(m.status, "no command") {
		t.Fatalf("an unknown command: %q", m.status)
	}

	// History: up brings the last line back.
	key(m, ":", "up")
	if m.cmd.Text != "frobnicate" {
		t.Fatalf("history: %q", m.cmd.Text)
	}
	key(m, "esc")

	// :q quits.
	key(m, ":", "q")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd == nil {
		t.Fatal(":q should quit")
	} else if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal(":q should quit")
	}
}

func menuLabels(m *model) []string {
	var out []string
	for _, sg := range m.cmd.Menu {
		out = append(out, sg.Label)
	}
	return out
}

func TestCommandLineCompletion(t *testing.T) {
	m, _ := uiFixture(t, 140, 44)
	key(m, ":", "a", "g", "tab")
	if m.cmd.Text != "agenda " {
		t.Fatalf("one match is taken at once: %q", m.cmd.Text)
	}
	key(m, "ctrl+u", "h", "i", "d", "e", " ", "W", "tab")
	if m.cmd.Text != "hide Work " {
		t.Fatalf("calendar completion: %q", m.cmd.Text)
	}
	key(m, "ctrl+u", "d")
	labels := strings.Join(menuLabels(m), " ")
	if !strings.Contains(labels, "delete") || !strings.Contains(labels, "day") {
		t.Fatalf("the menu should offer delete and day: %q", labels)
	}
	key(m, "ctrl+u")
	for _, r := range "edit --a" {
		key(m, string(r))
	}
	if labels := strings.Join(menuLabels(m), " "); !strings.Contains(labels, "--at") || !strings.Contains(labels, "--all") {
		t.Fatalf("options: %q", labels)
	}
	key(m, "esc", "esc")
}

func TestEditEventByName(t *testing.T) {
	m, _ := uiFixture(t, 140, 44)
	key(m, ":")
	for _, r := range "edit " {
		key(m, string(r))
	}
	// Every event is offered by name, before anything is typed.
	labels := strings.Join(menuLabels(m), "|")
	for _, want := range []string{"Learning Dutch", "Standup", "Dentist", "Trip to Ghent"} {
		if !strings.Contains(labels, want) {
			t.Fatalf("the menu lacks %q: %s", want, labels)
		}
	}
	key(m, "tab", "enter")
	if !strings.HasPrefix(m.cmd.Text, "edit ") || strings.HasPrefix(m.cmd.Text, "edit  ") {
		t.Fatalf("taken with nothing typed: %q", m.cmd.Text)
	}
	if l := strings.Join(menuLabels(m), " "); l != "" {
		t.Fatalf("after a name the menu waits for an option: %q", l)
	}
	key(m, "-")
	if l := strings.Join(menuLabels(m), " "); !strings.Contains(l, "--at") {
		t.Fatalf("options after the name: %q", l)
	}
	key(m, "ctrl+u")
	for _, r := range "edit " {
		key(m, string(r))
	}
	// Typing narrows it; tab and enter take the name.
	for _, r := range "dut" {
		key(m, string(r))
	}
	if l := menuLabels(m); len(l) != 1 || l[0] != "Learning Dutch" {
		t.Fatalf("narrowed: %v", l)
	}
	key(m, "down", "enter")
	if m.cmd.Text != `edit "Learning Dutch" ` || m.cmd.Cursor != len([]rune(m.cmd.Text)) {
		t.Fatalf("the name goes in, not an ID: %q", m.cmd.Text)
	}
	for _, r := range "--at 21:00" {
		key(m, string(r))
	}
	key(m, "enter")
	evs := m.dayEvents(time.Date(2026, 10, 10, 0, 0, 0, 0, ams))
	found := false
	for _, e := range evs {
		found = found || e.Title == "Learning Dutch" && e.Start.Hour() == 21
	}
	if !found {
		t.Fatalf("edited by name: %q %+v", m.status, evs)
	}
	// Without quotes, and a part of the name, works as well.
	typeLine(m, "edit dentist --title Doctor")
	if e, err := m.resolveRef("Doctor"); err != nil || e.Start.Hour() != 14 {
		t.Fatalf("by part of the name: %v %q", err, m.status)
	}
	typeLine(m, "edit nothing-like-this --at 9:00")
	if !m.bad || !strings.Contains(m.status, "no event") {
		t.Fatalf("an unknown name: %q", m.status)
	}
}

func TestMonthDayListByKeyboard(t *testing.T) {
	m, _ := uiFixture(t, 140, 44)
	key(m, "3")                            // month
	key(m, "left", "left", "left", "left") // Tuesday 6th: Standup, Design review, 1:1
	key(m, "enter")
	if m.popup != popDayList || len(m.dayList.events) != 3 {
		t.Fatalf("day list: %v %+v", m.popup, m.dayList)
	}
	key(m, "down", "enter")
	if m.popup != popDetail || m.detail.Title != "Design review" {
		t.Fatalf("details from the list: %+v", m.detail)
	}
}

func TestHelpIsCompleteAndScrolls(t *testing.T) {
	m, _ := uiFixture(t, 100, 20)
	key(m, "?")
	first := screen(m)
	if !strings.Contains(first, "caltui keys and commands") || !strings.Contains(first, "more ↓") {
		t.Fatalf("help on a small screen:\n%s", first)
	}
	for i := 0; i < 60; i++ {
		key(m, "j")
	}
	if s := screen(m); !strings.Contains(s, "caltui help") || strings.Contains(s, "more ↓") {
		t.Fatalf("help scrolled to the end:\n%s", s)
	}
	// Every key the window handles is in the help.
	all := ""
	for _, l := range helpLines() {
		all += l[0] + " " + l[1] + "\n"
	}
	for _, k := range []string{"t", "n", "e", "x", "/", ":", "g", "r", "tab", "esc", "enter", "?"} {
		if !strings.Contains(all, k) {
			t.Errorf("help lacks %q", k)
		}
	}
}
