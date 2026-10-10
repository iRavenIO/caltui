package main

import (
	"errors"
	"strings"
	"time"
)

// Changing and deleting an event in the cache, the same way for the window
// and the commands; the change waits in the outbox until it is sent.

// queueEdit writes d over e: over one occurrence (an override) when
// onlyThis, else over the event itself. For a repeating event the change
// in time is applied to the whole series. Another calendar moves the event
// there.
func queueEdit(s *Store, e Event, d Draft, calHref string, onlyThis bool) error {
	cal := s.Calendar(e.Calendar)
	if cal == nil {
		return errors.New("the calendar is gone")
	}
	obj, ok := cal.Objects[e.Href]
	if !ok {
		return errors.New("the event is gone")
	}
	target := e
	switch {
	case e.Repeats && !onlyThis:
		// The whole series moves by as much as this occurrence did.
		vs, err := parseObject(obj.Data, d.Start.Location())
		if err != nil {
			return err
		}
		for _, v := range vs {
			if v.recurID.IsZero() {
				length := d.End.Sub(d.Start)
				d.Start = v.start.Add(d.Start.Sub(e.Start))
				if d.AllDay {
					d.Start = startOfDay(d.Start)
				}
				d.End = d.Start.Add(length)
			}
		}
		target = Event{UID: e.UID}
	case !e.Repeats:
		target.Recurrence = time.Time{}
	}
	data, err := editEventICS(obj.Data, target, d)
	if err != nil {
		return err
	}
	if calHref == "" || calHref == cal.Href || onlyThis {
		s.Queue(Change{Op: "put", Calendar: cal.Href, Href: e.Href, ETag: obj.ETag, Data: data, Title: d.Title})
		return nil
	}
	// Another calendar: written there, then removed here.
	newHref := strings.TrimSuffix(calHref, "/") + "/" + e.Href[strings.LastIndex(e.Href, "/")+1:]
	s.Queue(Change{Op: "put", Calendar: calHref, Href: newHref, Data: data, Title: d.Title})
	s.Queue(Change{Op: "delete", Calendar: cal.Href, Href: e.Href, ETag: obj.ETag, Title: d.Title})
	return nil
}

// queueDelete removes an event; of a repeating one only this occurrence
// unless all.
func queueDelete(s *Store, e Event, all bool) error {
	cal := s.Calendar(e.Calendar)
	if cal == nil {
		return errors.New("the calendar is gone")
	}
	obj, ok := cal.Objects[e.Href]
	if !ok {
		return errors.New("the event is gone")
	}
	if e.Repeats && !all {
		data, err := deleteOccurrenceICS(obj.Data, e)
		if err != nil {
			return err
		}
		s.Queue(Change{Op: "put", Calendar: cal.Href, Href: e.Href, ETag: obj.ETag, Data: data, Title: e.Title})
		return nil
	}
	s.Queue(Change{Op: "delete", Calendar: cal.Href, Href: e.Href, ETag: obj.ETag, Title: e.Title})
	return nil
}

// draftOf is an event as a draft that changes nothing: its rule and alerts
// are kept as they are.
func draftOf(e Event) Draft {
	return Draft{Title: e.Title, Start: e.Start, End: e.End, AllDay: e.AllDay,
		Location: e.Location, Notes: e.Notes, Alert: alertKeep, Repeat: repeatKeep}
}
