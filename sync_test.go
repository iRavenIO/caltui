package main

import (
	"context"
	"errors"
	"gitlab.com/koushamad/tuikit/approve"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/tuikit/dav"
)

func TestMain(m *testing.M) {
	// Nothing a test does may touch the real cache, config or keychain.
	dir, err := os.MkdirTemp("", "caltui-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("HOME", dir)
	os.Setenv("XDG_DATA_HOME", dir+"/data")
	os.Setenv("XDG_CONFIG_HOME", dir+"/config")
	os.Unsetenv("CALTUI_PASSWORD")
	// Claude Code runs the tests: as an agent the approvals would be read
	// from the real home; the tests keep them in their own folder
	approve.CallerIsAgent = func(int) bool { return false }
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// freshStore is an empty, locked store in a directory of the test's own.
func freshStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	s, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func standup(uid, title string) string {
	return strings.NewReplacer("UID:abc", "UID:"+uid, "Standup", title).Replace(sampleICS)
}

func TestSyncFetchesOnlyWhatChanged(t *testing.T) {
	f := newFakeICloud(t)
	ctx := context.Background()
	c := NewClient(f.front.URL, f.user, f.pass)
	home, _ := c.Discover(ctx, dav.Calendars)
	cals, _ := calendarList(ctx, c, home)
	work := strings.TrimSuffix(cals[1].Href, "/")
	c.Put(ctx, work+"/a.ics", standup("a", "Standup"), "", dav.Calendars)
	c.Put(ctx, work+"/b.ics", standup("b", "Review"), "", dav.Calendars)

	s := freshStore(t)
	rep, err := syncOne(ctx, s, c)
	if err != nil || rep.Fetched != 2 || len(s.Collections) != 2 {
		t.Fatalf("first sync: %+v %v (%d calendars)", rep, err, len(s.Collections))
	}
	day := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	if ev := storeEvents(s, day, day.AddDate(0, 0, 1), time.UTC, false); len(ev) != 2 {
		t.Fatalf("events: %+v", ev)
	}

	// Nothing changed: no fetch at all.
	if rep, _ := syncOne(ctx, s, c); rep.Fetched != 0 || rep.Removed != 0 {
		t.Fatalf("an unchanged account fetched: %+v", rep)
	}

	// Changed and deleted elsewhere.
	objs, _ := c.MultiGet(ctx, work+"/", []string{work + "/a.ics", work + "/b.ics"}, dav.Calendars)
	for _, o := range objs {
		if strings.HasSuffix(o.Href, "a.ics") {
			c.Put(ctx, o.Href, standup("a", "Planning"), o.ETag, dav.Calendars)
		} else {
			c.Delete(ctx, o.Href, o.ETag)
		}
	}
	rep, err = syncOne(ctx, s, c)
	if err != nil || rep.Fetched != 1 || rep.Removed != 1 {
		t.Fatalf("sync after changes elsewhere: %+v %v", rep, err)
	}
	ev := storeEvents(s, day, day.AddDate(0, 0, 1), time.UTC, false)
	if len(ev) != 1 || ev[0].Title != "Planning" {
		t.Fatalf("after the changes: %+v", ev)
	}

	// The token is rejected: a full resync gives the same result.
	f.rejectTk = true
	c.Put(ctx, work+"/c.ics", standup("c", "Lunch"), "", dav.Calendars)
	if rep, err := syncOne(ctx, s, c); err != nil || rep.Fetched != 1 {
		t.Fatalf("full resync: %+v %v", rep, err)
	}
	if ev := storeEvents(s, day, day.AddDate(0, 0, 1), time.UTC, false); len(ev) != 2 {
		t.Fatalf("after a full resync: %+v", ev)
	}

	// The cache survives a reopen.
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := openStore()
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if ev := storeEvents(s2, day, day.AddDate(0, 0, 1), time.UTC, false); len(ev) != 2 || len(s2.Homes) != 1 {
		t.Fatalf("reopened: %+v homes %v", ev, s2.Homes)
	}
	s2.Collection("work").Hidden = true
	if ev := storeEvents(s2, day, day.AddDate(0, 0, 1), time.UTC, false); len(ev) != 0 {
		t.Fatalf("a hidden calendar still shows: %+v", ev)
	}
}

func TestOutboxOfflineThenSent(t *testing.T) {
	f := newFakeICloud(t)
	ctx := context.Background()
	c := NewClient(f.front.URL, f.user, f.pass)
	s := freshStore(t)
	if _, err := syncOne(ctx, s, c); err != nil {
		t.Fatal(err)
	}
	home := s.Collection("Home")
	href := strings.TrimSuffix(home.Href, "/") + "/new.ics"

	// Offline: the change shows at once and waits.
	dead := NewClient(f.front.URL, f.user, f.pass)
	dead.SetTransport(downNetwork{})
	s.Queue(Change{Op: "put", Collection: home.Href, Href: href, Data: standup("new", "Dentist"), Title: "Dentist"})
	rep, err := syncOne(ctx, s, dead)
	if err != nil || !rep.Offline || len(s.Outbox) != 1 {
		t.Fatalf("offline: %+v %v outbox %d", rep, err, len(s.Outbox))
	}
	day := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	if ev := storeEvents(s, day, day.AddDate(0, 0, 1), time.UTC, false); len(ev) != 1 || ev[0].Title != "Dentist" {
		t.Fatalf("a queued event must show: %+v", ev)
	}
	// Edited again while still offline: one change, still a create.
	s.Queue(Change{Op: "put", Collection: home.Href, Href: href, Data: standup("new", "Dentist 2"), Title: "Dentist 2"})
	if len(s.Outbox) != 1 || s.Outbox[0].ETag != "" {
		t.Fatalf("two edits should be one create: %+v", s.Outbox)
	}

	rep, err = syncOne(ctx, s, c)
	if err != nil || rep.Sent != 1 || len(s.Outbox) != 0 {
		t.Fatalf("back online: %+v %v", rep, err)
	}
	obj := home.Objects[href]
	if obj.ETag == "" || !strings.Contains(obj.Data, "Dentist 2") {
		t.Fatalf("after sending: %+v", obj)
	}

	// Changed elsewhere meanwhile: our edit is refused, the server's wins.
	c.Put(ctx, href, standup("new", "Moved by phone"), obj.ETag, dav.Calendars)
	s.Queue(Change{Op: "put", Collection: home.Href, Href: href, ETag: obj.ETag, Data: standup("new", "Mine"), Title: "Mine"})
	rep, err = syncOne(ctx, s, c)
	if err != nil || len(rep.Conflicts) != 1 || rep.Conflicts[0] != "Mine" {
		t.Fatalf("conflict: %+v %v", rep, err)
	}
	if ev := storeEvents(s, day, day.AddDate(0, 0, 1), time.UTC, false); len(ev) != 1 || ev[0].Title != "Moved by phone" {
		t.Fatalf("the server's version should win: %+v", ev)
	}

	// Made and deleted while offline: nothing is ever sent.
	other := strings.TrimSuffix(home.Href, "/") + "/gone.ics"
	s.Queue(Change{Op: "put", Collection: home.Href, Href: other, Data: standup("gone", "Oops")})
	s.Queue(Change{Op: "delete", Collection: home.Href, Href: other})
	if len(s.Outbox) != 0 {
		t.Fatalf("create then delete should cancel out: %+v", s.Outbox)
	}
}

// downNetwork fails every request the way a machine without a network does.
type downNetwork struct{}

func (downNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial tcp: network is unreachable")
}

// syncOne syncs a store with one iCloud account through c.
func syncOne(ctx context.Context, s *Store, c *Client) (SyncReport, error) {
	return syncStore(ctx, s, []Account{{Kind: kindICloud, User: "kousha@example.com"}}, func(Account) (*Client, error) { return c, nil })
}
