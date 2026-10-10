package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// A small CalDAV client, made for iCloud (and fine with other servers):
// discovery, the calendar list with Apple's colours, incremental sync
// (sync-collection), fetching (calendar-multiget) and writing (PUT, DELETE
// with etags). The Authorization header is set on every request, because
// iCloud moves each account to its own pNN-caldav.icloud.com host and Go
// does not carry the header across such a redirect.

// iCloudURL is where CalDAV starts; tests point it at a fake iCloud.
var iCloudURL = "https://caldav.icloud.com/"

type Client struct {
	base     string
	user     string
	password string
	http     *http.Client
	agent    string
	slots    chan struct{} // at most 4 requests at a time
	debug    io.Writer     // CALTUI_DEBUG: requests and answers, never the password
	// token, when set, signs requests with an OAuth bearer token (Google)
	// instead of the user and password (iCloud).
	token func(ctx context.Context) (string, error)
}

// NewTokenClient is a client that signs in with OAuth tokens.
func NewTokenClient(base string, token func(ctx context.Context) (string, error)) *Client {
	c := NewClient(base, "", "")
	c.token = token
	return c
}

// sign adds the login to a request.
func (c *Client) sign(req *http.Request) error {
	if c.token == nil {
		req.SetBasicAuth(c.user, c.password)
		return nil
	}
	t, err := c.token(req.Context())
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t)
	return nil
}

func NewClient(base, user, password string) *Client {
	c := &Client{base: base, user: user, password: password, agent: "caltui/" + version,
		slots: make(chan struct{}, 4)}
	if os.Getenv("CALTUI_DEBUG") != "" {
		c.debug = os.Stderr
	}
	c.http = &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return c.sign(req) // also on another host
		},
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

// Object is one .ics resource on the server.
type Object struct {
	Href string `json:"href"`
	ETag string `json:"etag"`
	Data string `json:"data,omitempty"`
}

// ErrAuth means the Apple ID or the app-specific password was refused.
var ErrAuth = errors.New("iCloud refused the login: check the Apple ID and the app-specific password")

// ErrConflict means the event changed on the server since it was read.
var ErrConflict = errors.New("the event was changed elsewhere; it has been read again")

// ErrSyncToken means the server no longer knows the sync token.
var ErrSyncToken = errors.New("sync token no longer valid")

func (c *Client) resolve(ref string) (string, error) { return resolveAgainst(c.base, ref) }

// resolveAgainst makes ref absolute against base. An href in an answer is
// relative to the host that gave it (the account's partition host), not to
// caldav.icloud.com.
func resolveAgainst(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	r, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(r).String(), nil
}

// do sends one request, with backoff on 429 and 503.
func (c *Client) do(ctx context.Context, method, ref string, headers map[string]string, body string) (*http.Response, []byte, error) {
	u, err := c.resolve(ref)
	if err != nil {
		return nil, nil, err
	}
	select {
	case c.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-c.slots }()

	wait := time.Second
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, method, u, strings.NewReader(body))
		if err != nil {
			return nil, nil, err
		}
		if err := c.sign(req); err != nil {
			return nil, nil, err
		}
		req.Header.Set("User-Agent", c.agent)
		if body != "" && headers["Content-Type"] == "" {
			req.Header.Set("Content-Type", `application/xml; charset="utf-8"`)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			c.logf("%s %s: %v", method, u, err)
			return nil, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if err != nil {
			return nil, nil, err
		}
		c.logResponse(method, u, resp, data)
		if (resp.StatusCode == 429 || resp.StatusCode == 503) && try < 4 {
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s < 60 {
				wait = time.Duration(s) * time.Second
			}
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
			wait *= 2
			continue
		}
		if resp.StatusCode == 401 {
			return resp, data, ErrAuth
		}
		return resp, data, nil
	}
}

func (c *Client) logf(format string, args ...any) {
	if c.debug != nil {
		fmt.Fprintf(c.debug, "caltui debug: "+format+"\n", args...)
	}
}

// logResponse shows an answer: its status, the headers that explain a
// refusal or a move, and the start of an error body.
func (c *Client) logResponse(method, u string, resp *http.Response, data []byte) {
	if c.debug == nil {
		return
	}
	c.logf("%s %s -> %s", method, u, resp.Status)
	if resp.Request != nil && resp.Request.URL.String() != u {
		c.logf("  (answered by %s after a redirect)", resp.Request.URL)
	}
	for k, v := range resp.Header {
		if k == "Www-Authenticate" || k == "Location" || strings.HasPrefix(k, "X-Apple") {
			c.logf("  %s: %s", k, strings.Join(v, ", "))
		}
	}
	if resp.StatusCode >= 300 && len(data) > 0 {
		c.logf("  body: %.400s", strings.TrimSpace(string(data)))
	}
}

