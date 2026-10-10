package main

import (
	"errors"
	"fmt"
	"strings"
)

// Accounts: caltui holds several at once, as Apple Calendar does, iCloud
// and Google and more than one of each. Each calendar in the cache knows
// its account by its ID ("icloud:me@example.com").

const (
	kindICloud = "icloud"
	kindGoogle = "google"
)

type Account struct {
	Kind string // kindICloud or kindGoogle
	User string // the Apple ID, or the Google address
}

func (a Account) ID() string { return a.Kind + ":" + strings.ToLower(a.User) }

// kindName is how a kind of account is called.
func kindName(kind string) string {
	if kind == kindGoogle {
		return "Google"
	}
	return "iCloud"
}

func (c *Config) addAccount(a Account) {
	for _, have := range c.Accounts {
		if have.ID() == a.ID() {
			return
		}
	}
	c.Accounts = append(c.Accounts, a)
}

// accountLabel is an account as the window and the commands name it:
// "iCloud", or "iCloud (me@example.com)" when there are two of a kind.
func (c Config) accountLabel(id string) string {
	a, ok := c.account(id)
	if !ok {
		return id
	}
	n := 0
	for _, b := range c.Accounts {
		if b.Kind == a.Kind {
			n++
		}
	}
	if n > 1 {
		return kindName(a.Kind) + " (" + a.User + ")"
	}
	return kindName(a.Kind)
}

func (c Config) account(id string) (Account, bool) {
	for _, a := range c.Accounts {
		if a.ID() == id {
			return a, true
		}
	}
	return Account{}, false
}

// findAccount finds an account by kind ("google"), address or both
// ("google:me@gmail.com").
func (c Config) findAccount(ref string) (Account, error) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	var hits []Account
	for _, a := range c.Accounts {
		if ref == a.ID() || ref == strings.ToLower(a.User) || ref == a.Kind || ref == strings.ToLower(kindName(a.Kind)) {
			hits = append(hits, a)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return Account{}, fmt.Errorf("no account %q; caltui accounts lists them", ref)
	}
	return Account{}, fmt.Errorf("%q could be %d accounts; name it with its address", ref, len(hits))
}

// signedIn is whether any account is set up.
func signedIn(cfg Config) bool { return len(cfg.Accounts) > 0 }

// accountClient is a CalDAV client signed in to one account.
func accountClient(cfg Config, a Account) (*Client, error) {
	switch a.Kind {
	case kindICloud:
		pw, _, err := passwordFor(cfg, a.User)
		if err != nil {
			return nil, err
		}
		return NewClient(iCloudURL, a.User, pw), nil
	case kindGoogle:
		return googleClient(a)
	}
	return nil, errors.New("unknown kind of account " + a.Kind)
}
