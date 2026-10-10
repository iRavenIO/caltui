package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	ical "github.com/emersion/go-ical"
)

// The new and edit form, like Calendar's event popover: title, start and
// end typed as they are said, all-day, repeat, calendar, place, alert and
// notes. Enter saves, tab moves, esc cancels.

type fieldKind int

const (
	fText fieldKind = iota
	fWhen
	fChoice
	fToggle
)

type formField struct {
	label   string
	kind    fieldKind
	input   textinput.Model
	choices []string
	choice  int
	on      bool
	locked  bool // shown, not changeable (the calendar of one occurrence)
}

type eventForm struct {
	editing  *Event // nil for a new event
	fields   []*formField
	focus    int
	err      string
	calHrefs []string
	alertMin []int // minutes for each alert choice; alertKeep for "as it is"
	repeatV  []string
}

const (
	ffTitle = iota
	ffStart
	ffEnd
	ffAllDay
	ffRepeat
	ffCal
	ffWhere
	ffAlert
	ffNotes
)

func textField(label, value, placeholder string) *formField {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = placeholder
	in.CharLimit = 500
	in.SetValue(value)
	in.CursorEnd()
	return &formField{label: label, kind: fText, input: in}
}

func baseForm(m *model) *eventForm {
	f := &eventForm{}
	f.fields = []*formField{
		textField("Title", "", "New Event"),
		textField("Starts", "", "tomorrow 10:00"),
		textField("Ends", "", "11:00, or 1h"),
		{label: "All-day", kind: fToggle},
		{label: "Repeat", kind: fChoice, choices: []string{"Never", "Every day", "Every week", "Every month", "Every year"}},
		{label: "Calendar", kind: fChoice},
		textField("Location", "", "Add location"),
		{label: "Alert", kind: fChoice},
		textField("Notes", "", "Add notes"),
	}
	f.fields[ffStart].kind, f.fields[ffEnd].kind = fWhen, fWhen
	f.repeatV = []string{"", "daily", "weekly", "monthly", "yearly"}
	if m.store != nil {
		for _, c := range m.store.Calendars {
			f.fields[ffCal].choices = append(f.fields[ffCal].choices, c.Name)
			f.calHrefs = append(f.calHrefs, c.Href)
		}
	}
	f.fields[ffAlert].choices = []string{"None", "At time of event", "5 minutes before", "10 minutes before",
		"15 minutes before", "30 minutes before", "1 hour before", "2 hours before", "1 day before", "2 days before"}
	f.alertMin = []int{alertNone, 0, 5, 10, 15, 30, 60, 120, 24 * 60, 2 * 24 * 60}
	f.fields[ffTitle].input.Focus()
	return f
}

func (f *eventForm) setAlert(min int) {
	for i, v := range f.alertMin {
		if v == min {
			f.fields[ffAlert].choice = i
			return
		}
	}
	f.fields[ffAlert].choices = append(f.fields[ffAlert].choices, strings.ToUpper(alertText(min)[:1])+alertText(min)[1:])
	f.alertMin = append(f.alertMin, min)
	f.fields[ffAlert].choice = len(f.alertMin) - 1
}

func formatWhen(t time.Time, allDay bool) string {
	if allDay {
		return t.Format("2006-01-02")
	}
	return t.Format("2006-01-02 15:04")
}

func newForm(m *model, start time.Time, allDay bool) *eventForm {
	f := baseForm(m)
	end := start.Add(time.Hour)
	if allDay {
		end = start
	}
	f.fields[ffStart].input.SetValue(formatWhen(start, allDay))
	f.fields[ffEnd].input.SetValue(formatWhen(end, allDay))
	f.fields[ffAllDay].on = allDay
	cal := 0
	if m.cfg.DefaultCalendar != "" {
		for i, name := range f.fields[ffCal].choices {
			if strings.EqualFold(name, m.cfg.DefaultCalendar) {
				cal = i
			}
		}
	} else if c := m.calendar(m.lastCalendar()); c != nil {
		for i, h := range f.calHrefs {
			if h == c.Href {
				cal = i
			}
		}
	}
	f.fields[ffCal].choice = cal
	f.setAlert(m.cfg.DefaultAlert)
	return f
}

// lastCalendar is the selected event's calendar, a good guess for a new one.
func (m *model) lastCalendar() string {
	if e, ok := m.selected(); ok {
		return e.Calendar
	}
	return ""
}

