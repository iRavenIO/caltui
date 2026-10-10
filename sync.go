package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gitlab.com/koushamad/tuikit/auth"
	"gitlab.com/koushamad/tuikit/dav"
	"gitlab.com/koushamad/tuikit/davcache"
)

// The sync is tuikit's davcache (sent outbox, then ctag and sync-token per
// calendar, each account on its own); caltui gives it the calendar lists.

type connector func(Account) (*Client, error)

// syncStore syncs the cache with every account, and says which sign-in to
// renew when one was refused.
func syncStore(ctx context.Context, s *Store, accounts []Account, connect connector) (SyncReport, error) {
	rep, err := s.Sync(ctx, dav.Calendars, accounts, davcache.Connector(connect), listCalendars)
	for id, e := range rep.Failed {
		if (errors.Is(e, ErrAuth) || errors.Is(e, auth.ErrNotSignedIn)) && !strings.Contains(e.Error(), "caltui login") {
			kind, _, _ := strings.Cut(id, ":")
			rep.Failed[id] = fmt.Errorf("%w; sign in again: caltui login %s", e, kind)
		}
	}
	return rep, err
}

// listCalendars lists an account's calendars: Google's from its Calendar
// API, iCloud's from its calendar home.
func listCalendars(ctx context.Context, a Account, c *Client, s *Store) ([]Calendar, error) {
	if a.Kind == kindGoogle {
		return googleCalendars(ctx, c)
	}
	return icloudCalendars(ctx, a, c, s)
}

// icloudCalendars lists an iCloud account's calendars, finding its home
// again when it moved.
func icloudCalendars(ctx context.Context, a Account, c *Client, s *Store) ([]Calendar, error) {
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

func isOffline(err error) bool { return davcache.IsOffline(err) }
