package main

import (
	"testing"
	"time"
)

func ev(title string, day time.Time, h1, m1, h2, m2 int) Event {
	return Event{ID: title, Title: title,
		Start: time.Date(day.Year(), day.Month(), day.Day(), h1, m1, 0, 0, day.Location()),
		End:   time.Date(day.Year(), day.Month(), day.Day(), h2, m2, 0, 0, day.Location())}
}

func TestDayLayoutOverlaps(t *testing.T) {
	day := time.Date(2026, 10, 12, 0, 0, 0, 0, ams)
	ps := dayLayout([]Event{
		ev("A", day, 9, 0, 11, 0),   // rows 18-21
		ev("B", day, 9, 30, 10, 0),  // overlaps A, after D
		ev("C", day, 10, 0, 10, 30), // overlaps A, not B: takes B's lane
		ev("D", day, 9, 10, 9, 20),  // same row as A; B then reuses its lane
		ev("E", day, 14, 0, 15, 0),  // alone
		ev("F", day, 23, 0, 23, 0),  // no length: still one row
	}, day)
	got := map[string]placed{}
	for _, p := range ps {
		got[p.Title] = p
	}
	check := func(name string, row, rows, lane, lanes int) {
		t.Helper()
		p := got[name]
		if p.Row != row || p.Rows != rows || p.Lane != lane || p.Lanes != lanes {
			t.Errorf("%s: row %d+%d lane %d/%d, want %d+%d lane %d/%d", name, p.Row, p.Rows, p.Lane, p.Lanes, row, rows, lane, lanes)
		}
	}
	check("A", 18, 4, 0, 2)
	check("D", 18, 1, 1, 2)
	check("B", 19, 1, 1, 2)
	check("C", 20, 1, 1, 2)
	check("E", 28, 2, 0, 1)
	check("F", 46, 1, 0, 1)
}

func TestDayLayoutAcrossMidnightAndDST(t *testing.T) {
	sat := time.Date(2026, 10, 24, 0, 0, 0, 0, ams)
	sun := sat.AddDate(0, 0, 1) // summer time ends at 03:00
	late := Event{Title: "Party", Start: time.Date(2026, 10, 24, 22, 0, 0, 0, ams), End: time.Date(2026, 10, 25, 2, 0, 0, 0, ams)}
	if p := dayLayout([]Event{late}, sat); len(p) != 1 || p[0].Row != 44 || p[0].Rows != 4 {
		t.Fatalf("saturday part: %+v", p)
	}
	if p := dayLayout([]Event{late}, sun); len(p) != 1 || p[0].Row != 0 || p[0].Rows != 4 {
		t.Fatalf("sunday part: %+v", p)
	}
	// After the clock goes back, 10:00 is still row 20.
	if p := dayLayout([]Event{ev("Brunch", sun, 10, 0, 11, 0)}, sun); p[0].Row != 20 {
		t.Fatalf("on the DST day 10:00 is row %d", p[0].Row)
	}
}

func TestStripLayout(t *testing.T) {
	mon := time.Date(2026, 10, 12, 0, 0, 0, 0, ams)
	trip := Event{Title: "Trip", AllDay: true, Start: mon.AddDate(0, 0, -2), End: mon.AddDate(0, 0, 3)} // sat to wed
	bday := Event{Title: "Birthday", AllDay: true, Start: mon.AddDate(0, 0, 1), End: mon.AddDate(0, 0, 2)}
	fri := Event{Title: "Day off", AllDay: true, Start: mon.AddDate(0, 0, 4), End: mon.AddDate(0, 0, 5)}
	conf := Event{Title: "Conference", Start: mon.AddDate(0, 0, 3).Add(9 * time.Hour), End: mon.AddDate(0, 0, 5).Add(17 * time.Hour)}
	items, rows := stripLayout([]Event{bday, trip, fri, conf, ev("Lunch", mon, 12, 0, 13, 0)}, mon, 7)
	if rows != 2 || len(items) != 4 {
		t.Fatalf("rows %d items %+v", rows, items)
	}
	want := map[string][3]int{"Trip": {0, 2, 0}, "Birthday": {1, 1, 1}, "Conference": {3, 5, 0}, "Day off": {4, 4, 1}}
	for _, it := range items {
		if w := want[it.Title]; it.From != w[0] || it.To != w[1] || it.Row != w[2] {
			t.Errorf("%s: days %d-%d row %d, want %v", it.Title, it.From, it.To, it.Row, w)
		}
	}
}