func editForm(m *model, e Event) *eventForm {
	f := baseForm(m)
	f.editing = &e
	f.fields[ffTitle].input.SetValue(e.Title)
	f.fields[ffTitle].input.CursorEnd()
	end := e.End
	if e.AllDay {
		end = e.End.AddDate(0, 0, -1) // shown inclusive, as Calendar does
	}
	f.fields[ffStart].input.SetValue(formatWhen(e.Start, e.AllDay))
	f.fields[ffEnd].input.SetValue(formatWhen(end, e.AllDay))
	f.fields[ffAllDay].on = e.AllDay
	f.fields[ffWhere].input.SetValue(e.Location)
	f.fields[ffNotes].input.SetValue(e.Notes)
	for i, h := range f.calHrefs {
		if h == e.Calendar {
			f.fields[ffCal].choice = i
		}
	}
	if len(e.Alerts) > 0 {
		f.setAlert(e.Alerts[0])
	}
	if len(e.Alerts) > 1 {
		f.fields[ffAlert].choices = append(f.fields[ffAlert].choices, fmt.Sprintf("As it is (%d alerts)", len(e.Alerts)))
		f.alertMin = append(f.alertMin, alertKeep)
		f.fields[ffAlert].choice = len(f.alertMin) - 1
	}
	if e.Repeats {
		rule := m.ruleOf(e)
		known := map[string]int{"FREQ=DAILY": 1, "FREQ=WEEKLY": 2, "FREQ=MONTHLY": 3, "FREQ=YEARLY": 4}
		if i, ok := known[strings.TrimSuffix(strings.ReplaceAll(rule, ";INTERVAL=1", ""), ";")]; ok {
			f.fields[ffRepeat].choice = i
		} else {
			f.fields[ffRepeat].choices = append(f.fields[ffRepeat].choices, "Custom (as it is)")
			f.repeatV = append(f.repeatV, repeatKeep)
			f.fields[ffRepeat].choice = len(f.repeatV) - 1
		}
	}
	return f
}

// ruleOf is the RRULE of a repeating event's master.
func (m *model) ruleOf(e Event) string {
	c := m.calendar(e.Calendar)
	if c == nil {
		return ""
	}
	for _, v := range m.parse(c.Objects[e.Href]) {
		if v.recurID.IsZero() {
			if p := v.comp.Props.Get(ical.PropRecurrenceRule); p != nil {
				return strings.ToUpper(p.Value)
			}
		}
	}
	return ""
}

func (f *eventForm) focusField(i int) {
	for _, fl := range f.fields {
		if fl.kind == fText || fl.kind == fWhen {
			fl.input.Blur()
		}
	}
	f.focus = (i + len(f.fields)) % len(f.fields)
	if fl := f.fields[f.focus]; fl.kind == fText || fl.kind == fWhen {
		fl.input.Focus()
	}
}

func (m *model) formKey(k tea.KeyMsg) tea.Cmd {
	f := m.form
	fl := f.fields[f.focus]
	switch k.String() {
	case "esc":
		m.popup, m.form = popNone, nil
		return nil
	case "tab", "down":
		f.focusField(f.focus + 1)
		return nil
	case "shift+tab", "up":
		f.focusField(f.focus - 1)
		return nil
	case "enter", "ctrl+s":
		return m.saveForm()
	}
	switch fl.kind {
	case fToggle:
		if s := k.String(); s == " " || s == "left" || s == "right" || s == "x" {
			fl.on = !fl.on
			f.convertAllDay()
		}
		return nil
	case fChoice:
		if fl.locked || len(fl.choices) == 0 {
			return nil
		}
		switch k.String() {
		case " ", "right", "l":
			fl.choice = (fl.choice + 1) % len(fl.choices)
		case "left", "h":
			fl.choice = (fl.choice - 1 + len(fl.choices)) % len(fl.choices)
		}
		return nil
	}
	var cmd tea.Cmd
	fl.input, cmd = fl.input.Update(k)
	f.err = ""
	return cmd
}

// convertAllDay rewrites the dates when all-day is switched.
func (f *eventForm) convertAllDay() {
	now := time.Now()
	start, _, err1 := parseWhen(f.fields[ffStart].input.Value(), now)
	end, _, err2 := parseWhen(f.fields[ffEnd].input.Value(), now)
	if err1 != nil || err2 != nil {
		return
	}
	if f.fields[ffAllDay].on {
		f.fields[ffStart].input.SetValue(formatWhen(start, true))
		f.fields[ffEnd].input.SetValue(formatWhen(end, true))
		return
	}
	s := startOfDay(start).Add(9 * time.Hour)
	f.fields[ffStart].input.SetValue(formatWhen(s, false))
	f.fields[ffEnd].input.SetValue(formatWhen(s.Add(time.Hour), false))
}

// times reads start and end from the form. The end is read from the start:
// "11:00" is that day, "1h" a length.
func (f *eventForm) times(now time.Time) (start, end time.Time, err error) {
	allDay := f.fields[ffAllDay].on
	start, hasTime, err := parseWhen(f.fields[ffStart].input.Value(), now)
	if err != nil {
		return start, end, fmt.Errorf("Starts: %v", err)
	}
	if allDay || !hasTime {
		start = startOfDay(start)
	}
	endText := strings.TrimSpace(f.fields[ffEnd].input.Value())
	if d, derr := parseDuration(endText); derr == nil && endText != "" {
		end = start.Add(d)
	} else if endText == "" {
		end = start.Add(time.Hour)
	} else {
		end, _, err = parseWhen(endText, start)
		if err != nil {
			return start, end, fmt.Errorf("Ends: %v", err)
		}
	}
	if allDay {
		end = startOfDay(end).AddDate(0, 0, 1) // the last day counts
		if !end.After(start) {
			end = start.AddDate(0, 0, 1)
		}
	}
	if !end.After(start) && !(end.Equal(start) && !allDay) {
		return start, end, errors.New("the event has to end after it starts")
	}
	return start, end, nil
}

