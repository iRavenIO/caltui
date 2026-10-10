package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
	"gitlab.com/koushamad/tuikit/auth"
)

// fakeGoogle stands in for Google: the OAuth token endpoint, the Calendar
// API's calendarList, and CalDAV under /caldav/v2/ID/events/, which is
// served by a fake iCloud partition of its own (so its data is separate).
type fakeGoogle struct {
	srv      *httptest.Server
	dav      *fakeICloud
	email    string
	refresh  string
	access   string
	codes    map[string]bool
	refreshs int
	granted  string // the permissions the person ticked
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	g := &fakeGoogle{dav: newFakeICloud(t), email: "kousha@gmail.com", refresh: "refresh-1", access: "access-1",
		codes: map[string]bool{}, granted: auth.ScopeCalendar + " openid email"}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	old := [4]string{googleCalDAV, googleAPI, auth.GoogleAuthURL, auth.GoogleTokenURL}
	googleCalDAV, googleAPI = g.srv.URL+"/caldav/v2/", g.srv.URL+"/calendar/v3/"
	auth.GoogleAuthURL, auth.GoogleTokenURL = g.srv.URL+"/auth", g.srv.URL+"/token"
	t.Cleanup(func() {
		googleCalDAV, googleAPI, auth.GoogleAuthURL, auth.GoogleTokenURL = old[0], old[1], old[2], old[3]
	})
	t.Setenv("TUI_GOOGLE_CLIENT_ID", "test-client.apps.googleusercontent.com")
	t.Setenv("TUI_GOOGLE_CLIENT_SECRET", "test-secret")
	return g
}

