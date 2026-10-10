package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// The local cache: every calendar with its events as the server has them
// (data, etag, sync state), so the window opens at once and works offline.
// Changes go into an outbox first and are sent from there, so a change made
// offline goes out with the next sync. One JSON file, written atomically,
// under a lock shared by the window and the commands.

// CalState is one calendar in the cache.
type CalState struct {
	Calendar
	Account string            `json:"account,omitempty"` // the account's ID
	Hidden  bool              `json:"hidden,omitempty"`
	Objects map[string]Object `json:"objects"` // by href
}

// Change is a write waiting in the outbox.
type Change struct {
	Op       string `json:"op"` // "put" or "delete"
	Calendar string `json:"calendar"`
	Href     string `json:"href"`
	ETag     string `json:"etag"` // the server version it was made on; "" for a new event
	Data     string `json:"data,omitempty"`
	Title    string `json:"title"`
}

// Store is the whole cache.
type Store struct {
	Account   string            `json:"account,omitempty"` // before accounts: unused
	Home      string            `json:"home,omitempty"`    // before accounts: the iCloud home
	Homes     map[string]string `json:"homes,omitempty"`   // an iCloud account's calendar home, by ID
	Calendars []*CalState       `json:"calendars"`
	Outbox    []Change          `json:"outbox,omitempty"`
	Synced    time.Time         `json:"synced"`

	unlock func()
}

var timeNow = time.Now

func dataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "caltui")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "caltui")
}

func storePath() string { return filepath.Join(dataDir(), "cache.json") }

// openStore reads the cache and holds its lock until Close. An empty or
// missing cache is an empty store.
func openStore() (*Store, error) {
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return nil, err
	}
	unlock, err := lockFile(filepath.Join(dataDir(), "cache.lock"))
	if err != nil {
		return nil, err
	}
	s := &Store{unlock: unlock}
	data, err := os.ReadFile(storePath())
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		unlock()
		return nil, err
	default:
		if err := json.Unmarshal(data, s); err != nil {
			unlock()
			return nil, errors.New("the cache is damaged; remove " + storePath() + " and sync again")
		}
	}
	for _, c := range s.Calendars {
		if c.Objects == nil {
			c.Objects = map[string]Object{}
		}
	}
	s.upgrade()
	return s, nil
}

// upgrade gives a cache from before accounts (calendars without one) to
// the first iCloud account, as soon as it is read.
func (s *Store) upgrade() {
	for _, c := range s.Calendars {
		if c.Account == "" {
			if cfg, err := loadConfig(); err == nil {
				s.claimLegacy(cfg.Accounts)
			}
			return
		}
	}
}

// Save writes the cache; Close releases the lock.
func (s *Store) Save() error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeFileAtomic(storePath(), data, 0o600)
}

func (s *Store) Close() {
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}

// Calendar finds a calendar by href or by name (any case).
func (s *Store) Calendar(ref string) *CalState {
	for _, c := range s.Calendars {
		if c.Href == ref {
			return c
		}
	}
	for _, c := range s.Calendars {
		if strings.EqualFold(c.Name, ref) {
			return c
		}
	}
	return nil
}

// Events gives the occurrences in [from, to) of the shown calendars (all
// of them with all), sorted by start.
func (s *Store) Events(from, to time.Time, local *time.Location, all bool) []Event {
	return collectEvents(s.Calendars, from, to, all, func(o Object) []vevent {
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
		for _, o := range c.Objects {
			out = append(out, expand(parse(o), o, c.Href, from, to)...)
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

// loadSnapshot reads the cache without taking its lock (it is replaced
// atomically, so a read never sees half of it), for the window to show
// while a sync holds the lock.
func loadSnapshot() (*Store, time.Time, error) {
	fi, err := os.Stat(storePath())
	if errors.Is(err, os.ErrNotExist) {
		return &Store{}, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	data, err := os.ReadFile(storePath())
	if err != nil {
		return nil, time.Time{}, err
	}
	s := &Store{}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, time.Time{}, err
	}
	for _, c := range s.Calendars {
		if c.Objects == nil {
			c.Objects = map[string]Object{}
		}
	}
	s.upgrade()
	return s, fi.ModTime(), nil
}

// Queue records a change: it shows in the cache at once and waits in the
// outbox until it is sent. Several changes to one event become one.
func (s *Store) Queue(ch Change) {
	createdHere := false
	for i, old := range s.Outbox {
		if old.Href == ch.Href {
			ch.ETag = old.ETag // still made on the version the server has
			createdHere = old.Op == "put" && old.ETag == ""
			s.Outbox = append(s.Outbox[:i], s.Outbox[i+1:]...)
			break
		}
	}
	cal := s.Calendar(ch.Calendar)
	if ch.Op == "put" {
		if cal != nil {
			cal.Objects[ch.Href] = Object{Href: ch.Href, ETag: ch.ETag, Data: ch.Data}
		}
	} else {
		if cal != nil {
			delete(cal.Objects, ch.Href)
		}
		if createdHere {
			return // made and deleted before it ever went out
		}
	}
	s.Outbox = append(s.Outbox, ch)
}

// dropAccount forgets an account's calendars and its changes.
func (s *Store) dropAccount(id string) {
	var keep []*CalState
	gone := map[string]bool{}
	for _, c := range s.Calendars {
		if c.Account == id {
			gone[c.Href] = true
			continue
		}
		keep = append(keep, c)
	}
	s.Calendars = keep
	var out []Change
	for _, ch := range s.Outbox {
		if !gone[ch.Calendar] {
			out = append(out, ch)
		}
	}
	s.Outbox = out
	delete(s.Homes, id)
}

func (s *Store) pending(href string) bool {
	for _, ch := range s.Outbox {
		if ch.Href == href {
			return true
		}
	}
	return false
}

// lockFile takes an exclusive lock on path, waiting for whoever holds it.
func lockFile(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// writeFileAtomic writes to a temporary file next to path and renames it
// into place, so a reader never sees half a file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, perm)
	}
	if werr == nil {
		werr = os.Rename(name, path)
	}
	if werr != nil {
		os.Remove(name)
	}
	return werr
}
