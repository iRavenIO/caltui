package main

import (
	"context"
	"os"
	"path"
	"strings"

	"gitlab.com/koushamad/tuikit/dav"
)

// CalDAV comes from tuikit's dav client; what is here is the calendar's
// own part: the calendar list with Apple's colours.

// iCloudURL is where CalDAV starts; tests point it at a fake iCloud.
var iCloudURL = "https://caldav.icloud.com/"

type (
	Client     = dav.Client
	Object     = dav.Object
	SyncResult = dav.SyncResult
)

var (
	ErrAuth      = dav.ErrAuth
	ErrConflict  = dav.ErrConflict
	ErrSyncToken = dav.ErrSyncToken
)

// NewClient is a CalDAV client signed in with a user and password.
func NewClient(base, user, password string) *Client {
	return debugged(dav.NewClient(base, user, password))
}

// NewTokenClient is a CalDAV client signed in with OAuth tokens.
func NewTokenClient(base string, token func(context.Context) (string, error)) *Client {
	return debugged(dav.NewTokenClient(base, token))
}

// debugged turns on the request log with CALTUI_DEBUG (TUI_DEBUG works
// for every tool).
func debugged(c *Client) *Client {
	if os.Getenv("CALTUI_DEBUG") != "" {
		c.Debug = os.Stderr
	}
	return c
}

// Calendar is one collection of events.
type Calendar struct {
	Href      string `json:"href"`
	Name      string `json:"name"`
	Color     string `json:"color"` // #RRGGBB
	CTag      string `json:"ctag"`
	SyncToken string `json:"sync_token"`
	ReadOnly  bool   `json:"read_only,omitempty"` // shown, not writable (a shared or holiday calendar)
}

// Calendars lists the event calendars in home (not reminders lists or the
// scheduling inbox and outbox).
func calendarList(ctx context.Context, c *Client, home string) ([]Calendar, error) {
	ms, err := c.Propfind(ctx, home, "1",
		"<d:displayname/><d:resourcetype/><cs:getctag/><d:sync-token/><a:calendar-color/><c:supported-calendar-component-set/>")
	if err != nil {
		return nil, err
	}
	var out []Calendar
	for _, r := range ms.Responses {
		p, ok := r.OK()
		if !ok || p.ResourceType.Calendar == nil {
			continue
		}
		events := len(p.Components.Comps) == 0 // no set means everything
		for _, comp := range p.Components.Comps {
			if comp.Name == "VEVENT" {
				events = true
			}
		}
		if !events {
			continue
		}
		href, err := dav.ResolveAgainst(home, r.Href)
		if err != nil {
			continue
		}
		name := strings.TrimSpace(p.DisplayName)
		if name == "" {
			name = path.Base(strings.TrimSuffix(r.Href, "/"))
		}
		out = append(out, Calendar{Href: href, Name: name, Color: normColor(p.Color),
			CTag: p.CTag, SyncToken: p.SyncToken})
	}
	return out, nil
}

func normColor(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 9 && s[0] == '#' {
		return strings.ToUpper(s[:7])
	}
	if len(s) == 7 && s[0] == '#' {
		return strings.ToUpper(s)
	}
	return ""
}
