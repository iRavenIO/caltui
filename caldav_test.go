package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gitlab.com/koushamad/tuikit/dav"
)

const sampleICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\nBEGIN:VEVENT\r\nUID:abc\r\nDTSTAMP:20261010T080000Z\r\nDTSTART:20261012T090000Z\r\nDTEND:20261012T100000Z\r\nSUMMARY:Standup\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"

func TestDiscoverAndCalendars(t *testing.T) {
	f := newFakeICloud(t)
	ctx := context.Background()
	if _, err := NewClient(f.front.URL, f.user, "wrong").Discover(ctx, dav.Calendars); !errors.Is(err, ErrAuth) {
		t.Fatalf("a wrong password: %v", err)
	}
	c := NewClient(f.front.URL, f.user, f.pass)
	home, err := c.Discover(ctx, dav.Calendars)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(home, f.part.URL) {
		t.Fatalf("home %s should be on the partition host %s", home, f.part.URL)
	}
	cals, err := calendarList(ctx, c, home)
	if err != nil {
		t.Fatal(err)
	}
	if len(cals) != 2 || cals[0].Name != "Home" || cals[0].Color != "#FF2D55" || cals[1].Color != "#1BADF8" {
		t.Fatalf("calendars (reminders left out): %+v", cals)
	}
}

func TestPutSyncGetDelete(t *testing.T) {
	f := newFakeICloud(t)
	ctx := context.Background()
	c := NewClient(f.front.URL, f.user, f.pass)
	home, _ := c.Discover(ctx, dav.Calendars)
	cals, _ := calendarList(ctx, c, home)
	cal := cals[0].Href
	href := strings.TrimSuffix(cal, "/") + "/abc.ics"

	etag, err := c.Put(ctx, href, sampleICS, "", dav.Calendars)
	if err != nil || etag == "" {
		t.Fatalf("create: %q %v", etag, err)
	}
	if _, err := c.Put(ctx, href, sampleICS, "", dav.Calendars); !errors.Is(err, ErrConflict) {
		t.Fatalf("creating twice must conflict: %v", err)
	}

	res, err := c.Sync(ctx, cal, "")
	if err != nil || len(res.Changed) != 1 || res.Token == "" {
		t.Fatalf("first sync: %+v %v", res, err)
	}
	objs, err := c.MultiGet(ctx, cal, []string{res.Changed[0].Href}, dav.Calendars)
	if err != nil || len(objs) != 1 || !strings.Contains(objs[0].Data, "SUMMARY:Standup") {
		t.Fatalf("multiget: %+v %v", objs, err)
	}

	if _, err := c.Put(ctx, href, sampleICS, `"stale"`, dav.Calendars); !errors.Is(err, ErrConflict) {
		t.Fatalf("a stale etag must conflict: %v", err)
	}
	newTag, err := c.Put(ctx, href, strings.Replace(sampleICS, "Standup", "Planning", 1), objs[0].ETag, dav.Calendars)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, href, newTag); err != nil {
		t.Fatal(err)
	}
	res2, err := c.Sync(ctx, cal, res.Token)
	if err != nil || len(res2.Deleted) != 1 {
		t.Fatalf("sync after delete: %+v %v", res2, err)
	}
	f.rejectTk = true
	if _, err := c.Sync(ctx, cal, res2.Token); !errors.Is(err, ErrSyncToken) {
		t.Fatalf("a rejected token: %v", err)
	}
}
