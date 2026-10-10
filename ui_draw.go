package main

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"
)

// Drawing the window. Every view is drawn on a canvas; each clickable
// thing leaves a hit area, so the mouse finds what was drawn where.

const (
	appleRed   = "#FF3B30"
	noCalColor = "#8E8E93"
	sidebarW   = 24
)

type hitKind int

const (
	hitPrev hitKind = iota
	hitNext
	hitToday
	hitView
	hitSearch
	hitDay   // a day (month, year, mini month, week header)
	hitSlot  // a half hour of a day in the grid
	hitEvent // an event
	hitCal   // a calendar in the sidebar
	hitPopup // inside a popover: nothing behind it
)

type hit struct {
	x, y, w, h int
	kind       hitKind
	day        time.Time
	slot       int
	id         string
	view       viewKind
}

func (m *model) addHit(h hit) { *m.hits = append(*m.hits, h) }

// theme colours, picked for a dark or a light terminal.
func (m *model) lineColor() string {
	if m.dark {
		return "#3A3A3C"
	}
	return "#D1D1D6"
}

func (m *model) selBg() string {
	if m.dark {
		return "#3A3A3C"
	}
	return "#E5E5EA"
}

func (m *model) popBg() string {
	if m.dark {
		return "#2C2C2E"
	}
	return "#F2F2F7"
}

func (m *model) calColor(href string) string {
	if c := m.calendar(href); c != nil && c.Color != "" {
		return c.Color
	}
	return noCalColor
}

// eventStyle is an event block: a tint of its calendar's colour, with text
// in a deeper shade; selected, the full colour.
func (m *model) eventStyle(href string, selected bool) (block, bar style) {
	c := m.calColor(href)
	if selected {
		return style{bg: c, fg: readableOn(c), bold: true}, style{bg: c, fg: readableOn(c)}
	}
	if m.dark {
		bg := mix(c, "#1C1C1E", 0.7)
		return style{bg: bg, fg: mix(c, "#FFFFFF", 0.55)}, style{bg: bg, fg: c}
	}
	bg := mix(c, "#FFFFFF", 0.8)
	return style{bg: bg, fg: mix(c, "#000000", 0.5)}, style{bg: bg, fg: c}
}

// --- the window ----------------------------------------------------------------

func (m *model) View() string {
	*m.hits = (*m.hits)[:0]
	if m.w == 0 || m.h == 0 {
		return ""
	}
	cv := newCanvas(m.w, m.h)
	if m.w < 60 || m.h < 16 {
		cv.text(0, 0, "caltui needs a window of at least 60x16.", style{}, m.w)
		return cv.render(m.mode)
	}
	if !m.loggedIn {
		m.drawSignIn(cv)
		return cv.render(m.mode)
	}
	x0 := 0
	if m.sidebarShown() {
		m.drawSidebar(cv, 0, 2, sidebarW, m.h-3)
		for y := 2; y < m.h-1; y++ {
			cv.set(sidebarW, y, '│', style{fg: m.lineColor()})
		}
		x0 = sidebarW + 1
	}
	m.drawToolbar(cv, x0)
	body := m.h - 3
	switch m.view {
	case vDay:
		m.drawDay(cv, x0, 2, m.w-x0, body)
	case vWeek:
		m.drawGrid(cv, x0, 2, m.w-x0, body, m.weekStart(m.day), 7)
	case vMonth:
		m.drawMonth(cv, x0, 2, m.w-x0, body)
	case vYear:
		m.drawYear(cv, x0, 2, m.w-x0, body)
	}
	m.drawStatus(cv)
	switch m.popup {
	case popDetail:
		m.drawDetailPopup(cv)
	case popForm:
		m.drawForm(cv)
	case popConfirm:
		m.drawConfirm(cv)
	case popHelp:
		m.drawHelp(cv)
	case popSearch:
		m.drawSearch(cv)
	case popOutput:
		m.drawOutput(cv)
	case popDayList:
		m.drawDayList(cv)
	case popCmdline:
		m.drawCmdline(cv)
	}
	m.follow = false
	return cv.render(m.mode)
}

func (m *model) sidebarShown() bool { return m.w >= 100 }

func (m *model) drawSignIn(cv *canvas) {
	lines := []struct {
		s  string
		st style
	}{
		{"caltui", style{bold: true}},
		{"Apple Calendar in the terminal", style{faint: true}},
		{"", style{}},
		{"No calendar account yet.", style{}},
		{"", style{}},
		{"i  iCloud: caltui opens Apple's page, where you make an", style{}},
		{"   app-specific password; copy it and caltui takes it.", style{}},
		{"g  Google: caltui opens Google's sign-in in your browser.", style{}},
		{"", style{}},
		{"More accounts can be added later with :login.", style{faint: true}},
		{"", style{}},
		{"i iCloud    g Google    q quit", style{faint: true}},
	}
	// The title centred; the rest a block, centred as a whole.
	y := max(0, (m.h-len(lines))/2)
	bw := 0
	for _, l := range lines[2:] {
		bw = max(bw, runewidth.StringWidth(l.s))
	}
	bx := max(0, (m.w-bw)/2)
	for i, l := range lines {
		x := bx
		if i < 2 {
			x = max(0, (m.w-runewidth.StringWidth(l.s))/2)
		}
		cv.text(x, y+i, l.s, l.st, m.w-x)
	}
}

