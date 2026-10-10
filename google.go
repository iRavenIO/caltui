package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
	"gitlab.com/koushamad/tuikit/fsx"
	"golang.org/x/oauth2"
)

// Google: events over CalDAV, the list of calendars from the Calendar API
// (Google's CalDAV cannot list them), signed in with OAuth in the browser.

// caltui's own OAuth client, a "Desktop app" in caltui's Google Cloud
// project, set at build time:
//
//	-ldflags "-X main.googleClientID=... -X main.googleClientSecret=..."
//
// An installed app cannot keep a secret, and Google does not count this
// one as one; it stays out of the repository all the same. CALTUI_GOOGLE_
// CLIENT_ID and _SECRET override them (for development).
var (
	googleClientID     = ""
	googleClientSecret = ""
)

var (
	googleCalDAV  = "https://apidata.googleusercontent.com/caldav/v2/"
	googleAPI     = "https://www.googleapis.com/calendar/v3/"
	googleAuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
	googleToken   = "https://oauth2.googleapis.com/token"
)

const googleScope = "https://www.googleapis.com/auth/calendar"

var errNoCalendarScope = errors.New("Google gave caltui no access to the calendar: run caltui login google again " +
	"and on Google's page tick the box \"See, edit, share and permanently delete all the calendars\"")

func googleOAuth(redirect string) (*oauth2.Config, error) {
	id, secret := googleClientID, googleClientSecret
	if v := os.Getenv("CALTUI_GOOGLE_CLIENT_ID"); v != "" {
		id, secret = v, os.Getenv("CALTUI_GOOGLE_CLIENT_SECRET")
	}
	if id == "" {
		return nil, errors.New("this caltui was built without a Google client, so it cannot sign in to Google")
	}
	return &oauth2.Config{
		ClientID: id, ClientSecret: secret, RedirectURL: redirect,
		Endpoint: oauth2.Endpoint{AuthURL: googleAuthURL, TokenURL: googleToken, AuthStyle: oauth2.AuthStyleInParams},
		Scopes:   []string{googleScope, "openid", "email"},
	}, nil
}

// --- the refresh token ---------------------------------------------------------

func googleTokenFile(user string) string {
	return filepath.Join(configDir(), "google-"+strings.ToLower(user)+".token")
}

// keepGoogleToken stores a refresh token: the keychain, else (asked) a
// file only the user can read.
func keepGoogleToken(lio loginIO, user, refresh string) (string, error) {
	if lio.keychain {
		if err := keyring.Set(keyringService, "google:"+strings.ToLower(user), refresh); err == nil {
			return "the system keychain", nil
		}
	}
	fmt.Fprintf(lio.out, "There is no keychain here. Keep the Google sign-in in %s, readable only by you? [y/N] ", googleTokenFile(user))
	ans, _ := lio.in.ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
		return "", errors.New("the sign-in was not kept")
	}
	if err := fsx.WriteFileAtomic(googleTokenFile(user), []byte(refresh+"\n"), 0o600); err != nil {
		return "", err
	}
	return googleTokenFile(user), nil
}