// --- multistatus ---------------------------------------------------------------

type multistatus struct {
	Responses []msResponse `xml:"DAV: response"`
	SyncToken string       `xml:"DAV: sync-token"`
}

type msResponse struct {
	Href     string       `xml:"DAV: href"`
	Status   string       `xml:"DAV: status"`
	Propstat []msPropstat `xml:"DAV: propstat"`
}

type msPropstat struct {
	Status string `xml:"DAV: status"`
	Prop   msProp `xml:"DAV: prop"`
}

type msProp struct {
	CurrentUserPrincipal hrefProp     `xml:"DAV: current-user-principal"`
	CalendarHomeSet      hrefProp     `xml:"urn:ietf:params:xml:ns:caldav calendar-home-set"`
	DisplayName          string       `xml:"DAV: displayname"`
	ResourceType         resourceType `xml:"DAV: resourcetype"`
	CTag                 string       `xml:"http://calendarserver.org/ns/ getctag"`
	SyncToken            string       `xml:"DAV: sync-token"`
	Color                string       `xml:"http://apple.com/ns/ical/ calendar-color"`
	Components           componentSet `xml:"urn:ietf:params:xml:ns:caldav supported-calendar-component-set"`
	ETag                 string       `xml:"DAV: getetag"`
	CalendarData         string       `xml:"urn:ietf:params:xml:ns:caldav calendar-data"`
}

type hrefProp struct {
	Href string `xml:"DAV: href"`
}

type resourceType struct {
	Calendar *struct{} `xml:"urn:ietf:params:xml:ns:caldav calendar"`
}

type componentSet struct {
	Comps []struct {
		Name string `xml:"name,attr"`
	} `xml:"urn:ietf:params:xml:ns:caldav comp"`
}

func (r msResponse) ok() (msProp, bool) {
	for _, ps := range r.Propstat {
		if strings.Contains(ps.Status, " 200") {
			return ps.Prop, true
		}
	}
	return msProp{}, false
}

func parseMultistatus(data []byte) (multistatus, error) {
	var ms multistatus
	if err := xml.Unmarshal(data, &ms); err != nil {
		return ms, fmt.Errorf("unreadable answer from the server: %v", err)
	}
	return ms, nil
}

func (c *Client) propfind(ctx context.Context, ref, depth, props string) (multistatus, error) {
	body := `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav" xmlns:cs="http://calendarserver.org/ns/" xmlns:a="http://apple.com/ns/ical/"><d:prop>` + props + `</d:prop></d:propfind>`
	resp, data, err := c.do(ctx, "PROPFIND", ref, map[string]string{"Depth": depth}, body)
	if err != nil {
		return multistatus{}, err
	}
	if resp.StatusCode != 207 {
		return multistatus{}, fmt.Errorf("PROPFIND %s: HTTP %d", ref, resp.StatusCode)
	}
	return parseMultistatus(data)
}

// --- discovery -----------------------------------------------------------------

// Discover finds the calendar home: the principal, then its home set (on
// the account's own iCloud host). The result is absolute.
func (c *Client) Discover(ctx context.Context) (string, error) {
	ms, err := c.propfind(ctx, "", "0", "<d:current-user-principal/>")
	if err != nil {
		return "", err
	}
	principal := ""
	for _, r := range ms.Responses {
		if p, ok := r.ok(); ok && p.CurrentUserPrincipal.Href != "" {
			principal = p.CurrentUserPrincipal.Href
		}
	}
	if principal == "" {
		return "", errors.New("the server did not say who you are (no current-user-principal)")
	}
	ms, err = c.propfind(ctx, principal, "0", "<c:calendar-home-set/>")
	if err != nil {
		return "", err
	}
	for _, r := range ms.Responses {
		if p, ok := r.ok(); ok && p.CalendarHomeSet.Href != "" {
			pu, _ := c.resolve(principal)
			return resolveAgainst(pu, p.CalendarHomeSet.Href)
		}
	}
	return "", errors.New("the server has no calendar home for you")
}