func (m *model) drawToolbar(cv *canvas, x0 int) {
	faint := style{faint: true}
	// ‹ Today ›
	cv.text(1, 0, "‹", style{bold: true}, 1)
	m.addHit(hit{x: 0, y: 0, w: 3, h: 1, kind: hitPrev})
	cv.text(3, 0, "Today", style{}, 5)
	m.addHit(hit{x: 3, y: 0, w: 5, h: 1, kind: hitToday})
	cv.text(9, 0, "›", style{bold: true}, 1)
	m.addHit(hit{x: 8, y: 0, w: 3, h: 1, kind: hitNext})

	// Day Week Month Year, in the middle
	total := 0
	for _, n := range viewNames {
		total += len(n) + 2
	}
	x := max(12, (m.w-total)/2)
	for i, n := range viewNames {
		st := style{}
		if viewKind(i) == m.view {
			st = style{bg: m.selBg(), bold: true}
		}
		cv.text(x, 0, " "+n+" ", st, len(n)+2)
		m.addHit(hit{x: x, y: 0, w: len(n) + 2, h: 1, kind: hitView, view: viewKind(i)})
		x += len(n) + 2
	}

	// search, on the right
	label := "⌕ Search"
	cv.text(m.w-runewidth.StringWidth(label)-1, 0, label, faint, 10)
	m.addHit(hit{x: m.w - 10, y: 0, w: 10, h: 1, kind: hitSearch})

	// The title of what is shown, big as Calendar's: "October 2026".
	title, sub := m.title()
	tx := x0 + 1
	n := cv.text(tx, 1, title, style{bold: true}, m.w-tx-1)
	if sub != "" {
		cv.text(tx+n+2, 1, sub, faint, m.w-tx-n-3)
	}
}

func (m *model) title() (string, string) {
	d := m.day
	switch m.view {
	case vDay:
		return d.Format("2 January 2006"), d.Format("Monday")
	case vWeek:
		s := m.weekStart(d)
		e := s.AddDate(0, 0, 6)
		_, wk := s.AddDate(0, 0, 3).ISOWeek()
		if s.Month() != e.Month() {
			if s.Year() != e.Year() {
				return s.Format("Jan 2006") + " – " + e.Format("Jan 2006"), fmt.Sprintf("Week %d", wk)
			}
			return s.Format("Jan") + " – " + e.Format("Jan 2006"), fmt.Sprintf("Week %d", wk)
		}
		return d.Format("January 2006"), fmt.Sprintf("Week %d", wk)
	case vMonth:
		return d.Format("January 2006"), ""
	}
	return d.Format("2006"), ""
}

func (m *model) drawStatus(cv *canvas) {
	y := m.h - 1
	left := ""
	st := style{faint: true}
	switch {
	case m.status != "":
		left, st = m.status, style{}
		if m.bad {
			st = style{fg: appleRed}
		}
	case m.syncing:
		left = "Syncing…"
	case m.offline:
		left = "Offline · as of " + m.lastSync().In(m.loc()).Format("15:04")
	case !m.lastSync().IsZero():
		left = "Synced " + m.lastSync().In(m.loc()).Format("15:04")
	}
	if m.store != nil && len(m.store.Outbox) > 0 {
		left += fmt.Sprintf(" · %d waiting to be sent", len(m.store.Outbox))
	}
	hints := m.hints()
	hw := runewidth.StringWidth(hints)
	cv.text(1, y, left, st, max(0, m.w-hw-4))
	if m.w-hw-1 > runewidth.StringWidth(left)+3 {
		cv.text(m.w-hw-1, y, hints, style{faint: true}, hw)
	}
}

// --- sidebar -------------------------------------------------------------------

func (m *model) drawSidebar(cv *canvas, x, y, w, h int) {
	ym := m.drawMiniMonth(cv, x+1, y, m.day, true)
	cy := ym
	if m.store == nil {
		return
	}
	account := "-"
	for i, c := range m.store.Calendars {
		if c.Account != account {
			// Each account's calendars under its name, as in Calendar.
			account = c.Account
			cy++
			if cy >= y+h {
				break
			}
			cv.text(x+1, cy, m.cfg.accountLabel(c.Account), style{faint: true, bold: true}, w-2)
			cy++
		}
		if cy >= y+h {
			break
		}
		mark := '■'
		if c.Hidden {
			mark = '□'
		}
		color := c.Color
		if color == "" {
			color = noCalColor
		}
		line := style{}
		if m.focusSide && i == m.sideSel {
			cv.fill(x, cy, w, 1, style{bg: m.selBg()})
			line.bg = m.selBg()
		}
		cv.set(x+1, cy, mark, style{fg: color, bg: line.bg})
		cv.text(x+3, cy, c.Name, line, w-4)
		m.addHit(hit{x: x, y: cy, w: w, h: 1, kind: hitCal, id: c.Href})
		cy++
	}
}

// drawMiniMonth draws a small month (21 wide) at x, y and returns the row
// below it. Today is in a red circle, the selected day marked.
func (m *model) drawMiniMonth(cv *canvas, x, y int, month time.Time, withTitle bool) int {
	first := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, m.loc())
	if withTitle {
		cv.text(x, y, first.Format("January 2006"), style{bold: true}, 21)
		y++
	}
	for i := 0; i < 7; i++ {
		wd := time.Weekday((int(m.cfg.WeekStart) + i) % 7)
		cv.text(x+i*3+1, y, wd.String()[:1], style{faint: true}, 1)
	}
	y++
	start := m.weekStart(first)
	today := startOfDay(m.now())
	busy := m.busyDays(first, first.AddDate(0, 1, 0))
	for wk := 0; wk < 6; wk++ {
		for i := 0; i < 7; i++ {
			d := start.AddDate(0, 0, wk*7+i)
			if d.Month() != first.Month() {
				continue
			}
			st := style{}
			switch {
			case d.Equal(today):
				st = style{bg: appleRed, fg: "#FFFFFF", bold: true}
			case d.Equal(m.day):
				st = style{bg: m.selBg(), bold: true}
			case busy[d.Day()]:
				st = style{bold: true}
			default:
				st = style{faint: d.Weekday() == time.Saturday || d.Weekday() == time.Sunday}
			}
			cv.text(x+i*3, y+wk, fmt.Sprintf("%2d", d.Day()), st, 2)
			m.addHit(hit{x: x + i*3, y: y + wk, w: 3, h: 1, kind: hitDay, day: d})
		}
		if start.AddDate(0, 0, (wk+1)*7).After(first.AddDate(0, 1, -1)) {
			return y + wk + 1
		}
	}
	return y + 6
}

