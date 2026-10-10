package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ical "github.com/emersion/go-ical"
)

// Writing events. A new event is a small, clean VCALENDAR. A change reads
// the event as the server has it and changes only what was edited, so
// properties caltui does not know (Apple's X-APPLE-* ones, alarms, travel
// time) go back untouched.

// Draft is what a new or edited event says.
type Draft struct {
	Title    string
	Start    time.Time
	End      time.Time
	AllDay   bool
	Location string
	Notes    string
	Alert    int    // minutes before; alertNone, or alertKeep to leave an edited event's alerts
	Repeat   string // "", "daily", "weekly", "monthly", "yearly", or repeatKeep
}

const (
	alertNone  = -1
	alertKeep  = -2
	repeatKeep = "keep" // an edit leaves the event's own rule (it may be more than caltui shows)
)

// newEventICS writes a new event and returns its UID and data.
func newEventICS(d Draft, now time.Time) (string, string, error) {
	if strings.TrimSpace(d.Title) == "" {
		return "", "", errors.New("an event needs a title")
	}
	if !d.End.After(d.Start) {
		return "", "", errors.New("an event has to end after it starts")
	}
	uid := strings.ToUpper(newUUID())
	ev := ical.NewEvent()
	ev.Props.SetText(ical.PropUID, uid)
	ev.Props.SetDateTime(ical.PropDateTimeStamp, now.UTC())
	ev.Props.SetDateTime(ical.PropCreated, now.UTC())
	applyDraft(ev.Component, d)
	cal := ical.NewCalendar()
	cal.Props.SetText(ical.PropVersion, "2.0")
	cal.Props.SetText(ical.PropProductID, "-//koushamad//caltui "+version+"//EN")
	cal.Children = append(cal.Children, ev.Component)
	if tz := vtimezoneFor(d.Start); tz != nil {
		cal.Children = append([]*ical.Component{tz}, cal.Children...)
	}
	var b strings.Builder
	if err := ical.NewEncoder(&b).Encode(cal); err != nil {
		return "", "", err
	}
	return uid, b.String(), nil
}

// applyDraft sets the edited fields of a VEVENT and leaves the rest alone.
func applyDraft(c *ical.Component, d Draft) {
	setText := func(name, v string) {
		if strings.TrimSpace(v) == "" {
			c.Props.Del(name)
			return
		}
		c.Props.SetText(name, v)
	}
	setText(ical.PropSummary, d.Title)
	setText(ical.PropLocation, d.Location)
	setText(ical.PropDescription, d.Notes)
	c.Props.Del(ical.PropDuration)
	start, end := ical.NewProp(ical.PropDateTimeStart), ical.NewProp(ical.PropDateTimeEnd)
	if d.AllDay {
		start.SetDate(d.Start)
		end.SetDate(d.End)
	} else {
		setZoned(start, d.Start)
		setZoned(end, d.End)
	}
	c.Props.Set(start)
	c.Props.Set(end)
	switch d.Repeat {
	case repeatKeep:
	case "":
		c.Props.Del(ical.PropRecurrenceRule)
	default:
		c.Props.Set(&ical.Prop{Name: ical.PropRecurrenceRule, Params: ical.Params{},
			Value: "FREQ=" + strings.ToUpper(d.Repeat)})
	}
	if d.Alert == alertNone {
		var keep []*ical.Component
		for _, ch := range c.Children {
			if ch.Name != ical.CompAlarm {
				keep = append(keep, ch)
			}
		}
		c.Children = keep
	}
	if d.Alert >= 0 {
		// One alert, as caltui shows it; others the event had are kept.
		var keep []*ical.Component
		for _, ch := range c.Children {
			if ch.Name != ical.CompAlarm {
				keep = append(keep, ch)
			}
		}
		alarm := ical.NewComponent(ical.CompAlarm)
		alarm.Props.SetText(ical.PropAction, "DISPLAY")
		alarm.Props.SetText(ical.PropDescription, "Reminder")
		trig := ical.NewProp(ical.PropTrigger)
		trig.SetDuration(-time.Duration(d.Alert) * time.Minute)
		alarm.Props.Set(trig)
		c.Children = append(keep, alarm)
	}
	c.Props.SetDateTime(ical.PropLastModified, time.Now().UTC())
	c.Props.SetDateTime(ical.PropDateTimeStamp, time.Now().UTC()) // changed now (and required)
	if seq := c.Props.Get(ical.PropSequence); seq != nil {
		if n, err := seq.Int(); err == nil {
			c.Props.Set(&ical.Prop{Name: ical.PropSequence, Params: ical.Params{}, Value: fmt.Sprint(n + 1)})
		}
	}
}

// setZoned writes a time in its own zone (TZID) when the zone has an IANA
// name, else in UTC.
func setZoned(p *ical.Prop, t time.Time) {
	if name := zoneName(t.Location()); name != "" && name != "UTC" {
		p.Params.Set(ical.PropTimezoneID, name)
		p.Value = t.Format("20060102T150405")
		return
	}
	p.SetDateTime(t.UTC())
}

// zoneName is the IANA name of a location; for time.Local it is found from
// $TZ or /etc/localtime.
func zoneName(l *time.Location) string {
	if l != time.Local {
		return l.String()
	}
	if tz := os.Getenv("TZ"); tz != "" {
		return strings.TrimPrefix(tz, ":")
	}
	if p, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if i := strings.Index(p, "zoneinfo/"); i >= 0 {
			return p[i+len("zoneinfo/"):]
		}
	}
	return ""
}

