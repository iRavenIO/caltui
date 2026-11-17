package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
	_ "time/tzdata" // zones work in a static binary on a system without zoneinfo

	ical "github.com/emersion/go-ical"
	"github.com/teambition/rrule-go"
)

// Reading events out of iCalendar data, and expanding repeats into the
// occurrences a view shows.

// Event is one occurrence as the window and the commands see it.
type Event struct {
	ID         string    `json:"id"` // stable: calendar, UID and the occurrence's original start
	UID        string    `json:"uid"`
	Calendar   string    `json:"calendar"` // calendar href
	Href       string    `json:"-"`        // the .ics resource
	ETag       string    `json:"-"`
	Title      string    `json:"title"`
	Location   string    `json:"location,omitempty"`
	Notes      string    `json:"notes,omitempty"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	AllDay     bool      `json:"all_day,omitempty"`
	Repeats    bool      `json:"repeats,omitempty"`
	Alerts     []int     `json:"alerts,omitempty"` // minutes before the start
	Recurrence time.Time `json:"-"`                // the original start of this occurrence (repeats)

	// Attendees counts the ATTENDEEs other than the account's own address
	// (all of them when that is not known); OrganizerMe says the account is
	// the ORGANIZER. Both are filled in when the occurrences are collected.
	Attendees   int  `json:"attendees"` // always printed: a reader must tell "nobody else" from "not known"
	OrganizerMe bool `json:"organizer_me,omitempty"`

	attendeeAddrs []string // lower-case addresses of the ATTENDEEs
	organizerAddr string   // lower-case address of the ORGANIZER
}

// vevent is one VEVENT with what expansion needs.
type vevent struct {
	comp      *ical.Component
	uid       string
	start     time.Time
	end       time.Time
	allDay    bool
	recurID   time.Time // set on an override of one occurrence
	rule      *rrule.Set
	cancelled bool
}

// parseObject reads the VEVENTs of one .ics resource.
func parseObject(data string, local *time.Location) ([]vevent, error) {
	cal, err := ical.NewDecoder(strings.NewReader(data)).Decode()
	if err != nil {
		return nil, fmt.Errorf("unreadable event: %v", err)
	}
	var out []vevent
	for _, comp := range cal.Children {
		if comp.Name != ical.CompEvent {
			continue
		}
		v := vevent{comp: comp, uid: propText(comp, ical.PropUID)}
		sp := comp.Props.Get(ical.PropDateTimeStart)
		if sp == nil {
			continue
		}
		v.start, v.allDay = propTime(sp, local)
		switch {
		case comp.Props.Get(ical.PropDateTimeEnd) != nil:
			v.end, _ = propTime(comp.Props.Get(ical.PropDateTimeEnd), local)
		case comp.Props.Get(ical.PropDuration) != nil:
			if d, err := comp.Props.Get(ical.PropDuration).Duration(); err == nil {
				v.end = v.start.Add(d)
			}
		}
		if v.end.IsZero() || !v.end.After(v.start) {
			if v.allDay {
				v.end = v.start.AddDate(0, 0, 1)
			} else {
				v.end = v.start
			}
		}
		if rp := comp.Props.Get(ical.PropRecurrenceID); rp != nil {
			v.recurID, _ = propTime(rp, local)
		}
		if strings.EqualFold(propText(comp, ical.PropStatus), "CANCELLED") {
			v.cancelled = true
		}
		if rr := comp.Props.Get(ical.PropRecurrenceRule); rr != nil && v.recurID.IsZero() {
			v.rule = ruleSet(comp, rr.Value, v.start, local)
		}
		out = append(out, v)
	}
	return out, nil
}

func ruleSet(comp *ical.Component, rule string, start time.Time, local *time.Location) *rrule.Set {
	opt, err := rrule.StrToROptionInLocation(rule, start.Location())
	if err != nil {
		return nil
	}
	opt.Dtstart = start
	r, err := rrule.NewRRule(*opt)
	if err != nil {
		return nil
	}
	set := &rrule.Set{}
	set.RRule(r)
	set.DTStart(start)
	// EXDATE and RDATE may hold several values, comma separated.
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		for _, p := range comp.Props.Values(name) {
			for _, val := range strings.Split(p.Value, ",") {
				one := p
				one.Value = strings.TrimSpace(val)
				t, _ := propTime(&one, local)
				if t.IsZero() {
					continue
				}
				if name == ical.PropExceptionDates {
					set.ExDate(t)
				} else {
					set.RDate(t)
				}
			}
		}
	}
	return set
}

// expand gives the occurrences of the events of one resource that overlap
// [from, to), with overrides in place of the occurrences they replace.
func expand(vs []vevent, obj Object, cal string, from, to time.Time) []Event {
	overrides := map[int64]vevent{}
	for _, v := range vs {
		if !v.recurID.IsZero() {
			overrides[v.recurID.Unix()] = v
		}
	}
	var out []Event
	add := func(v vevent, start, end, recur time.Time, repeats bool) {
		if v.cancelled || !start.Before(to) || !end.After(from) && !(end.Equal(start) && !start.Before(from)) {
			return
		}
		e := makeEvent(v, obj, cal, start, end, recur, repeats)
		if !v.recurID.IsZero() && len(e.attendeeAddrs) == 0 && e.organizerAddr == "" {
			// An override without its own lists has the series' lists.
			for _, m := range vs {
				if m.recurID.IsZero() && m.uid == v.uid {
					e.attendeeAddrs, e.organizerAddr = people(m.comp)
					break
				}
			}
		}
		out = append(out, e)
	}
	for _, v := range vs {
		if !v.recurID.IsZero() {
			continue // placed through its master below
		}
		if v.rule == nil {
			add(v, v.start, v.end, time.Time{}, false)
			continue
		}
		length := v.end.Sub(v.start)
		// Occurrences that start before from but run into the window count too.
		for _, s := range v.rule.Between(from.Add(-length-time.Second), to, true) {
			if o, ok := overrides[s.Unix()]; ok {
				add(o, o.start, o.end, s, true)
				delete(overrides, s.Unix())
				continue
			}
			add(v, s, s.Add(length), s, true)
		}
	}
	// An override may have moved an occurrence into the window from outside.
	for _, o := range overrides {
		add(o, o.start, o.end, o.recurID, true)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out
}

func makeEvent(v vevent, obj Object, cal string, start, end, recur time.Time, repeats bool) Event {
	id := cal + "#" + v.uid
	if !recur.IsZero() {
		id += "#" + recur.UTC().Format("20060102T150405Z")
	}
	e := Event{ID: shortID(id), UID: v.uid, Calendar: cal, Href: obj.Href, ETag: obj.ETag,
		Title: propText(v.comp, ical.PropSummary), Location: propText(v.comp, ical.PropLocation),
		Notes: propText(v.comp, ical.PropDescription), Start: start, End: end, AllDay: v.allDay,
		Repeats: repeats, Recurrence: recur}
	if e.Title == "" {
		e.Title = "New Event"
	}
	e.attendeeAddrs, e.organizerAddr = people(v.comp)
	for _, a := range v.comp.Children {
		if a.Name != ical.CompAlarm {
			continue
		}
		if t := a.Props.Get(ical.PropTrigger); t != nil && t.ValueType() != ical.ValueDateTime {
			if d, err := t.Duration(); err == nil && d <= 0 {
				e.Alerts = append(e.Alerts, int(-d/time.Minute))
			}
		}
	}
	return e
}

// people gives the addresses (lower case, without "mailto:") of the
// ATTENDEEs and of the ORGANIZER of an event.
func people(c *ical.Component) (attendees []string, organizer string) {
	for _, p := range c.Props.Values(ical.PropAttendee) {
		if a := mailAddress(p.Value); a != "" {
			attendees = append(attendees, a)
		}
	}
	if p := c.Props.Get(ical.PropOrganizer); p != nil {
		organizer = mailAddress(p.Value)
	}
	return attendees, organizer
}

func mailAddress(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 7 && strings.EqualFold(v[:7], "mailto:") {
		v = v[7:]
	}
	return strings.ToLower(strings.TrimSpace(v))
}

// countPeople fills Attendees and OrganizerMe from the addresses, for the
// calendar of the account whose address is me ("" when it is not known).
func (e *Event) countPeople(me string) {
	e.Attendees, e.OrganizerMe = 0, false
	for _, a := range e.attendeeAddrs {
		if me == "" || a != me {
			e.Attendees++
		}
	}
	e.OrganizerMe = me != "" && e.organizerAddr == me
}

// propTime reads DTSTART, DTEND, RECURRENCE-ID, EXDATE and the like: a
// DATE is an all-day date at local midnight; "...Z" is UTC; a TZID is that
// zone (Windows names and unknown zones fall back to local time); no zone
// at all (floating) is local time.
func propTime(p *ical.Prop, local *time.Location) (time.Time, bool) {
	v := strings.TrimSpace(p.Value)
	if p.ValueType() == ical.ValueDate || len(v) == 8 {
		t, err := time.ParseInLocation("20060102", v, local)
		if err != nil {
			return time.Time{}, true
		}
		return t, true
	}
	if strings.HasSuffix(v, "Z") {
		t, _ := time.Parse("20060102T150405Z", v)
		return t, false
	}
	loc := local
	if tzid := p.Params.Get(ical.PropTimezoneID); tzid != "" {
		loc = zone(tzid, local)
	}
	t, _ := time.ParseInLocation("20060102T150405", v, loc)
	return t, false
}

// zone resolves a TZID: an IANA name, a quoted or prefixed form, or one of
// the Windows names Outlook invitations carry.
func zone(tzid string, local *time.Location) *time.Location {
	name := strings.Trim(tzid, `"`)
	if i := strings.LastIndex(name, "/"); strings.HasPrefix(name, "/") && i > 0 {
		name = strings.TrimPrefix(name, "/") // "/mozilla.org/.../Europe/Berlin" style
	}
	if l, err := time.LoadLocation(name); err == nil {
		return l
	}
	if iana, ok := windowsZones[name]; ok {
		if l, err := time.LoadLocation(iana); err == nil {
			return l
		}
	}
	// "mozilla.org/20050126_1/Europe/Berlin": try the last two parts.
	if parts := strings.Split(name, "/"); len(parts) >= 2 {
		if l, err := time.LoadLocation(strings.Join(parts[len(parts)-2:], "/")); err == nil {
			return l
		}
	}
	return local
}