func (g *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/token":
		r.ParseForm()
		if r.Form.Get("client_id") != "test-client.apps.googleusercontent.com" || r.Form.Get("client_secret") != "test-secret" {
			http.Error(w, `{"error":"invalid_client"}`, 401)
			return
		}
		res := map[string]any{"access_token": g.access, "token_type": "Bearer", "expires_in": 3600}
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if !g.codes[r.Form.Get("code")] || r.Form.Get("code_verifier") == "" {
				http.Error(w, `{"error":"invalid_grant"}`, 400)
				return
			}
			claims, _ := json.Marshal(map[string]string{"email": g.email})
			res["refresh_token"] = g.refresh
			res["scope"] = g.granted
			res["id_token"] = "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".sig"
		case "refresh_token":
			if r.Form.Get("refresh_token") != g.refresh {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(400)
				fmt.Fprint(w, `{"error":"invalid_grant"}`)
				return
			}
			g.refreshs++
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(res)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+g.access {
		w.WriteHeader(401)
		return
	}
	switch {
	case r.URL.Path == "/calendar/v3/users/me/calendarList":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"items":[
			{"id":"work","summary":"Holidays in the Netherlands","backgroundColor":"#16a765","accessRole":"reader"},
			{"id":"home","summary":"Work","backgroundColor":"#9fe1e7","accessRole":"owner","primary":true},
			{"id":"reminders","summary":"Someone's busy times","accessRole":"freeBusyReader"}]}`)
	case strings.HasPrefix(r.URL.Path, "/caldav/v2/"):
		// /caldav/v2/ID/events/NAME is the fake partition's /123/calendars/ID/NAME.
		rest := strings.TrimPrefix(r.URL.Path, "/caldav/v2/")
		id, name, _ := strings.Cut(rest, "/events")
		r.URL.Path = "/123/calendars/" + id + name
		r.SetBasicAuth(g.dav.user, g.dav.pass)
		// Its answers name Google's addresses, as Google's do.
		rec := httptest.NewRecorder()
		g.dav.partition(rec, r)
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		body := regexp.MustCompile(`/123/calendars/([^/<]+)/`).ReplaceAllString(rec.Body.String(), "/caldav/v2/$1/events/")
		fmt.Fprint(w, body)
	default:
		w.WriteHeader(404)
	}
}

// browser plays the person in the browser: it follows Google's sign-in
// page, which (here) sends the browser straight back to caltui with a code.
func (g *fakeGoogle) browser(t *testing.T) func(string) bool {
	return func(authURL string) bool {
		u, err := url.Parse(authURL)
		if err != nil {
			t.Error(err)
			return false
		}
		q := u.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("access_type") != "offline" ||
			!strings.Contains(q.Get("scope"), auth.ScopeCalendar) || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
			t.Errorf("sign-in page asked for: %v", q)
		}
		g.codes["code-1"] = true
		go func() {
			resp, err := http.Get(q.Get("redirect_uri") + "?code=code-1&state=" + url.QueryEscape(q.Get("state")))
			if err == nil {
				resp.Body.Close()
			}
		}()
		return true
	}
}

func TestGoogleSignInAndCalendars(t *testing.T) {
	isolateConfig(t)
	g := newFakeGoogle(t)
	var out strings.Builder
	cfg, _ := loadConfig()
	err := login(context.Background(), auth.IO{In: bufio.NewReader(strings.NewReader("")), Out: &out,
		Open: g.browser(t), Keychain: true}, cfg, kindGoogle)
	if err != nil {
		t.Fatalf("login: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Signed in to Google as kousha@gmail.com") || strings.Contains(out.String(), "refresh-1") {
		t.Fatalf("login said:\n%s", out.String())
	}
	if s := auth.GoogleScopes("kousha@gmail.com"); len(s) == 0 {
		t.Fatal("the sign-in was not kept")
	}
	cfg, _ = loadConfig()
	if len(cfg.Accounts) != 1 || cfg.Accounts[0].ID() != "google:kousha@gmail.com" {
		t.Fatalf("accounts: %+v", cfg.Accounts)
	}

	// A wrong state is refused, so another page cannot sign caltui in.
	resp, _ := http.Get(g.srv.URL + "/nothing")
	resp.Body.Close()
}

func TestTwoAccounts(t *testing.T) {
	isolateConfig(t)
	g := newFakeGoogle(t)
	ta := newTestApp(t) // iCloud, as before
	keyring.Set("old", "google:kousha@gmail.com", "refresh-1")
	auth.Adopt("old", Account{Kind: kindGoogle, User: "kousha@gmail.com"}, []string{auth.ScopeCalendar})
	ta.connect = func(cfg Config, a Account) (*Client, error) {
		if a.Kind == kindGoogle {
			return googleClient(a)
		}
		return NewClient(ta.f.front.URL, ta.f.user, ta.f.pass), nil
	}

	out := ta.must("calendars")
	for _, want := range []string{"iCloud/Work", "Google/Work", "Home", "Holidays in the Netherlands"} {
		if !strings.Contains(out, want) {
			t.Errorf("calendars lack %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "busy times") {
		t.Error("a free/busy-only calendar has no events to show")
	}

	// Each account gets its own event; a shared name must be told apart.
	if _, err := ta.cmd("add", "Dentist", "--at", "mon 14:00", "--cal", "Work"); err == nil || !strings.Contains(err.Error(), "more than one account") {
		t.Fatalf("an ambiguous calendar: %v", err)
	}
	ta.must("add", "Dentist", "--at", "mon 14:00", "--cal", "Google/Work")
	ta.must("add", "Standup", "--at", "mon 9:00", "--cal", "icloud/work")
	if len(g.dav.objects["home"]) != 1 || len(ta.f.objects["work"]) != 1 {
		t.Fatalf("Google got %d, iCloud got %d", len(g.dav.objects["home"]), len(ta.f.objects["work"]))
	}
	if _, err := ta.cmd("add", "Party", "--at", "mon 20:00", "--cal", "Holidays in the Netherlands"); err == nil || !strings.Contains(err.Error(), "cannot be written") {
		t.Fatalf("a read-only calendar: %v", err)
	}
	ev := ta.events("show", "monday")
	if len(ev) != 2 || ev[0].Title != "Standup" || ev[1].Title != "Dentist" {
		t.Fatalf("both accounts' events: %+v", ev)
	}

	// Google ends the sign-in: iCloud still syncs, and the reason is said.
	g.refresh = "refresh-2"
	g.access = "access-2"
	ta.dirtyCache(t)
	if _, err := ta.cmd("sync"); err != nil {
		t.Fatalf("one failing account must not stop the other: %v", err)
	}
	if !strings.Contains(ta.errOut(), "Google") || !strings.Contains(ta.errOut(), "caltui login google") {
		t.Fatalf("the failure should be said: %q", ta.errOut())
	}
	if ev := ta.events("show", "monday"); len(ev) != 2 {
		t.Fatalf("Google's events stay cached: %+v", ev)
	}

	// Signing out of Google keeps iCloud.
	cfg, _ := loadConfig()
	var lo strings.Builder
	if err := logout(&lo, cfg, "google"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = loadConfig()
	if len(cfg.Accounts) != 1 || cfg.Accounts[0].Kind != kindICloud {
		t.Fatalf("after logout: %+v", cfg.Accounts)
	}
	if ev := ta.events("show", "monday"); len(ev) != 1 || ev[0].Title != "Standup" {
		t.Fatalf("Google's calendars go with it: %+v", ev)
	}
}

func TestLegacyCacheBecomesICloud(t *testing.T) {
	isolateConfig(t)
	ta := newTestApp(t)
	ta.must("add", "Old", "--at", "mon 10:00")
	// Turn the cache into one from before accounts and davcache: "calendars"
	// without accounts, one "home", outbox entries naming "calendar".
	raw, _ := os.ReadFile(storePath())
	var c map[string]any
	json.Unmarshal(raw, &c)
	cals := c["collections"].([]any)
	for _, x := range cals {
		delete(x.(map[string]any), "account")
	}
	c["calendars"] = cals
	delete(c, "collections")
	for _, h := range c["homes"].(map[string]any) {
		c["home"] = h
	}
	delete(c, "homes")
	raw, _ = json.Marshal(c)
	os.WriteFile(storePath(), raw, 0o600)

	if ev := ta.events("show", "monday"); len(ev) != 1 || ev[0].Title != "Old" {
		t.Fatalf("the old cache is read: %+v", ev)
	}
	ta.must("sync")
	s, _ := openStore()
	defer s.Close()
	for _, c := range s.Collections {
		if c.Account != "icloud:kousha@example.com" {
			t.Fatalf("calendar %s has account %q", c.Name, c.Account)
		}
	}
	if s.Homes["icloud:kousha@example.com"] == "" {
		t.Fatalf("homes %v", s.Homes)
	}
}

// dirtyCache makes the next command sync (the cache is a minute old).
func (ta *testApp) dirtyCache(t *testing.T) {
	s, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	s.Synced = time.Time{}
	s.Save()
	s.Close()
}

func (ta *testApp) errOut() string { return ta.app.err.(*strings.Builder).String() }

func TestGoogleSignInWithoutCalendarBox(t *testing.T) {
	isolateConfig(t)
	g := newFakeGoogle(t)
	g.granted = "openid email" // the calendar box left empty
	var out strings.Builder
	cfg, _ := loadConfig()
	err := login(context.Background(), auth.IO{In: bufio.NewReader(strings.NewReader("")), Out: &out,
		Open: g.browser(t), Keychain: true}, cfg, kindGoogle)
	if err == nil || !strings.Contains(err.Error(), "tick") || !strings.Contains(err.Error(), "calendars") {
		t.Fatalf("a missing calendar permission must be said at sign-in: %v", err)
	}
	if cfg, _ := loadConfig(); len(cfg.Accounts) != 0 {
		t.Fatalf("the account must not be added: %+v", cfg.Accounts)
	}
}