// busyDays marks the days of [from, to) that have events.
func (m *model) busyDays(from, to time.Time) map[int]bool {
	busy := map[int]bool{}
	for _, e := range m.events(from, to) {
		for d := startOfDay(e.Start); d.Before(e.End) || d.Equal(startOfDay(e.Start)); d = d.AddDate(0, 0, 1) {
			if !d.Before(from) && d.Before(to) {
				busy[d.Day()] = true
			}
			if !d.Before(to) {
				break
			}
		}
	}
	return busy
}

// --- day and week ----------------------------------------------------------------

// drawDay is the day grid, with the selected event's details beside it
// when there is room, as in Calendar.
func (m *model) drawDay(cv *canvas, x, y, w, h int) {
	if w < 90 {
		m.drawGrid(cv, x, y, w, h, m.day, 1)
		return
	}
	gw := w * 3 / 5
	m.drawGrid(cv, x, y, gw, h, m.day, 1)
	for j := y; j < y+h; j++ {
		cv.set(x+gw, j, '│', style{fg: m.lineColor()})
	}
	if e, ok := m.selected(); ok {
		m.drawDetails(cv, x+gw+2, y+1, w-gw-3, h-2, e, style{})
	} else {
		cv.text(x+gw+2, y+1, "No event selected", style{faint: true}, w-gw-3)
	}
}

func (m *model) drawGrid(cv *canvas, x, y, w, h int, start time.Time, days int) {
	const gutter = 7
	colW := max(4, (w-gutter)/days)
	colX := func(i int) int { return x + gutter + i*colW }
	colWidth := func(i int) int {
		if i == days-1 {
			return w - gutter - i*colW
		}
		return colW
	}
	today := startOfDay(m.now())
	evs := m.events(start, start.AddDate(0, 0, days))
	line := style{fg: m.lineColor()}

	// Day headers: "Mon 12", today's date in red.
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i)
		cx := colX(i) + 1
		name := d.Format("Mon") + " "
		if colWidth(i) < 8 {
			name = d.Format("Mon")[:1] + " "
		}
		st := style{}
		if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
			st.faint = true
		}
		n := cv.text(cx, y, name, st, colWidth(i)-1)
		num := style{bold: d.Equal(m.day)}
		if d.Equal(today) {
			num = style{bg: appleRed, fg: "#FFFFFF", bold: true}
		}
		cv.text(cx+n, y, fmt.Sprintf("%d", d.Day()), num, colWidth(i)-1-n)
		m.addHit(hit{x: colX(i), y: y, w: colWidth(i), h: 1, kind: hitDay, day: d})
	}

	// The all-day strip.
	items, rows := stripLayout(evs, start, days)
	stripH := max(1, min(rows, 3))
	sy := y + 1
	cv.text(x, sy, "all-day", style{faint: true}, gutter)
	more := make([]int, days)
	for _, it := range items {
		if rows > 3 && it.Row >= 2 {
			for d := it.From; d <= it.To; d++ {
				more[d]++
			}
			continue
		}
		bx := colX(it.From) + 1
		bw := colX(it.To) + colWidth(it.To) - bx - 1
		block, bar := m.eventStyle(it.Calendar, it.ID == m.sel)
		cv.fill(bx, sy+it.Row, bw, 1, block)
		cv.set(bx, sy+it.Row, '▎', bar)
		cv.text(bx+1, sy+it.Row, it.Title, block, bw-1)
		m.addHit(hit{x: bx, y: sy + it.Row, w: bw, h: 1, kind: hitEvent, id: it.ID, day: start.AddDate(0, 0, it.From)})
	}
	for d, n := range more {
		if n > 0 {
			cv.text(colX(d)+1, sy+2, fmt.Sprintf("+%d more", n), style{faint: true}, colWidth(d)-1)
		}
	}

	// The hour grid, two rows an hour.
	gy := sy + stripH + 1
	for i := x; i < x+w; i++ {
		cv.set(i, gy-1, '─', line)
	}
	gh := y + h - gy
	if gh < 2 {
		return
	}
	m.keepInView(evs, start, days, gh)
	m.scroll = max(0, min(m.scroll, 48-gh))
	for r := 0; r < gh; r++ {
		slot := m.scroll + r
		if slot >= 48 {
			break
		}
		if slot%2 == 0 {
			cv.text(x, gy+r, fmt.Sprintf("%02d:00", slot/2), style{faint: true}, gutter-1)
			for i := x + gutter; i < x+w; i++ {
				cv.set(i, gy+r, '┈', line)
			}
		}
		for i := 0; i < days; i++ {
			cv.set(colX(i), gy+r, '│', line)
			d := start.AddDate(0, 0, i)
			if d.Equal(m.day) && slot == m.slot {
				cv.fill(colX(i)+1, gy+r, colWidth(i)-1, 1, style{bg: m.selBg()})
			}
			m.addHit(hit{x: colX(i) + 1, y: gy + r, w: colWidth(i) - 1, h: 1, kind: hitSlot, day: d, slot: slot})
		}
	}

	// The events, side by side where they overlap.
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i)
		for _, p := range dayLayout(evs, d) {
			inner := colWidth(i) - 1
			laneW := max(1, inner/p.Lanes)
			bx := colX(i) + 1 + p.Lane*laneW
			bw := laneW
			if p.Lane == p.Lanes-1 {
				bw = colX(i) + colWidth(i) - bx
			}
			if p.Lanes > 1 && p.Lane < p.Lanes-1 {
				bw-- // a gap between neighbours
			}
			top, bottom := max(p.Row, m.scroll), min(p.Row+p.Rows, m.scroll+gh)
			if bw < 1 || top >= bottom {
				continue
			}
			by, bh := gy+top-m.scroll, bottom-top
			block, bar := m.eventStyle(p.Calendar, p.ID == m.sel)
			cv.fill(bx, by, bw, bh, block)
			for j := 0; j < bh; j++ {
				cv.set(bx, by+j, '▎', bar)
			}
			title := block
			title.bold = true
			if bh == 1 {
				// The title first; its time after it when there is room.
				n := cv.text(bx+1, by, p.Title, title, bw-1)
				if rest := bw - 1 - n; rest >= 7 {
					cv.text(bx+1+n+1, by, p.Start.Format("15:04"), block, rest-1)
				}
			} else {
				cv.text(bx+1, by, p.Title, title, bw-1)
				sub := p.Start.Format("15:04")
				if p.Location != "" {
					sub += " · " + p.Location
				}
				cv.text(bx+1, by+1, sub, block, bw-1)
				if bh > 2 && p.Location != "" && bw > 12 {
					cv.text(bx+1, by+1, p.Start.Format("15:04"), block, bw-1)
					cv.fill(bx+6, by+1, bw-6, 1, block)
					cv.text(bx+1, by+2, p.Location, block, bw-1)
				}
			}
			m.addHit(hit{x: bx, y: by, w: bw, h: bh, kind: hitEvent, id: p.ID, day: d})
		}
	}

	// The red line at the current time, over everything, as in Calendar.
	now := m.now()
	if i := dayIndex(start, now); i >= 0 && i < days {
		row := (now.Hour()*60+now.Minute())/slotMinutes - m.scroll
		if row >= 0 && row < gh {
			for k := colX(i) + 1; k < colX(i)+colWidth(i); k++ {
				c := cv.at(k, gy+row)
				r := '─'
				if k == colX(i)+1 {
					r = '●'
				}
				cv.set(k, gy+row, r, style{fg: appleRed, bg: c.st.bg})
			}
			cv.fill(x, gy+row, gutter-1, 1, style{})
			cv.text(x, gy+row, now.Format("15:04"), style{fg: appleRed, bold: true}, gutter-1)
		}
	}
}