// Calendars lists the event calendars in home (not reminders lists or the
// scheduling inbox and outbox).
func (c *Client) Calendars(ctx context.Context, home string) ([]Calendar, error) {
	ms, err := c.propfind(ctx, home, "1",
		"<d:displayname/><d:resourcetype/><cs:getctag/><d:sync-token/><a:calendar-color/><c:supported-calendar-component-set/>")
	if err != nil {
		return nil, err
	}
	var out []Calendar
	for _, r := range ms.Responses {
		p, ok := r.ok()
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
		href, err := resolveAgainst(home, r.Href)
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

// normColor turns Apple's #RRGGBBAA (or #RRGGBB) into #RRGGBB.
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

// --- reading -------------------------------------------------------------------

// SyncResult is what changed in a calendar since a sync token.
type SyncResult struct {
	Changed []Object // href and etag; data is fetched with MultiGet
	Deleted []string // hrefs
	Token   string
}

// Sync asks what changed since token ("" for everything).
func (c *Client) Sync(ctx context.Context, cal string, token string) (SyncResult, error) {
	body := `<?xml version="1.0" encoding="utf-8"?>
<d:sync-collection xmlns:d="DAV:"><d:sync-token>` + xmlEscape(token) + `</d:sync-token><d:sync-level>1</d:sync-level><d:prop><d:getetag/></d:prop></d:sync-collection>`
	resp, data, err := c.do(ctx, "REPORT", cal, nil, body)
	if err != nil {
		return SyncResult{}, err
	}
	if resp.StatusCode == 403 || resp.StatusCode == 409 || (resp.StatusCode == 400 && token != "") {
		return SyncResult{}, ErrSyncToken
	}
	if resp.StatusCode != 207 {
		return SyncResult{}, fmt.Errorf("sync %s: HTTP %d", cal, resp.StatusCode)
	}
	ms, err := parseMultistatus(data)
	if err != nil {
		return SyncResult{}, err
	}
	res := SyncResult{Token: ms.SyncToken}
	calPath := pathOf(cal)
	for _, r := range ms.Responses {
		href, _ := resolveAgainst(cal, r.Href)
		if pathOf(href) == calPath {
			continue // the collection itself
		}
		if strings.Contains(r.Status, " 404") {
			res.Deleted = append(res.Deleted, href)
			continue
		}
		if p, ok := r.ok(); ok {
			res.Changed = append(res.Changed, Object{Href: href, ETag: p.ETag})
		}
	}
	return res, nil
}

// MultiGet fetches the given objects of a calendar, at most 50 at a time.
func (c *Client) MultiGet(ctx context.Context, cal string, hrefs []string) ([]Object, error) {
	var out []Object
	for len(hrefs) > 0 {
		n := min(50, len(hrefs))
		batch := hrefs[:n]
		hrefs = hrefs[n:]
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="utf-8"?>
<c:calendar-multiget xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav"><d:prop><d:getetag/><c:calendar-data/></d:prop>`)
		for _, h := range batch {
			b.WriteString("<d:href>" + xmlEscape(pathOf(h)) + "</d:href>")
		}
		b.WriteString("</c:calendar-multiget>")
		resp, data, err := c.do(ctx, "REPORT", cal, map[string]string{"Depth": "1"}, b.String())
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 207 {
			return nil, fmt.Errorf("multiget %s: HTTP %d", cal, resp.StatusCode)
		}
		ms, err := parseMultistatus(data)
		if err != nil {
			return nil, err
		}
		for _, r := range ms.Responses {
			if p, ok := r.ok(); ok && p.CalendarData != "" {
				href, _ := resolveAgainst(cal, r.Href)
				out = append(out, Object{Href: href, ETag: p.ETag, Data: p.CalendarData})
			}
		}
	}
	return out, nil
}

// --- writing -------------------------------------------------------------------

// Put stores an event. With etag "" it must be new (If-None-Match: *);
// otherwise it replaces exactly that version (If-Match). It returns the
// new etag when the server gives one.
func (c *Client) Put(ctx context.Context, href, ics, etag string) (string, error) {
	h := map[string]string{"Content-Type": "text/calendar; charset=utf-8"}
	if etag == "" {
		h["If-None-Match"] = "*"
	} else {
		h["If-Match"] = etag
	}
	resp, _, err := c.do(ctx, "PUT", href, h, ics)
	if err != nil {
		return "", err
	}
	switch {
	case resp.StatusCode == 412:
		return "", ErrConflict
	case resp.StatusCode/100 != 2:
		return "", fmt.Errorf("saving the event: HTTP %d", resp.StatusCode)
	}
	return resp.Header.Get("ETag"), nil
}

// Delete removes an event, if it is still the version with etag.
func (c *Client) Delete(ctx context.Context, href, etag string) error {
	h := map[string]string{}
	if etag != "" {
		h["If-Match"] = etag
	}
	resp, _, err := c.do(ctx, "DELETE", href, h, "")
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == 412:
		return ErrConflict
	case resp.StatusCode == 404:
		return nil // already gone
	case resp.StatusCode/100 != 2:
		return fmt.Errorf("deleting the event: HTTP %d", resp.StatusCode)
	}
	return nil
}

func pathOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	return strings.TrimSuffix(p.Path, "/")
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