var windowsZones = map[string]string{
	"W. Europe Standard Time":         "Europe/Berlin",
	"Romance Standard Time":           "Europe/Paris",
	"Central Europe Standard Time":    "Europe/Budapest",
	"GMT Standard Time":               "Europe/London",
	"Iran Standard Time":              "Asia/Tehran",
	"Eastern Standard Time":           "America/New_York",
	"Pacific Standard Time":           "America/Los_Angeles",
	"Central Standard Time":           "America/Chicago",
	"Mountain Standard Time":          "America/Denver",
	"UTC":                             "UTC",
	"Arabian Standard Time":           "Asia/Dubai",
	"Turkey Standard Time":            "Europe/Istanbul",
	"India Standard Time":             "Asia/Kolkata",
	"China Standard Time":             "Asia/Shanghai",
	"Tokyo Standard Time":             "Asia/Tokyo",
	"AUS Eastern Standard Time":       "Australia/Sydney",
	"E. Europe Standard Time":         "Europe/Chisinau",
	"FLE Standard Time":               "Europe/Kiev",
	"Russian Standard Time":           "Europe/Moscow",
	"Central European Standard Time":  "Europe/Warsaw",
	"W. Central Africa Standard Time": "Africa/Lagos",
}

func propText(c *ical.Component, name string) string {
	p := c.Props.Get(name)
	if p == nil {
		return ""
	}
	t, err := p.Text()
	if err != nil {
		return p.Value
	}
	return strings.TrimSpace(t)
}

// shortID is a short, stable ID for an occurrence (what commands take).
func shortID(s string) string {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return fmt.Sprintf("%012x", h&0xffffffffffff)
}