// keepInView scrolls the grid to the selection (or the working day) when
// asked to follow it.
func (m *model) keepInView(evs []Event, start time.Time, days, gh int) {
	if !m.follow {
		return
	}
	target := -1
	if m.sel != "" {
		for _, e := range evs {
			if e.ID == m.sel && !inStrip(e) {
				target = minutesInto(startOfDay(e.Start), e.Start) / slotMinutes
			}
		}
	} else if m.slot >= 0 {
		target = m.slot
	}
	if target < 0 {
		// The working day; today, the hour now if that is later.
		target = m.cfg.DayStart * 2
		if i := dayIndex(start, m.now()); i >= 0 && i < days {
			n := m.now()
			if s := (n.Hour()*60+n.Minute())/slotMinutes - 2; s > target+gh-4 {
				target = s
			}
		}
		m.scroll = target
		return
	}
	if target < m.scroll || target >= m.scroll+gh-1 {
		m.scroll = max(0, target-2)
	}
}

// --- month -----------------------------------------------------------------------

func (m *model) drawMonth(cv *canvas, x, y, w, h int) {
	first := time.Date(m.day.Year(), m.day.Month(), 1, 0, 0, 0, 0, m.loc())
	start := m.weekStart(first)
	weeks := 6
	if start.AddDate(0, 0, 35).After(first.AddDate(0, 1, -1)) {
		weeks = 5
	}
	colW := max(6, w/7)
	colX := func(i int) int { return x + i*colW }
	colWidth := func(i int) int {
		if i == 6 {
			return w - 6*colW
		}
		return colW
	}
	line := style{fg: m.lineColor()}
	for i := 0; i < 7; i++ {
		wd := time.Weekday((int(m.cfg.WeekStart) + i) % 7)
		cv.textRight(colX(i), y, colWidth(i)-1, wd.String()[:3], style{faint: true})
	}
	cellH := max(3, (h-1)/weeks)
	today := startOfDay(m.now())
	evs := m.events(start, start.AddDate(0, 0, weeks*7))
	for wk := 0; wk < weeks; wk++ {
		cy := y + 1 + wk*cellH
		ch := cellH
		if wk == weeks-1 {
			ch = y + h - cy
		}
		for k := x; k < x+w; k++ {
			cv.set(k, cy, '─', line)
		}
		for i := 0; i < 7; i++ {
			d := start.AddDate(0, 0, wk*7+i)
			cx, cw := colX(i), colWidth(i)
			if i > 0 {
				for j := cy; j < cy+ch; j++ {
					cv.set(cx, j, '│', line)
				}
				cv.set(cx, cy, '┼', line)
			}
			if d.Equal(m.day) {
				cv.fill(cx+1, cy+1, cw-1, ch-1, style{bg: m.selBg()})
			}
			label := fmt.Sprintf(" %d ", d.Day())
			if d.Day() == 1 {
				label = " " + d.Format("Jan 2") + " "
			}
			ns := style{}
			switch {
			case d.Equal(today):
				ns = style{bg: appleRed, fg: "#FFFFFF", bold: true}
			case d.Month() != first.Month():
				ns = style{faint: true}
			}
			cv.textRight(cx, cy, cw, label, ns)
			m.addHit(hit{x: cx, y: cy, w: cw, h: ch, kind: hitDay, day: d})

			// The day's events: all-day first as bars, then "● 09:00 Title".
			var dayEvs []Event
			for _, e := range evs {
				if e.Start.Before(d.AddDate(0, 0, 1)) && (e.End.After(d) || e.Start.Equal(d)) {
					dayEvs = append(dayEvs, e)
				}
			}
			room := ch - 1
			for k, e := range dayEvs {
				ey := cy + 1 + k
				if k == room-1 && len(dayEvs) > room {
					cv.text(cx+2, ey, fmt.Sprintf("%d more…", len(dayEvs)-k), style{faint: true}, cw-2)
					break
				}
				if k >= room {
					break
				}
				sel := e.ID == m.sel
				if inStrip(e) {
					block, _ := m.eventStyle(e.Calendar, sel)
					cv.fill(cx+1, ey, cw-1, 1, block)
					if !e.Start.Before(d) || d.Equal(start.AddDate(0, 0, wk*7)) {
						cv.text(cx+2, ey, e.Title, block, cw-3)
					}
				} else {
					st := style{}
					if sel {
						st, _ = m.eventStyle(e.Calendar, true)
						cv.fill(cx+1, ey, cw-1, 1, st)
					} else if d.Equal(m.day) {
						st.bg = m.selBg()
					}
					cv.set(cx+2, ey, '●', style{fg: m.calColor(e.Calendar), bg: st.bg})
					n := 0
					if cw-5-6 >= min(runewidth.StringWidth(e.Title), 12) { // the title first; the time when there is room
						n = cv.text(cx+4, ey, e.Start.Format("15:04")+" ", style{faint: !sel, fg: st.fg, bg: st.bg}, cw-5)
					}
					cv.text(cx+4+n, ey, e.Title, st, cw-5-n)
				}
				m.addHit(hit{x: cx + 1, y: ey, w: cw - 1, h: 1, kind: hitEvent, id: e.ID, day: d})
			}
		}
	}
}

