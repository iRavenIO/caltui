package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"gitlab.com/koushamad/tuikit/auth"
	"gitlab.com/koushamad/tuikit/dav"
)

// Sync: first the outbox goes out, then each calendar whose ctag changed
// asks what changed since its sync token and fetches only that. A rejected
// token means a full resync of that calendar. Events with a change still
// waiting in the outbox are not overwritten.

// SyncReport says what a sync did.
type SyncReport struct {
	Sent      int              // changes from the outbox
	Fetched   int              // events read from the server
	Removed   int              // events gone from the server
	Conflicts []string         // titles of changes refused because the event changed elsewhere
	Offline   bool             // no account could be reached; the outbox waits
	Failed    map[string]error // accounts (by ID) that could not sync, and why
}

// connector gives the client of one account.
type connector func(Account) (*Client, error)

// Sync brings the cache up to date with every account. Each account syncs
// on its own: one that is offline or refuses its login keeps its calendars
// as they were, and the others go on.
func (s *Store) Sync(ctx context.Context, accounts []Account, connect connector) (SyncReport, error) {
	rep := SyncReport{Failed: map[string]error{}}
	clients := map[string]*Client{}
	clientOf := func(a Account) (*Client, error) {
		if c, ok := clients[a.ID()]; ok {
			return c, nil
		}
		c, err := connect(a)
		if err != nil {
			return nil, err
		}
		clients[a.ID()] = c
		return c, nil
	}
	accountOf := func(id string) (Account, bool) {
		for _, a := range accounts {
			if a.ID() == id {
				return a, true
			}
		}
		return Account{}, false
	}
	s.claimLegacy(accounts)

	if err := s.flush(ctx, &rep, func(cal *CalState) (*Client, error) {
		a, ok := accountOf(cal.Account)
		if !ok {
			return nil, errors.New("its account is gone")
		}
		return clientOf(a)
	}); err != nil {
		return rep, err
	}

	offline := 0
	var cals []*CalState
	for _, a := range accounts {
		synced, err := s.syncAccount(ctx, a, clientOf, &rep)
		if (errors.Is(err, ErrAuth) || errors.Is(err, auth.ErrNotSignedIn)) && !strings.Contains(err.Error(), "caltui login") {
			err = fmt.Errorf("%w; sign in again: caltui login %s", err, a.Kind)
		}
		if err != nil {
			if isOffline(err) {
				offline++
			} else {
				rep.Failed[a.ID()] = err
			}
			// Keep what is cached for it.
			for _, c := range s.Calendars {
				if c.Account == a.ID() {
					cals = append(cals, c)
				}
			}
			continue
		}
		cals = append(cals, synced...)
	}
	s.Calendars = cals // calendars of accounts that are gone go with them
	if offline > 0 && offline == len(accounts) {
		rep.Offline = true
		return rep, nil
	}
	if len(rep.Failed) < len(accounts) {
		s.Synced = timeNow()
	}
	return rep, nil
}

// claimLegacy gives calendars cached before there were accounts to the
// first iCloud account, and its home with them.
func (s *Store) claimLegacy(accounts []Account) {
	for _, a := range accounts {
		if a.Kind != kindICloud {
			continue
		}
		for _, c := range s.Calendars {
			if c.Account == "" {
				c.Account = a.ID()
			}
		}
		if s.Home != "" {
			if s.Homes == nil {
				s.Homes = map[string]string{}
			}
			if s.Homes[a.ID()] == "" {
				s.Homes[a.ID()] = s.Home
			}
			s.Home = ""
		}
		return
	}
}

// syncAccount lists one account's calendars and syncs those that changed.
func (s *Store) syncAccount(ctx context.Context, a Account, clientOf func(Account) (*Client, error), rep *SyncReport) ([]*CalState, error) {
	c, err := clientOf(a)
	if err != nil {
		return nil, err
	}
	var list []Calendar
	switch a.Kind {
	case kindGoogle:
		list, err = googleCalendars(ctx, c)
	default:
		list, err = s.icloudCalendars(ctx, a, c)
	}
	if err != nil {
		return nil, err
	}
	keep := make([]*CalState, 0, len(list))
	for _, cal := range list {
		st := s.Calendar(cal.Href)
		if st == nil || st.Href != cal.Href {
			st = &CalState{Calendar: Calendar{Href: cal.Href}, Objects: map[string]Object{}}
		}
		st.Account, st.Name, st.Color, st.ReadOnly = a.ID(), cal.Name, cal.Color, cal.ReadOnly
		keep = append(keep, st)
		if st.CTag == cal.CTag && st.SyncToken != "" && cal.CTag != "" {
			continue
		}
		if err := s.syncCalendar(ctx, c, st, rep); err != nil {
			return nil, err
		}
		st.CTag = cal.CTag
	}
	return keep, nil
}

// icloudCalendars lists an iCloud account's calendars, finding its home
// again when it moved.
func (s *Store) icloudCalendars(ctx context.Context, a Account, c *Client) ([]Calendar, error) {
	if s.Homes == nil {
		s.Homes = map[string]string{}
	}
	if home := s.Homes[a.ID()]; home != "" {
		if cals, err := calendarList(ctx, c, home); err == nil {
			return cals, nil
		} else if errors.Is(err, ErrAuth) || isOffline(err) {
			return nil, err
		}
	}
	home, err := c.Discover(ctx, dav.Calendars)
	if err != nil {
		return nil, err
	}
	s.Homes[a.ID()] = home
	return calendarList(ctx, c, home)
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
		objs, err := c.MultiGet(ctx, st.Href, fetch, dav.Calendars)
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
func (s *Store) flush(ctx context.Context, rep *SyncReport, clientFor func(*CalState) (*Client, error)) error {
	for i := 0; i < len(s.Outbox); {
		ch := s.Outbox[i]
		cal := s.Calendar(ch.Calendar)
		if cal == nil {
			s.Outbox = append(s.Outbox[:i], s.Outbox[i+1:]...) // its account was removed
			continue
		}
		c, err := clientFor(cal)
		if err != nil {
			i++ // its account cannot sign in now: the change waits
			continue
		}
		var etag string
		switch ch.Op {
		case "put":
			etag, err = c.Put(ctx, ch.Href, ch.Data, ch.ETag, dav.Calendars)
		case "delete":
			err = c.Delete(ctx, ch.Href, ch.ETag)
		}
		switch {
		case errors.Is(err, ErrConflict):
			rep.Conflicts = append(rep.Conflicts, ch.Title)
			delete(cal.Objects, ch.Href)
			cal.CTag = "" // read it again
		case err != nil && (isOffline(err) || errors.Is(err, ErrAuth)):
			i++ // waits for the next sync
			continue
		case err != nil:
			return err
		default:
			rep.Sent++
			if ch.Op == "put" {
				cal.Objects[ch.Href] = Object{Href: ch.Href, ETag: etag, Data: ch.Data}
			}
			cal.CTag = "" // pick up the server's etag and anything else
		}
		s.Outbox = append(s.Outbox[:i], s.Outbox[i+1:]...)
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
