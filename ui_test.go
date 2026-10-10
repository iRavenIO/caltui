package main

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/dav"
	"gitlab.com/koushamad/tuikit/ui"
)

// uiFixture is a window on a cache synced from a fake iCloud that holds a
// week of events, on Saturday 10 October 2026 at 11:20 in Amsterdam.
func uiFixture(t *testing.T, w, h int) (*model, *fakeICloud) {
	isolateConfig(t)
	f := newFakeICloud(t)
	old := iCloudURL
	iCloudURL = f.front.URL
	t.Cleanup(func() { iCloudURL = old })
	t.Setenv("CALTUI_PASSWORD", f.pass)
	setConfigValue("account", f.user)

	c := NewClient(f.front.URL, f.user, f.pass)
	ctx := context.Background()
	home, _ := c.Discover(ctx, dav.Calendars)
	cals, _ := calendarList(ctx, c, home)
	put := func(cal int, title string, start time.Time, length time.Duration, extra func(*Draft)) {
		d := Draft{Title: title, Start: start, End: start.Add(length), Alert: alertNone}
		if extra != nil {
			extra(&d)
		}
		uid, data, err := newEventICS(d, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Put(ctx, strings.TrimSuffix(cals[cal].Href, "/")+"/"+uid+".ics", data, "", dav.Calendars); err != nil {
			t.Fatal(err)
		}
	}
	at := func(day, h, m int) time.Time { return time.Date(2026, 10, day, h, m, 0, 0, ams) }
	put(1, "Standup", at(5, 9, 0), 15*time.Minute, func(d *Draft) { d.Repeat = "daily" })
	put(1, "Design review", at(6, 10, 0), 90*time.Minute, func(d *Draft) { d.Location = "Room 4" })
	put(1, "1:1 with Sam", at(6, 10, 30), 30*time.Minute, nil)
	put(0, "Dentist", at(8, 14, 0), time.Hour, nil)
	put(0, "Learning Dutch", at(10, 20, 0), time.Hour, nil)
	put(0, "Trip to Ghent", at(7, 0, 0), 0, func(d *Draft) { d.AllDay, d.End = true, at(10, 0, 0) })
	put(0, "یلدا", at(10, 18, 0), time.Hour, nil)

	cfg, _ := loadConfig()
	if _, err := syncOnce(cfg, nil); err != nil {
		t.Fatal(err)
	}
	m := newModel(cfg, func() time.Time { return at(10, 11, 20) }, ui.ColorsOff, true)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m, f
}

func screen(m *model) string { return m.View() }

func TestWeekView(t *testing.T) {
	m, _ := uiFixture(t, 200, 44)
	s := screen(m)
	for _, want := range []string{"‹", "Today", " Week ", "October 2026", "Week 41",
		"Mon 5", "Sat 10", "all-day", "Trip to Ghent", "Standup", "Design r", "1:1 with S",
		"Dentist", "11:20", "October 2026", "iCloud", "Home", "Work"} {
		if !strings.Contains(s, want) {
			t.Errorf("week view lacks %q", want)
		}
	}
	if t.Failed() {
		t.Log("\n" + s)
	}
	// The two overlapping events share the Tuesday column.
	var review, sam int
	for _, l := range strings.Split(s, "\n") {
		if i := strings.Index(l, "Design r"); i >= 0 {
			review = utf8.RuneCountInString(l[:i])
		}
		if i := strings.Index(l, "1:1 with S"); i >= 0 {
			sam = utf8.RuneCountInString(l[:i])
		}
	}
	if sam <= review {
		t.Errorf("1:1 with Sam (col %d) should be right of Design review (col %d)\n%s", sam, review, s)
	}
}

func TestViewsAtEverySize(t *testing.T) {
	m, _ := uiFixture(t, 80, 24)
	for _, size := range [][2]int{{60, 16}, {80, 24}, {100, 30}, {200, 60}, {59, 10}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for v := vDay; v <= vYear; v++ {
			m.view = v
			s := screen(m)
			lines := strings.Split(s, "\n")
			if len(lines) != size[1] {
				t.Errorf("%dx%d %s: %d lines", size[0], size[1], viewNames[v], len(lines))
			}
			for _, l := range lines {
				if w := len([]rune(l)); w > size[0] {
					t.Errorf("%dx%d %s: a line of %d", size[0], size[1], viewNames[v], w)
					break
				}
			}
		}
	}
}

func TestMonthAndYear(t *testing.T) {
	m, _ := uiFixture(t, 140, 44)
	m.view = vMonth
	s := screen(m)
	for _, want := range []string{"October 2026", "Mon", "Trip to Ghent", "Dentist", "Standup"} {
		if !strings.Contains(s, want) {
			t.Errorf("month lacks %q\n%s", want, s)
		}
	}
	m.view = vYear
	s = screen(m)
	for _, want := range []string{"2026", "January", "December", "October"} {
		if !strings.Contains(s, want) {
			t.Errorf("year lacks %q", want)
		}
	}
}

func key(m *model, keys ...string) {
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		case "left":
			msg = tea.KeyMsg{Type: tea.KeyLeft}
		case "right":
			msg = tea.KeyMsg{Type: tea.KeyRight}
		case "backspace":
			msg = tea.KeyMsg{Type: tea.KeyBackspace}
		case "ctrl+u":
			msg = tea.KeyMsg{Type: tea.KeyCtrlU}
		case " ":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		run(m, msg)
	}
}