// --- year ------------------------------------------------------------------------

func (m *model) drawYear(cv *canvas, x, y, w, h int) {
	cols := max(1, min(4, w/24))
	rows := (12 + cols - 1) / cols
	cellH := max(8, h/rows)
	for i := 0; i < 12; i++ {
		mx := x + 2 + (i%cols)*((w-2)/cols)
		my := y + (i/cols)*cellH
		if my+8 > y+h {
			continue
		}
		month := time.Date(m.day.Year(), time.Month(i+1), 1, 0, 0, 0, 0, m.loc())
		st := style{bold: true}
		if month.Month() == m.now().Month() && month.Year() == m.now().Year() {
			st.fg = appleRed
		}
		cv.text(mx, my, month.Format("January"), st, 21)
		m.drawMiniMonth(cv, mx, my+1, month, false)
	}
}

// --- popovers --------------------------------------------------------------------

// popupBox draws a framed box in the middle and returns its inside.
func (m *model) popupBox(cv *canvas, w, h int) (x, y, iw, ih int) {
	w, h = min(w, m.w-2), min(h, m.h-2)
	x, y = (m.w-w)/2, max(1, (m.h-h)/2)
	inside := style{bg: m.popBg()}
	cv.box(x, y, w, h, style{fg: m.lineColor(), bg: m.popBg()}, inside)
	m.addHit(hit{x: x, y: y, w: w, h: h, kind: hitPopup})
	return x + 2, y + 1, w - 4, h - 2
}

func (m *model) drawDetailPopup(cv *canvas) {
	lines := m.detailLines(m.detail, 52)
	x, y, iw, _ := m.popupBox(cv, 56, len(lines)+4)
	m.paintLines(cv, x, y, iw, lines, style{bg: m.popBg()})
	cv.text(x, y+len(lines)+1, "e edit   x delete   esc close", style{faint: true, bg: m.popBg()}, iw)
}

func (m *model) drawDetails(cv *canvas, x, y, w, h int, e Event, base style) {
	lines := m.detailLines(e, w)
	m.paintLines(cv, x, y, w, lines[:min(len(lines), h)], base)
}

type styledLine struct {
	s     string
	st    style
	color string // a ● in this colour first
}

func (m *model) detailLines(e Event, w int) []styledLine {
	var out []styledLine
	for _, l := range wrap(e.Title, w) {
		out = append(out, styledLine{s: l, st: style{bold: true}})
	}
	if e.Location != "" {
		for _, l := range wrap(e.Location, w) {
			out = append(out, styledLine{s: l, st: style{faint: true}})
		}
	}
	out = append(out, styledLine{})
	if e.AllDay {
		out = append(out, styledLine{s: describeWhen(e)}, styledLine{s: "all-day"})
	} else {
		out = append(out, styledLine{s: e.Start.Format("Monday 2 January 2006")},
			styledLine{s: e.Start.Format("15:04") + " to " + e.End.Format("15:04")})
		if !startOfDay(e.Start).Equal(startOfDay(e.End.Add(-time.Second))) {
			out[len(out)-1].s = e.Start.Format("15:04") + " to " + e.End.Format("Mon 2 Jan 15:04")
		}
	}
	if e.Repeats {
		out = append(out, styledLine{s: "Repeats", st: style{faint: true}})
	}
	out = append(out, styledLine{})
	if c := m.calendar(e.Calendar); c != nil {
		out = append(out, styledLine{s: c.Name, color: m.calColor(e.Calendar)})
	}
	for _, a := range e.Alerts {
		out = append(out, styledLine{s: "Alert " + alertText(a), st: style{faint: true}})
	}
	if e.Notes != "" {
		out = append(out, styledLine{})
		for _, l := range wrap(e.Notes, w) {
			out = append(out, styledLine{s: l})
		}
	}
	return out
}

func (m *model) paintLines(cv *canvas, x, y, w int, lines []styledLine, base style) {
	for i, l := range lines {
		st := l.st
		st.bg = base.bg
		if l.color != "" {
			cv.set(x, y+i, '●', style{fg: l.color, bg: base.bg})
			cv.text(x+2, y+i, l.s, st, w-2)
			continue
		}
		cv.text(x, y+i, l.s, st, w)
	}
}

