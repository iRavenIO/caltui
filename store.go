package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gitlab.com/koushamad/tuikit/davcache"
)

// The local cache is tuikit's davcache (shared with contui): every calendar
// with its events as the server has them, so the window opens at once and
// works offline, and an outbox of changes for the next sync. What is here
// is caltui's part: where it lives and the events in it.

type (
	Store      = davcache.Cache
	CalState   = davcache.Collection
	Calendar   = davcache.Collection
	Change     = davcache.Change
	SyncReport = davcache.Report
)

func dataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "caltui")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "caltui")
}

func storePath() string { return davcache.Path(dataDir()) }

// openStore reads the cache and holds its lock until Close.
func openStore() (*Store, error) {
	s, err := davcache.Open(dataDir())
	if err != nil {
		return nil, err
	}
	upgrade(s)
	return s, nil
}

// loadSnapshot reads the cache without its lock, for the window.
func loadSnapshot() (*Store, time.Time, error) {
	s, mod, err := davcache.Snapshot(dataDir())
	if err != nil {
		return nil, mod, err
	}
	upgrade(s)
	return s, mod, nil
}

// upgrade gives calendars cached before there were accounts to the first
// iCloud account, as soon as the cache is read.
func upgrade(s *Store) {
	for _, c := range s.Collections {
		if c.Account == "" {
			if cfg, err := loadConfig(); err == nil {
				s.ClaimLegacy(cfg.Accounts)
			}
			return
		}
	}
}

// birthdaysOn is the birthdays setting, for the commands' event lists.
var birthdaysOn = true

// storeEvents gives the occurrences in [from, to) of the shown calendars (all
// of them with all), sorted by start.
func storeEvents(s *Store, from, to time.Time, local *time.Location, all bool) []Event {
	return collectEvents(withBirthdays(s.Collections, birthdaysOn), from, to, all, func(o Object) []vevent {
		vs, _ := parseObject(o.Data, local)
		return vs // one unreadable event must not hide the others
	})
}

// collectEvents expands the objects of calendars into the occurrences in
// [from, to): all-day first on a day, then by start and title.
func collectEvents(cals []*CalState, from, to time.Time, all bool, parse func(Object) []vevent) []Event {
	var out []Event
	for _, c := range cals {
		if c.Hidden && !all {
			continue
		}
		me := accountAddress(c.Account)
		for _, o := range c.Objects {
			for _, e := range expand(parse(o), o, c.Href, from, to) {
				e.countPeople(me)
				out = append(out, e)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		if out[i].AllDay != out[j].AllDay {
			return out[i].AllDay
		}
		return out[i].Title < out[j].Title
	})
	return out
}

// accountAddress is the address of an account from its ID ("icloud:name@x":
// the kind, then the user, in lower case); "" when the calendar has no account.
func accountAddress(id string) string {
	_, user, ok := strings.Cut(id, ":")
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(user))
}
