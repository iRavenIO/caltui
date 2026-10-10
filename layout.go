package main

import (
	"sort"
	"time"
)

// Laying events out in the day and week grid, as Calendar does: events
// that overlap share the day's width side by side. Overlap is measured in
// grid rows (half hours), because that is what collides on screen.

const slotMinutes = 30

// placed is an event part on one day of the grid.
type placed struct {
	Event
	Row, Rows   int // first half-hour row of the day and how many
	Lane, Lanes int // column within its cluster, and the cluster's columns
}

// dayLayout places the timed events of one day (all-day ones go in the
// strip above). Events running past midnight are cut to the day.
func dayLayout(events []Event, day time.Time) []placed {
	next := day.AddDate(0, 0, 1)
	var ps []placed
	for _, e := range events {
		if inStrip(e) || !e.Start.Before(next) || !e.End.After(day) && !(e.End.Equal(e.Start) && !e.Start.Before(day)) {
			continue
		}
		s, en := e.Start, e.End
		if s.Before(day) {
			s = day
		}
		if en.After(next) {
			en = next
		}
		row := minutesInto(day, s) / slotMinutes
		end := (minutesInto(day, en) + slotMinutes - 1) / slotMinutes
		if en.Equal(next) {
			end = 24 * 60 / slotMinutes
		}
		if end <= row {
			end = row + 1
		}
		ps = append(ps, placed{Event: e, Row: row, Rows: end - row})
	}
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Row != ps[j].Row {
			return ps[i].Row < ps[j].Row
		}
		return ps[i].Rows > ps[j].Rows // the longer one on the left
	})
	// Clusters of events that overlap one another, each event in the first
	// lane that is free at its start.
	clusterStart, clusterEnd := 0, -1
	var laneEnds []int
	flush := func(upto int) {
		for k := clusterStart; k < upto; k++ {
			ps[k].Lanes = len(laneEnds)
		}
	}
	for i := range ps {
		if ps[i].Row >= clusterEnd {
			flush(i)
			clusterStart, laneEnds = i, nil
		}
		lane := -1
		for l, end := range laneEnds {
			if end <= ps[i].Row {
				lane = l
				break
			}
		}
		if lane < 0 {
			lane = len(laneEnds)
			laneEnds = append(laneEnds, 0)
		}
		laneEnds[lane] = ps[i].Row + ps[i].Rows
		ps[i].Lane = lane
		if e := ps[i].Row + ps[i].Rows; e > clusterEnd {
			clusterEnd = e
		}
	}
	flush(len(ps))
	return ps
}

// minutesInto is the wall-clock minutes from day's midnight to t (so a day
// with a DST change still has its hours where the clock says).
func minutesInto(day, t time.Time) int {
	if t.Year() != day.Year() || t.YearDay() != day.YearDay() {
		return int(t.Sub(day) / time.Minute)
	}
	return t.Hour()*60 + t.Minute()
}

// inStrip is true for events shown in the all-day strip: all-day ones and
// timed ones of a day or more.
func inStrip(e Event) bool { return e.AllDay || e.End.Sub(e.Start) >= 24*time.Hour }

// stripItem is an event in the all-day strip of a range of days.
type stripItem struct {
	Event
	From, To int // first and last day index it covers
	Row      int
}

// stripLayout stacks the all-day strip of days days from start into rows,
// each event in the first row free over its days.
func stripLayout(events []Event, start time.Time, days int) (items []stripItem, rows int) {
	end := start.AddDate(0, 0, days)
	for _, e := range events {
		if !inStrip(e) || !e.Start.Before(end) || !e.End.After(start) {
			continue
		}
		from := dayIndex(start, e.Start)
		to := dayIndex(start, e.End.Add(-time.Second))
		items = append(items, stripItem{Event: e, From: max(from, 0), To: min(to, days-1)})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].From != items[j].From {
			return items[i].From < items[j].From
		}
		return items[i].To-items[i].From > items[j].To-items[j].From
	})
	var rowEnds []int
	for i := range items {
		r := -1
		for k, end := range rowEnds {
			if end < items[i].From {
				r = k
				break
			}
		}
		if r < 0 {
			r = len(rowEnds)
			rowEnds = append(rowEnds, 0)
		}
		rowEnds[r] = items[i].To
		items[i].Row = r
	}
	return items, len(rowEnds)
}

// dayIndex is how many calendar days t is after start's day.
func dayIndex(start, t time.Time) int {
	a := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return int(b.Sub(a) / (24 * time.Hour))
}