func (m *model) drawConfirm(cv *canvas) {
	c := m.confirm
	lines := wrap(c.text, 48)
	x, y, iw, _ := m.popupBox(cv, 54, len(lines)+len(c.options)+4)
	bg := style{bg: m.popBg()}
	for i, l := range lines {
		cv.text(x, y+i, l, style{bold: true, bg: m.popBg()}, iw)
	}
	for i, o := range c.options {
		k, label, _ := strings.Cut(o, " ")
		yy := y + len(lines) + 1 + i
		n := cv.text(x, yy, k, style{bold: true, bg: m.popBg()}, iw)
		cv.text(x+n+2, yy, label, bg, iw-n-2)
	}
}

// hints are the keys that matter where the user is, for the status bar.
func (m *model) hints() string {
	if m.focusSide {
		return "↑↓ choose  space show/hide  tab back  ? keys"
	}
	switch m.view {
	case vMonth:
		return "←→↑↓ day  enter events  n new  : command  ? keys"
	case vYear:
		return "←→↑↓ day  enter month  : command  ? keys"
	}
	return "↑↓ event  enter open  n new  / search  : command  ? keys"
}

// helpLines is everything the window does, keys and commands.
func helpLines() [][2]string {
	return [][2]string{
		{"#", "Moving"},
		{"1 2 3 4", "Day, Week, Month, Year (also d w m y)"},
		{"t", "today"},
		{"← → / h l", "the previous / next day"},
		{"↑ ↓ / k j", "the previous / next event of the day (a week in month and year)"},
		{"[ ] / pgup pgdn", "the previous / next day, week, month or year (also H L)"},
		{"ctrl-u ctrl-d", "scroll the hours up / down (also K J)"},
		{"g", "go to a day: g fri, g oct 12, g 2027-01-01"},
		{"esc", "clear the selection; close a box"},
		{"", ""},
		{"#", "Events"},
		{"enter", "open the selected event (month: the day's events; year: the month)"},
		{"n", "new event at the selected time (in month: an all-day one)"},
		{"e", "edit the selected event"},
		{"x / delete", "delete it (asks; a repeat: only this one or all)"},
		{"/", "search titles, places and notes"},
		{"", ""},
		{"#", "In the form"},
		{"tab ↓ / ↑", "next / previous field"},
		{"space ← →", "change a choice (repeat, calendar, alert, all-day)"},
		{"enter", "save; esc cancels"},
		{"", "dates as they are said: tomorrow 10:00, fri 2pm, oct 12, in 2 hours"},
		{"", "the end as a time (11:00) or a length (45m, 1h30m)"},
		{"", ""},
		{"#", "Calendars"},
		{"tab", "to the calendar list: ↑↓ choose, space shows or hides one"},
		{"r", "sync with iCloud now (it also syncs every minute)"},
		{"?", "this help"},
		{"q", "quit"},
		{"", ""},
		{"#", "Commands (: as in vim; a menu offers what fits: tab or ↑↓ choose, enter takes)"},
		{":add TITLE --at WHEN", "add an event (--for --until --cal --where --alert --repeat)"},
		{":edit [EVENT] OPTIONS", "change an event, by name (the menu lists them) or the selected one"},
		{":delete [EVENT] [--all]", "delete an event, by name or the selected one"},
		{":open EVENT", "go to an event and open it"},
		{":goto WHEN", "go to a day (also :today, :day, :week, :month, :year)"},
		{":new [TITLE]", "the form for a new event"},
		{":search TEXT", "search"},
		{":agenda [--days N]", "the coming days as a list (also :next, :calendars)"},
		{":hide / :unhide NAME", "hide or show a calendar"},
		{":login [icloud|google]", "add an account; :accounts lists them"},
		{":set KEY VALUE", "a setting: week_start, day_start, default_alert ..."},
		{":sync", "sync now"},
		{":help COMMAND", "one command's options, e.g. :help add"},
		{":q", "quit"},
		{"", ""},
		{"#", "Mouse"},
		{"click", "select; double-click opens (an empty hour: a new event)"},
		{"wheel", "scroll the hours, or page through months and years"},
		{"", ""},
		{"#", "In the terminal"},
		{"caltui help", "every command; caltui help add (or add --help) for one"},
	}
}

func (m *model) drawHelp(cv *canvas) {
	lines := helpLines()
	h := min(len(lines)+4, m.h-2)
	x, y, iw, ih := m.popupBox(cv, 84, h)
	bg := m.popBg()
	cv.text(x, y, "caltui keys and commands", style{bold: true, bg: bg}, iw)
	cv.textRight(x, y, iw, "↑↓ scroll  esc close", style{faint: true, bg: bg})
	room := ih - 2
	m.helpTop = max(0, min(m.helpTop, len(lines)-room))
	for i, l := range lines[m.helpTop:min(len(lines), m.helpTop+room)] {
		ly := y + 2 + i
		if l[0] == "#" {
			cv.text(x, ly, l[1], style{bold: true, fg: appleRed, bg: bg}, iw)
			continue
		}
		cv.text(x, ly, l[0], style{bold: true, bg: bg}, 22)
		cv.text(x+23, ly, l[1], style{bg: bg}, iw-23)
	}
	if m.helpTop+room < len(lines) {
		cv.textRight(x, y+ih-1, iw, "more ↓", style{faint: true, bg: bg})
	}
}

func (m *model) drawOutput(cv *canvas) {
	o := m.output
	w := 20
	for _, l := range o.lines {
		w = max(w, runewidth.StringWidth(l)+4)
	}
	x, y, iw, ih := m.popupBox(cv, min(w, m.w-2), min(len(o.lines)+4, m.h-2))
	bg := m.popBg()
	cv.text(x, y, o.title, style{bold: true, bg: bg}, iw)
	room := ih - 2
	o.top = max(0, min(o.top, len(o.lines)-room))
	for i, l := range o.lines[o.top:min(len(o.lines), o.top+room)] {
		cv.text(x, y+2+i, l, style{bg: bg}, iw)
	}
	if o.top+room < len(o.lines) {
		cv.textRight(x, y+ih-1, iw, "more ↓", style{faint: true, bg: bg})
	}
}