// vtimezoneFor gives a VTIMEZONE naming the zone of t. iCloud resolves IANA
// names itself, so a minimal component with the current offset is enough.
func vtimezoneFor(t time.Time) *ical.Component {
	name := zoneName(t.Location())
	if name == "" || name == "UTC" {
		return nil
	}
	tz := ical.NewComponent(ical.CompTimezone)
	tz.Props.SetText(ical.PropTimezoneID, name)
	std := ical.NewComponent(ical.CompTimezoneStandard)
	_, off := t.Zone()
	offset := fmt.Sprintf("%+03d%02d", off/3600, abs(off%3600)/60)
	std.Props.Set(&ical.Prop{Name: ical.PropDateTimeStart, Params: ical.Params{}, Value: "19700101T000000"})
	std.Props.Set(&ical.Prop{Name: ical.PropTimezoneOffsetFrom, Params: ical.Params{}, Value: offset})
	std.Props.Set(&ical.Prop{Name: ical.PropTimezoneOffsetTo, Params: ical.Params{}, Value: offset})
	tz.Children = append(tz.Children, std)
	return tz
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// editEventICS changes an event in its .ics data. For an occurrence of a
// repeating event, only that occurrence changes (an override with
// RECURRENCE-ID); otherwise the event itself.
func editEventICS(data string, e Event, d Draft) (string, error) {
	cal, err := ical.NewDecoder(strings.NewReader(data)).Decode()
	if err != nil {
		return "", err
	}
	target := findComp(cal, e)
	if target == nil {
		if e.Recurrence.IsZero() {
			return "", errors.New("the event is no longer there")
		}
		master := findComp(cal, Event{UID: e.UID})
		if master == nil {
			return "", errors.New("the repeating event is no longer there")
		}
		target = cloneComp(master)
		target.Props.Del(ical.PropRecurrenceRule)
		target.Props.Del(ical.PropExceptionDates)
		target.Props.Del(ical.PropRecurrenceDates)
		rid := ical.NewProp(ical.PropRecurrenceID)
		if e.AllDay {
			rid.SetDate(e.Recurrence)
		} else {
			setZoned(rid, e.Recurrence)
		}
		target.Props.Set(rid)
		cal.Children = append(cal.Children, target)
	}
	if !e.Recurrence.IsZero() {
		d.Repeat = repeatKeep // an occurrence never gets a rule of its own
	}
	applyDraft(target, d)
	return encodeCal(cal)
}

// deleteOccurrenceICS removes one occurrence of a repeating event (an
// EXDATE on the master, and its override if there is one).
func deleteOccurrenceICS(data string, e Event) (string, error) {
	cal, err := ical.NewDecoder(strings.NewReader(data)).Decode()
	if err != nil {
		return "", err
	}
	master := findComp(cal, Event{UID: e.UID})
	if master == nil {
		return "", errors.New("the repeating event is no longer there")
	}
	ex := ical.NewProp(ical.PropExceptionDates)
	if e.AllDay {
		ex.SetDate(e.Recurrence)
	} else {
		setZoned(ex, e.Recurrence)
	}
	master.Props.Add(ex)
	var keep []*ical.Component
	for _, c := range cal.Children {
		if c == findComp(cal, e) && c != master {
			continue
		}
		keep = append(keep, c)
	}
	cal.Children = keep
	return encodeCal(cal)
}

// findComp is the VEVENT for e: the master (no RECURRENCE-ID) when e has no
// recurrence, else the override for that occurrence.
func findComp(cal *ical.Calendar, e Event) *ical.Component {
	for _, c := range cal.Children {
		if c.Name != ical.CompEvent || propText(c, ical.PropUID) != e.UID {
			continue
		}
		rp := c.Props.Get(ical.PropRecurrenceID)
		if e.Recurrence.IsZero() && rp == nil {
			return c
		}
		if !e.Recurrence.IsZero() && rp != nil {
			if t, _ := propTime(rp, e.Recurrence.Location()); t.Equal(e.Recurrence) {
				return c
			}
		}
	}
	return nil
}

func cloneComp(c *ical.Component) *ical.Component {
	n := ical.NewComponent(c.Name)
	for name, ps := range c.Props {
		for _, p := range ps {
			cp := p
			cp.Params = ical.Params{}
			for k, v := range p.Params {
				cp.Params[k] = append([]string(nil), v...)
			}
			n.Props[name] = append(n.Props[name], cp)
		}
	}
	for _, ch := range c.Children {
		n.Children = append(n.Children, cloneComp(ch))
	}
	return n
}

func encodeCal(cal *ical.Calendar) (string, error) {
	// Every VEVENT needs a DTSTAMP; data from elsewhere sometimes lacks it.
	for _, c := range cal.Children {
		if c.Name == ical.CompEvent && c.Props.Get(ical.PropDateTimeStamp) == nil {
			c.Props.SetDateTime(ical.PropDateTimeStamp, time.Now().UTC())
		}
	}
	var b strings.Builder
	if err := ical.NewEncoder(&b).Encode(cal); err != nil {
		return "", err
	}
	return b.String(), nil
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