// run delivers a message and any commands it starts (not the clock).
func run(m *model, msg tea.Msg) {
	_, cmd := m.Update(msg)
	runCmd(m, cmd)
}

func runCmd(m *model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runCmd(m, c)
		}
	case tickMsg, nil:
	default:
		run(m, msg)
	}
}

func TestNewEditDeleteFromTheWindow(t *testing.T) {
	m, f := uiFixture(t, 140, 44)
	// Monday 12, a new event typed in the form.
	key(m, "right", "right", "n")
	if m.popup != popForm {
		t.Fatal("n should open the form")
	}
	key(m, "C", "o", "f", "f", "e", "e", "tab", "ctrl+u")
	key(m, strings.Split("mon 15:30", "")...)
	key(m, "tab", "ctrl+u", "4", "5", "m", "enter")
	if m.popup != popNone || !strings.Contains(m.status, `Added "Coffee"`) {
		t.Fatalf("after saving: popup %v status %q err %v", m.popup, m.status, m.form)
	}
	ev := m.dayEvents(time.Date(2026, 10, 12, 0, 0, 0, 0, ams))
	var coffee Event
	for _, e := range ev {
		if e.Title == "Coffee" {
			coffee = e
		}
	}
	if coffee.Title == "" || coffee.Start.Hour() != 15 || coffee.End.Sub(coffee.Start) != 45*time.Minute {
		t.Fatalf("the new event: %+v", ev)
	}
	found := false
	for _, objs := range f.objects {
		for _, o := range objs {
			found = found || strings.Contains(o.data, "SUMMARY:Coffee")
		}
	}
	if !found {
		t.Fatal("the event did not reach iCloud")
	}
	if m.sel != coffee.ID {
		t.Errorf("the new event should be selected")
	}

	// Edit: a new title.
	key(m, "e")
	key(m, "ctrl+u", "T", "e", "a", "enter")
	if !strings.Contains(m.status, `Saved "Tea"`) {
		t.Fatalf("edit: %q", m.status)
	}
	// Open, then delete with a yes.
	key(m, "enter")
	if m.popup != popDetail || !strings.Contains(screen(m), "Tea") || !strings.Contains(screen(m), "15:30 to 16:15") {
		t.Fatalf("details:\n%s", screen(m))
	}
	key(m, "x")
	if m.popup != popConfirm {
		t.Fatal("delete should ask")
	}
	key(m, "y")
	for _, e := range m.dayEvents(time.Date(2026, 10, 12, 0, 0, 0, 0, ams)) {
		if e.Title == "Tea" {
			t.Fatal("Tea should be gone")
		}
	}

	// One Standup only, then search.
	key(m, "k", "k", "k", "k", "k")
	if e, _ := m.selected(); e.Title != "Standup" {
		t.Fatalf("selected %+v", e)
	}
	key(m, "x", "o")
	if evs := m.dayEvents(time.Date(2026, 10, 12, 0, 0, 0, 0, ams)); len(evs) != 0 {
		t.Fatalf("monday's Standup should be gone: %+v", evs)
	}
	if evs := m.dayEvents(time.Date(2026, 10, 13, 0, 0, 0, 0, ams)); len(evs) != 1 {
		t.Fatalf("tuesday's Standup stays: %+v", evs)
	}
	key(m, "/", "d", "e", "n")
	if len(m.search.results) != 1 || m.search.results[0].Title != "Dentist" {
		t.Fatalf("search: %+v", m.search.results)
	}
	key(m, "enter")
	if e, _ := m.selected(); e.Title != "Dentist" || !m.day.Equal(time.Date(2026, 10, 8, 0, 0, 0, 0, ams)) {
		t.Fatalf("search should jump to the Dentist: %+v %v", e, m.day)
	}
}

func TestHideCalendarAndMouse(t *testing.T) {
	m, _ := uiFixture(t, 140, 44)
	key(m, "tab", "down", " ")
	if !m.calendar(m.store.Calendars[1].Href).Hidden || strings.Contains(screen(m), "Design r") {
		t.Fatal("hiding Work should hide its events")
	}
	key(m, " ", "tab")
	// Click on an event, then double-click it.
	screen(m)
	var hx, hy int
	for _, h := range *m.hits {
		if h.kind == hitEvent {
			if e, ok := m.findEvent(h.id); ok && e.Title == "Dentist" {
				hx, hy = h.x+1, h.y
			}
		}
	}
	click := tea.MouseMsg{X: hx, Y: hy, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress}
	run(m, click)
	if e, _ := m.selected(); e.Title != "Dentist" {
		t.Fatalf("a click should select: %q", m.sel)
	}
	screen(m)
	run(m, click)
	if m.popup != popDetail {
		t.Fatal("a double-click should open")
	}
}

func TestNotSignedIn(t *testing.T) {
	isolateConfig(t)
	m := newModel(defaultConfig(), time.Now, ui.ColorsOff, true)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if s := screen(m); !strings.Contains(s, "No calendar account yet") || !strings.Contains(s, "i iCloud    g Google") {
		t.Fatalf("sign-in screen:\n%s", s)
	}
}