func (m *model) drawDayList(cv *canvas) {
	st := m.dayList
	x, y, iw, _ := m.popupBox(cv, 60, min(len(st.events)+5, m.h-2))
	bg := m.popBg()
	cv.text(x, y, m.day.Format("Monday 2 January"), style{bold: true, bg: bg}, iw)
	for i, e := range st.events {
		ly := y + 2 + i
		if ly >= y+2+(m.h-8) {
			break
		}
		rs := style{bg: bg}
		if i == st.sel {
			rs.bg = m.selBg()
			cv.fill(x-1, ly, iw+2, 1, rs)
		}
		cv.set(x, ly, '●', style{fg: m.calColor(e.Calendar), bg: rs.bg})
		when := "all-day"
		if !e.AllDay {
			when = e.Start.Format("15:04")
		}
		cv.text(x+2, ly, when, style{faint: true, bg: rs.bg}, 8)
		cv.text(x+10, ly, e.Title, style{bold: i == st.sel, bg: rs.bg}, iw-10)
		m.addHit(hit{x: x - 1, y: ly, w: iw + 2, h: 1, kind: hitEvent, id: e.ID, day: m.day})
	}
	cv.text(x, y+len(st.events)+3-1, "↑↓ choose  enter open  e edit  x delete  n new", style{faint: true, bg: bg}, iw)
}

// drawCmdline is vim's command line: ":" and the text on the last row,
// what the command takes above it, and above that the suggestions for the
// word being typed.
func (m *model) drawCmdline(cv *canvas) {
	c := m.cmd
	y := m.h - 1
	bg := m.popBg()
	cv.fill(0, y, m.w, 1, style{})
	hint := c.hint
	if hint == "" && c.text == "" {
		hint = m.cmdHint("")
	}
	top := y
	if hint != "" {
		top--
		cv.fill(0, top, m.w, 1, style{bg: bg})
		cv.text(1, top, hint, style{faint: true, bg: bg}, m.w-2)
	}
	if n := len(c.menu); n > 0 {
		rows := min(n, 8, max(1, top-3))
		first := 0
		if c.msel >= rows {
			first = c.msel - rows + 1
		}
		mw := 0
		for _, sg := range c.menu {
			w := runewidth.StringWidth(sg.label) + 2
			if sg.color != "" {
				w += 2
			}
			if sg.detail != "" {
				w += runewidth.StringWidth(sg.detail) + 3
			}
			mw = max(mw, w)
		}
		mw = min(max(mw, 24), m.w-2)
		mx := min(1+c.from, m.w-mw)
		for k := 0; k < rows; k++ {
			idx := first + k
			sg := c.menu[idx]
			ly := top - rows + k
			st := style{bg: bg}
			if idx == c.msel {
				st = style{bg: m.selBg(), bold: true}
			}
			cv.fill(mx, ly, mw, 1, st)
			x := mx + 1
			if sg.color != "" {
				cv.set(x, ly, '●', style{fg: sg.color, bg: st.bg})
				x += 2
			}
			n := cv.text(x, ly, sg.label, st, mw-(x-mx)-1)
			if sg.detail != "" {
				cv.text(x+n+2, ly, sg.detail, style{faint: true, bg: st.bg}, mw-(x-mx)-n-3)
			}
		}
		if n > rows {
			cv.textRight(mx, top-rows-1, mw, fmt.Sprintf(" %d of %d ", min(n, first+rows), n), style{faint: true, bg: bg})
		}
	}
	cv.set(0, y, ':', style{bold: true})
	r := []rune(c.text)
	start := max(0, c.cursor-(m.w-3))
	cv.text(1, y, string(r[start:]), style{}, m.w-2)
	cx := 1 + runewidth.StringWidth(string(r[start:c.cursor]))
	ch := ' '
	if c.cursor < len(r) {
		ch = r[c.cursor]
	}
	cv.set(min(cx, m.w-1), y, ch, style{bg: "#C7C7CC", fg: "#000000"})
}

func (m *model) drawSearch(cv *canvas) {
	st := m.search
	w := min(70, m.w-4)
	n := min(len(st.results), max(1, m.h-10))
	x, y, iw, _ := m.popupBox(cv, w, n+5)
	bg := style{bg: m.popBg()}
	k := cv.text(x, y, "⌕ ", style{faint: true, bg: m.popBg()}, 2)
	q := cv.text(x+k, y, st.query, style{bold: true, bg: m.popBg()}, iw-k-1)
	cv.set(x+k+q, y, '▏', bg)
	if st.query != "" && len(st.results) == 0 {
		cv.text(x, y+2, "Nothing found", style{faint: true, bg: m.popBg()}, iw)
	}
	for i, e := range st.results[:n] {
		ry := y + 2 + i
		rs := bg
		if i == st.sel {
			rs = style{bg: m.selBg()}
			cv.fill(x-1, ry, iw+2, 1, rs)
		}
		cv.set(x, ry, '●', style{fg: m.calColor(e.Calendar), bg: rs.bg})
		when := e.Start.Format("Mon 2 Jan 2006")
		if !e.AllDay {
			when += e.Start.Format("  15:04")
		}
		wn := cv.text(x+2, ry, when, style{faint: true, bg: rs.bg}, 24)
		cv.text(x+2+wn+2, ry, e.Title, style{bold: i == st.sel, bg: rs.bg}, iw-wn-4)
		m.addHit(hit{x: x - 1, y: ry, w: iw + 2, h: 1, kind: hitEvent, id: e.ID, day: e.Start, slot: i})
	}
	cv.text(x, y+n+3-1, "↑↓ choose   enter go   esc close", style{faint: true, bg: m.popBg()}, iw)
}

