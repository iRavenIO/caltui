package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/tuikit/dav"
	"gitlab.com/koushamad/tuikit/davcache"
)

func card(uid, name, bday string) string {
	s := "BEGIN:VCARD\r\nVERSION:3.0\r\nUID:" + uid + "\r\nFN:" + name + "\r\n"
	if bday != "" {
		s += bday + "\r\n"
	}
	return s + "END:VCARD\r\n"
}

// contacts puts a contui cache with these cards where caltui looks.
func contacts(t *testing.T, cards ...string) {
	t.Helper()
	dir := contuiDataDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	c, err := davcache.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b := &davcache.Collection{Href: "https://contacts.example/card/", Name: "card", Account: "icloud:me", Objects: map[string]dav.Object{}}
	for i, d := range cards {
		h := b.Href + string(rune('a'+i)) + ".vcf"
		b.Objects[h] = dav.Object{Href: h, Data: d}
	}
	c.Collections = []*davcache.Collection{b}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	c.Close()
	// a new modification time, so the calendar is made again
	later := time.Now().Add(time.Duration(len(cards)) * time.Second)
	os.Chtimes(davcache.Path(dir), later, later)
}

func TestBirthdayOf(t *testing.T) {
	for in, want := range map[string]string{
		"1990-03-12": "0312/1990", "19900312": "0312/1990", "--03-12": "0312/2000", "--0312": "0312/2000",
		"1604-07-01": "0701/2000", "1985-11-30T00:00:00Z": "1130/1985", "": "/0", "bad": "/0", "1990-13-40": "/0",
	} {
		md, y := birthdayOf(in)
		if got := md + "/" + strconv.Itoa(y); got != want {
			t.Errorf("birthdayOf(%q) = %s, want %s", in, got, want)
		}
	}
}


func TestBirthdaysCalendar(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if birthdayCalendar() != nil {
		t.Fatal("a Birthdays calendar without contui")
	}
	contacts(t,
		card("1", "Sara Ahmadi", "BDAY:1990-03-12"),
		card("2", "Ali; Co, Ltd", "BDAY;X-APPLE-OMIT-YEAR=1604:1604-07-01"),
		card("3", "No Birthday", ""),
		card("4", "Google Style", "BDAY:--1130"))
	cal := birthdayCalendar()
	if cal == nil || len(cal.Objects) != 3 || !cal.ReadOnly || cal.Name != "Birthdays" {
		t.Fatalf("calendar = %+v", cal)
	}
	loc := time.UTC
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	birthdaysOn = true
	evs := storeEvents(&Store{}, from, from.AddDate(1, 0, 0), loc, true)
	got := map[string]string{}
	for _, e := range evs {
		got[e.Title] = e.Start.Format("01-02") + map[bool]string{true: " all day"}[e.AllDay]
	}
	want := map[string]string{
		"Sara Ahmadi’s Birthday":  "03-12 all day",
		"Ali; Co, Ltd’s Birthday": "07-01 all day",
		"Google Style’s Birthday": "11-30 all day",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	if len(evs) != 3 {
		t.Errorf("%d events in a year, want 3", len(evs))
	}
	birthdaysOn = false
	if n := len(storeEvents(&Store{}, from, from.AddDate(1, 0, 0), loc, true)); n != 0 {
		t.Errorf("birthdays off still shows %d events", n)
	}
	birthdaysOn = true
	// edits are refused
	for _, e := range evs {
		if err := queueEdit(nil, e, Draft{}, "", false); err != errBirthday {
			t.Errorf("edit: %v", err)
		}
		if err := queueDelete(nil, e, true); err != errBirthday {
			t.Errorf("delete: %v", err)
		}
		break
	}
	if _, err := os.Stat(filepath.Join(contuiDataDir(), "cache.json")); err != nil {
		t.Fatal(err)
	}
}

func TestBirthdaysInTheWindow(t *testing.T) {
	m, _ := uiFixture(t, 140, 44)
	contacts(t, card("1", "Sara Ahmadi", "BDAY:--10-07"))
	if !strings.Contains(screen(m), "Birthdays") {
		t.Fatal("the sidebar should list Birthdays")
	}
	n := len(m.listedCalendars())
	key(m, "tab")
	for i := 0; i < n; i++ {
		key(m, "down")
	}
	if c := m.listedCalendars()[m.sideSel]; c.Href != birthdaysHref {
		t.Fatalf("last in the sidebar is %s", c.Name)
	}
	key(m, " ")
	if m.cfg.Birthdays || len(m.allCalendars()) != n-1 {
		t.Fatal("space should turn Birthdays off")
	}
	if !m.listedCalendars()[m.sideSel].Hidden {
		t.Fatal("Birthdays should stay listed, as hidden")
	}
	key(m, " ")
	if !m.cfg.Birthdays {
		t.Fatal("space again should bring it back")
	}
}