func (f *eventForm) draft(now time.Time) (Draft, error) {
	start, end, err := f.times(now)
	if err != nil {
		return Draft{}, err
	}
	title := strings.TrimSpace(f.fields[ffTitle].input.Value())
	if title == "" {
		title = "New Event"
	}
	return Draft{Title: title, Start: start, End: end, AllDay: f.fields[ffAllDay].on,
		Location: strings.TrimSpace(f.fields[ffWhere].input.Value()),
		Notes:    strings.TrimSpace(f.fields[ffNotes].input.Value()),
		Alert:    f.alertMin[f.fields[ffAlert].choice],
		Repeat:   f.repeatV[f.fields[ffRepeat].choice]}, nil
}

func (m *model) saveForm() tea.Cmd {
	f := m.form
	d, err := f.draft(m.now())
	if err != nil {
		f.err = err.Error()
		return nil
	}
	if len(f.calHrefs) == 0 {
		f.err = "there are no calendars yet; wait for the sync"
		return nil
	}
	calHref := f.calHrefs[f.fields[ffCal].choice]
	if f.editing == nil {
		m.popup, m.form = popNone, nil
		uid, data, err := newEventICS(d, m.now())
		if err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		href := strings.TrimSuffix(calHref, "/") + "/" + uid + ".ics"
		m.setDay(d.Start)
		m.sel = shortID(calHref + "#" + uid)
		m.follow = true
		return m.write(fmt.Sprintf("Added %q", d.Title), func(s *Store) error {
			s.Queue(Change{Op: "put", Calendar: calHref, Href: href, Data: data, Title: d.Title})
			return nil
		})
	}
	e := *f.editing
	if e.Repeats {
		m.confirm = &confirmState{
			text:    fmt.Sprintf("%q repeats. Change only this event, or all of them?", e.Title),
			options: []string{"o Only this event", "a All events", "esc Back"},
			act: func(key string) tea.Cmd {
				switch key {
				case "o":
					m.form = nil
					return m.saveEdit(e, d, e.Calendar, true)
				case "a":
					m.form = nil
					return m.saveEdit(e, d, calHref, false)
				}
				return nil
			}}
		m.popup = popConfirm
		return nil
	}
	m.popup, m.form = popNone, nil
	return m.saveEdit(e, d, calHref, false)
}

// saveEdit writes an edit: of one occurrence (an override), or of the
// event itself; for a repeating event the change in time is applied to
// the whole series. A new calendar moves the event there.
func (m *model) saveEdit(e Event, d Draft, calHref string, onlyThis bool) tea.Cmd {
	m.setDay(d.Start)
	m.follow = true
	return m.write(fmt.Sprintf("Saved %q", d.Title), func(s *Store) error {
		cal := s.Calendar(e.Calendar)
		if cal == nil {
			return errors.New("the calendar is gone")
		}
		obj, ok := cal.Objects[e.Href]
		if !ok {
			return errors.New("the event is gone")
		}
		target := e
		if e.Repeats && !onlyThis {
			// The whole series moves by as much as this occurrence did.
			master := Event{UID: e.UID}
			vs, err := parseObject(obj.Data, d.Start.Location())
			if err != nil {
				return err
			}
			for _, v := range vs {
				if v.recurID.IsZero() {
					shift := d.Start.Sub(e.Start)
					length := d.End.Sub(d.Start)
					d.Start = v.start.Add(shift)
					if d.AllDay {
						d.Start = startOfDay(d.Start)
					}
					d.End = d.Start.Add(length)
				}
			}
			target = master
		} else if !e.Repeats {
			target.Recurrence = time.Time{}
		}
		data, err := editEventICS(obj.Data, target, d)
		if err != nil {
			return err
		}
		if calHref == cal.Href || onlyThis {
			s.Queue(Change{Op: "put", Calendar: cal.Href, Href: e.Href, ETag: obj.ETag, Data: data, Title: d.Title})
			return nil
		}
		// Another calendar: written there, then removed here.
		newHref := strings.TrimSuffix(calHref, "/") + "/" + e.Href[strings.LastIndex(e.Href, "/")+1:]
		s.Queue(Change{Op: "put", Calendar: calHref, Href: newHref, Data: data, Title: d.Title})
		s.Queue(Change{Op: "delete", Calendar: cal.Href, Href: e.Href, ETag: obj.ETag, Title: d.Title})
		return nil
	})
}