func (m *model) drawForm(cv *canvas) {
	f := m.form
	title := "New Event"
	if f.editing != nil {
		title = "Edit Event"
	}
	x, y, iw, _ := m.popupBox(cv, 66, len(f.fields)+7)
	bg := m.popBg()
	cv.text(x, y, title, style{bold: true, bg: bg}, iw)
	const lw = 10
	now := m.now()
	for i, fl := range f.fields {
		fy := y + 2 + i
		focused := i == f.focus
		ls := style{faint: !focused, bold: focused, bg: bg}
		cv.text(x, fy, fl.label, ls, lw)
		vx, vw := x+lw+1, iw-lw-1
		fs := style{bg: bg}
		if focused {
			fs.bg = m.selBg()
			cv.fill(vx, fy, vw, 1, fs)
		}
		switch fl.kind {
		case fText, fWhen:
			val := fl.input.Value()
			if val == "" && !focused {
				cv.text(vx, fy, fl.input.Placeholder, style{faint: true, bg: fs.bg}, vw)
			} else {
				n := cv.text(vx, fy, val, fs, vw-1)
				if focused {
					cv.set(vx+n, fy, '▏', fs)
				}
			}
			if fl.kind == fWhen && !focused {
				if s, e, err := f.times(now); err == nil {
					hint := s.Format("Mon 2 Jan 15:04")
					if i == ffEnd {
						hint = e.Format("Mon 2 Jan 15:04")
						if f.fields[ffAllDay].on {
							hint = e.AddDate(0, 0, -1).Format("Mon 2 Jan")
						}
					} else if f.fields[ffAllDay].on {
						hint = s.Format("Mon 2 Jan")
					}
					cv.textRight(vx, fy, vw, hint, style{faint: true, bg: fs.bg})
				}
			}
		case fToggle:
			mark := "[ ]"
			if fl.on {
				mark = "[x]"
			}
			cv.text(vx, fy, mark, fs, vw)
		case fChoice:
			if len(fl.choices) == 0 {
				continue
			}
			val := fl.choices[fl.choice]
			n := 0
			if i == ffCal {
				cv.set(vx, fy, '●', style{fg: m.calColor(f.calHrefs[fl.choice]), bg: fs.bg})
				n = 2
			}
			n += cv.text(vx+n, fy, val, fs, vw-n)
			if focused {
				cv.text(vx+n+2, fy, "‹ space ›", style{faint: true, bg: fs.bg}, vw-n-2)
			}
		}
	}
	foot := "enter save   tab next   esc cancel"
	st := style{faint: true, bg: bg}
	if f.err != "" {
		foot, st = f.err, style{fg: appleRed, bg: bg}
	}
	cv.text(x, y+len(f.fields)+3, foot, st, iw)
}

// wrap breaks s into lines of at most w cells.
func wrap(s string, w int) []string {
	var out []string
	for _, para := range strings.Split(strings.TrimSpace(s), "\n") {
		line := ""
		for _, word := range strings.Fields(para) {
			for runewidth.StringWidth(word) > w {
				cut := runewidth.Truncate(word, w, "")
				if line != "" {
					out = append(out, line)
					line = ""
				}
				out = append(out, cut)
				word = word[len(cut):]
			}
			switch {
			case line == "":
				line = word
			case runewidth.StringWidth(line)+1+runewidth.StringWidth(word) <= w:
				line += " " + word
			default:
				out = append(out, line)
				line = word
			}
		}
		out = append(out, line)
	}
	return out
}

// --- mouse -----------------------------------------------------------------------

func (m *model) mouse(msg tea.MouseMsg) tea.Cmd {
	if !m.loggedIn {
		return nil
	}
	switch msg.Button {
	case tea.MouseButtonWheelUp, tea.MouseButtonWheelDown:
		if msg.Action != tea.MouseActionPress || m.popup != popNone {
			return nil
		}
		n := 1
		if msg.Button == tea.MouseButtonWheelUp {
			n = -1
		}
		if m.view == vDay || m.view == vWeek {
			m.scroll += 2 * n
		} else {
			m.page(n)
		}
		return nil
	case tea.MouseButtonLeft:
		if msg.Action != tea.MouseActionPress {
			return nil
		}
	default:
		return nil
	}
	var h *hit
	for i := len(*m.hits) - 1; i >= 0; i-- {
		c := &(*m.hits)[i]
		if msg.X >= c.x && msg.X < c.x+c.w && msg.Y >= c.y && msg.Y < c.y+c.h {
			h = c
			break
		}
	}
	if h == nil {
		if m.popup != popNone && m.popup != popForm {
			m.popup = popNone
		}
		return nil
	}
	key := fmt.Sprintf("%d|%s|%s|%d", h.kind, h.id, h.day.Format("20060102"), h.slot)
	double := m.lastClick.key == key && time.Since(m.lastClick.at) < 400*time.Millisecond
	m.lastClick = click{at: time.Now(), key: key}

	if m.popup == popSearch && h.kind == hitEvent {
		m.search.sel = h.slot
		return m.searchKey(tea.KeyMsg{Type: tea.KeyEnter})
	}
	if m.popup != popNone {
		if h.kind != hitPopup {
			if m.popup != popForm {
				m.popup = popNone
			}
		}
		return nil
	}
	switch h.kind {
	case hitPrev:
		m.page(-1)
	case hitNext:
		m.page(1)
	case hitToday:
		m.today()
	case hitView:
		m.view = h.view
		m.follow = true
	case hitSearch:
		m.openSearch()
	case hitCal:
		return m.toggleCalendar(h.id)
	case hitDay:
		m.setDay(h.day)
		m.slot = -1
		if double {
			if m.view == vYear {
				m.view = vMonth
			} else {
				m.view = vDay
				m.follow = true
			}
		}
	case hitSlot:
		m.setDay(h.day)
		m.sel, m.slot = "", h.slot
		if double {
			m.newEvent()
		}
	case hitEvent:
		m.setDay(h.day)
		m.sel, m.slot = h.id, -1
		if double {
			return m.enter()
		}
	}
	return nil
}
