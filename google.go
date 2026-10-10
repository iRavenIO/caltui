package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"gitlab.com/koushamad/tuikit/auth"
	"gitlab.com/koushamad/tuikit/dav"
)

// Google: events over CalDAV, the list of calendars from the Calendar API
// (Google's CalDAV cannot list them), signed in with OAuth in the browser.

var (
	googleCalDAV = "https://apidata.googleusercontent.com/caldav/v2/"
	googleAPI    = "https://www.googleapis.com/calendar/v3/"
)

var errNoCalendarScope = errors.New("Google gave caltui no access to the calendar: run caltui login google again " +
	"and on Google's page tick the box \"See, edit, share and permanently delete all the calendars\"")

// googleClient is a CalDAV client for a Google account, with the shared
// sign-in's tokens (which renew by themselves).
func googleClient(a Account) (*Client, error) {
	tok, err := auth.GoogleToken(a.User, auth.ScopeCalendar)
	var need *auth.NeedScopeError
	if errors.As(err, &need) {
		return nil, errNoCalendarScope
	}
	if err != nil {
		return nil, fmt.Errorf("%v: caltui login google", err)
	}
	return NewTokenClient(googleCalDAV, tok), nil
}

// --- the calendars ---------------------------------------------------------------

type googleCalendarEntry struct {
	ID              string `json:"id"`
	Summary         string `json:"summary"`
	SummaryOverride string `json:"summaryOverride"`
	BackgroundColor string `json:"backgroundColor"`
	AccessRole      string `json:"accessRole"`
	Primary         bool   `json:"primary"`
	Deleted         bool   `json:"deleted"`
}

// googleCalendars lists a Google account's calendars from the Calendar
// API, each with its CalDAV address, and asks CalDAV for its ctag.
func googleCalendars(ctx context.Context, c *Client) ([]Calendar, error) {
	var entries []googleCalendarEntry
	page := ""
	for {
		u := googleAPI + "users/me/calendarList?maxResults=250"
		if page != "" {
			u += "&pageToken=" + url.QueryEscape(page)
		}
		var res struct {
			Items         []googleCalendarEntry `json:"items"`
			NextPageToken string                `json:"nextPageToken"`
		}
		if err := getJSON(ctx, c, u, &res); err != nil {
			return nil, err
		}
		entries = append(entries, res.Items...)
		if res.NextPageToken == "" {
			break
		}
		page = res.NextPageToken
	}
	// The primary calendar first, then by name, as Google shows them.
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Primary != entries[j].Primary {
			return entries[i].Primary
		}
		return entries[i].Summary < entries[j].Summary
	})
	var out []Calendar
	for _, e := range entries {
		if e.Deleted || e.AccessRole == "freeBusyReader" {
			continue // nothing but busy times: no events to show
		}
		name := e.SummaryOverride
		if name == "" {
			name = e.Summary
		}
		cal := Calendar{Href: googleCalDAV + url.PathEscape(e.ID) + "/events/", Name: name,
			Color: normColor(e.BackgroundColor), ReadOnly: e.AccessRole == "reader"}
		ms, err := c.Propfind(ctx, cal.Href, "0", "<cs:getctag/><d:sync-token/>")
		if err == nil {
			for _, r := range ms.Responses {
				if p, ok := r.OK(); ok {
					cal.CTag = p.CTag
				}
			}
		} else if errors.Is(err, ErrAuth) || isOffline(err) {
			return nil, err
		}
		out = append(out, cal)
	}
	return out, nil
}

// getJSON fetches a JSON document from Google's APIs, saying in words
// what a refusal means.
func getJSON(ctx context.Context, c *Client, u string, v any) error {
	err := c.GetJSON(ctx, u, v)
	var se *dav.StatusError
	if !errors.As(err, &se) {
		return err
	}
	switch {
	case se.Code == 403 && strings.Contains(se.WWWAuthenticate, "insufficient_scope"):
		return errNoCalendarScope
	case se.Code == 403 && strings.Contains(se.Body, "accessNotConfigured"):
		return errors.New("Google's Calendar API is not switched on for caltui's project")
	}
	return fmt.Errorf("Google: HTTP %d", se.Code)
}
