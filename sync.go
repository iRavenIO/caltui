package main

import (
	"context"
	"errors"
	"net"
	"net/url"
)

// Sync: first the outbox goes out, then each calendar whose ctag changed
// asks what changed since its sync token and fetches only that. A rejected
// token means a full resync of that calendar. Events with a change still
// waiting in the outbox are not overwritten.

// SyncReport says what a sync did.
type SyncReport struct {
	Sent      int      // changes from the outbox
	Fetched   int      // events read from the server
	Removed   int      // events gone from the server
	Conflicts []string // titles of changes refused because the event changed elsewhere
	Offline   bool     // the server could not be reached; the outbox waits
}

// Sync brings the cache up to date with the server.
func (s *Store) Sync(ctx context.Context, c *Client) (SyncReport, error) {
	var rep SyncReport
	if err := s.flush(ctx, c, &rep); err != nil {
		if isOffline(err) {
			rep.Offline = true
			return rep, nil
		}
		return rep, err
	}
	cals, err := s.calendars(ctx, c)
	if err != nil {
		if isOffline(err) {
			rep.Offline = true
			return rep, nil
		}
		return rep, err
	}
	keep := make([]*CalState, 0, len(cals))
	for _, cal := range cals {
		st := s.Calendar(cal.Href)
		if st == nil || st.Href != cal.Href {
			st = &CalState{Calendar: Calendar{Href: cal.Href}, Objects: map[string]Object{}}
		}
		st.Name, st.Color = cal.Name, cal.Color
		keep = append(keep, st)
		if st.CTag == cal.CTag && st.SyncToken != "" {
			continue
		}
		if err := s.syncCalendar(ctx, c, st, &rep); err != nil {
			return rep, err
		}
		st.CTag = cal.CTag
	}
	s.Calendars = keep
	s.Synced = timeNow()
	return rep, nil
}

// calendars lists the calendars, finding the home again when it moved.
func (s *Store) calendars(ctx context.Context, c *Client) ([]Calendar, error) {
	if s.Home != "" {
		if cals, err := c.Calendars(ctx, s.Home); err == nil {
			return cals, nil
		} else if errors.Is(err, ErrAuth) || isOffline(err) {
			return nil, err
		}
	}
	home, err := c.Discover(ctx)
	if err != nil {
		return nil, err
	}
	s.Home = home
	return c.Calendars(ctx, home)
}

func (s *Store) syncCalendar(ctx context.Context, c *Client, st *CalState, rep *SyncReport) error {
	full := st.SyncToken == ""
	res, err := c.Sync(ctx, st.Href, st.SyncToken)
	if errors.Is(err, ErrSyncToken) {
		full = true
		res, err = c.Sync(ctx, st.Href, "")
	}
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var fetch []string
	for _, o := range res.Changed {
		seen[o.Href] = true
		if s.pending(o.Href) {
			continue
		}
		if cur, ok := st.Objects[o.Href]; !ok || cur.ETag != o.ETag || o.ETag == "" {
			fetch = append(fetch, o.Href)
		}
	}
	for _, href := range res.Deleted {
		if _, ok := st.Objects[href]; ok && !s.pending(href) {
			delete(st.Objects, href)
			rep.Removed++
		}
	}
	if full {
		for href := range st.Objects {
			if !seen[href] && !s.pending(href) {
				delete(st.Objects, href)
				rep.Removed++
			}
		}
	}
	if len(fetch) > 0 {
		objs, err := c.MultiGet(ctx, st.Href, fetch)
		if err != nil {
			return err
		}
		for _, o := range objs {
			st.Objects[o.Href] = o
			rep.Fetched++
		}
	}
	st.SyncToken = res.Token
	return nil
}

// flush sends the outbox in order. A change refused because the event
// changed elsewhere is dropped (the server's version comes in with the
// sync); being offline stops it, and the rest waits.
func (s *Store) flush(ctx context.Context, c *Client, rep *SyncReport) error {
	for len(s.Outbox) > 0 {
		ch := s.Outbox[0]
		var err error
		var etag string
		switch ch.Op {
		case "put":
			etag, err = c.Put(ctx, ch.Href, ch.Data, ch.ETag)
		case "delete":
			err = c.Delete(ctx, ch.Href, ch.ETag)
		}
		switch {
		case errors.Is(err, ErrConflict):
			rep.Conflicts = append(rep.Conflicts, ch.Title)
			if cal := s.Calendar(ch.Calendar); cal != nil {
				delete(cal.Objects, ch.Href)
				cal.CTag = "" // read it again
			}
		case err != nil:
			return err
		default:
			rep.Sent++
			if cal := s.Calendar(ch.Calendar); cal != nil {
				if ch.Op == "put" {
					cal.Objects[ch.Href] = Object{Href: ch.Href, ETag: etag, Data: ch.Data}
				}
				cal.CTag = "" // pick up the server's etag and anything else
			}
		}
		s.Outbox = s.Outbox[1:]
		// Saved after each one, so a crash never sends a change twice.
		if err := s.Save(); err != nil {
			return err
		}
	}
	return nil
}

// isOffline is a network failure, as opposed to the server saying no.
func isOffline(err error) bool {
	var ne net.Error
	var ue *url.Error
	return errors.As(err, &ne) || errors.As(err, &ue)
}