func googleRefreshToken(user string) (string, error) {
	if t, err := keyring.Get(keyringService, "google:"+strings.ToLower(user)); err == nil && t != "" {
		return t, nil
	}
	fi, err := os.Stat(googleTokenFile(user))
	if err != nil {
		return "", fmt.Errorf("not signed in to Google as %s: run caltui login google", user)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s can be read by others; chmod 600 it", googleTokenFile(user))
	}
	b, err := os.ReadFile(googleTokenFile(user))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

func forgetGoogleToken(user string) {
	_ = keyring.Delete(keyringService, "google:"+strings.ToLower(user))
	os.Remove(googleTokenFile(user))
}

// googleClient is a CalDAV client for a Google account; its access token
// is renewed from the refresh token when it runs out.
func googleClient(a Account) (*Client, error) {
	refresh, err := googleRefreshToken(a.User)
	if err != nil {
		return nil, err
	}
	conf, err := googleOAuth("")
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var src oauth2.TokenSource
	return NewTokenClient(googleCalDAV, func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if src == nil {
			src = conf.TokenSource(context.WithoutCancel(ctx), &oauth2.Token{RefreshToken: refresh})
		}
		t, err := src.Token()
		if err != nil {
			var re *oauth2.RetrieveError
			if errors.As(err, &re) && re.ErrorCode == "invalid_grant" {
				return "", fmt.Errorf("%w: Google ended the sign-in of %s; run caltui login google", ErrAuth, a.User)
			}
			return "", err
		}
		return t.AccessToken, nil
	}), nil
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
		if err := c.getJSON(ctx, u, &res); err != nil {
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
		ms, err := c.propfind(ctx, cal.Href, "0", "<cs:getctag/><d:sync-token/>")
		if err == nil {
			for _, r := range ms.Responses {
				if p, ok := r.ok(); ok {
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

// getJSON fetches a JSON document with the client's sign-in.
func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	if err := c.sign(req); err != nil {
		return err
	}
	req.Header.Set("User-Agent", c.agent)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	c.logResponse("GET", u, resp, data)
	switch {
	case resp.StatusCode == 401:
		return ErrAuth
	case resp.StatusCode == 403 && strings.Contains(resp.Header.Get("Www-Authenticate"), "insufficient_scope"):
		return errNoCalendarScope
	case resp.StatusCode == 403 && strings.Contains(string(data), "accessNotConfigured"):
		return errors.New("Google's Calendar API is not switched on for caltui's project")
	case resp.StatusCode != 200:
		return fmt.Errorf("Google: HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(data, v)
}

// --- signing in ------------------------------------------------------------------

// googleSignIn opens Google's sign-in in the browser and waits for Google
// to send the browser back to caltui with a code, which it trades for the
// tokens. It gives the account's address and its refresh token.
func googleSignIn(ctx context.Context, lio loginIO) (user, refresh string, err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", err
	}
	defer ln.Close()
	redirect := fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)
	conf, err := googleOAuth(redirect)
	if err != nil {
		return "", "", err
	}
	state := randomString()
	verifier := oauth2.GenerateVerifier()
	authURL := conf.AuthCodeURL(state, oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("prompt", "consent select_account"))

	type result struct {
		code string
		err  error
	}
	got := make(chan result, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") != state {
			http.Error(w, "This sign-in does not belong to caltui.", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if e := q.Get("error"); e != "" {
			fmt.Fprint(w, signInPage("Not signed in", "Google said: "+e+". You can close this tab."))
			got <- result{err: fmt.Errorf("Google sign-in: %s", e)}
			return
		}
		fmt.Fprint(w, signInPage("Signed in", "caltui has your Google calendars now. You can close this tab and go back to the terminal."))
		got <- result{code: q.Get("code")}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	if lio.open == nil || !lio.open(authURL) {
		fmt.Fprintln(lio.out, "Open this page to sign in to Google:")
		fmt.Fprintln(lio.out, authURL)
	} else {
		fmt.Fprintln(lio.out, "Google's sign-in is open in your browser: choose the account and allow caltui.")
	}
	fmt.Fprintln(lio.out, "Waiting for the browser... (ctrl-c gives up)")

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	var res result
	select {
	case res = <-got:
	case <-ctx.Done():
		return "", "", errors.New("no answer from the browser in 10 minutes")
	}
	if res.err != nil {
		return "", "", res.err
	}
	tok, err := conf.Exchange(ctx, res.code, oauth2.VerifierOption(verifier))
	if err != nil {
		return "", "", fmt.Errorf("Google did not accept the sign-in: %v", err)
	}
	if tok.RefreshToken == "" {
		return "", "", errors.New("Google gave no lasting sign-in; try again")
	}
	// Google's permission page has a box per permission; one left empty
	// means caltui may not see the calendar.
	if granted, _ := tok.Extra("scope").(string); granted != "" && !strings.Contains(granted, googleScope) {
		return "", "", errNoCalendarScope
	}
	user = emailOf(tok)
	if user == "" {
		return "", "", errors.New("Google did not say which account this is")
	}
	return user, tok.RefreshToken, nil
}

// emailOf reads the address from the ID token that came with the tokens
// (straight from Google's token endpoint, so its signature need not be
// checked here).
func emailOf(tok *oauth2.Token) string {
	id, _ := tok.Extra("id_token").(string)
	parts := strings.Split(id, ".")
	if len(parts) < 2 {
		return ""
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	_ = json.Unmarshal(b, &claims)
	return claims.Email
}

func randomString() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func signInPage(title, text string) string {
	return `<!doctype html><meta charset="utf-8"><title>caltui</title>
<body style="font-family:-apple-system,system-ui,sans-serif;display:flex;align-items:center;justify-content:center;height:90vh;color:#1d1d1f">
<div style="text-align:center"><h1 style="font-weight:600">` + title + `</h1><p>` + text + `</p></div></body>`
}
