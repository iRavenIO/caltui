package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-vcard"
	"gitlab.com/koushamad/tuikit/dav"
	"gitlab.com/koushamad/tuikit/davcache"
)

// The Birthdays calendar, as Apple Calendar has one: every contact's
// birthday as a yearly all-day event, read from contui's cache (contui
// keeps the contacts). It is made when the calendars are read, never
// written to a server, and cannot be edited; birthdays = off hides it.

const birthdaysHref = "birthdays:"

func contuiDataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "contui")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "contui")
}

var birthdaysCache struct {
	sync.Mutex
	mod time.Time
	cal *CalState
}

// birthdayCalendar is the Birthdays calendar, or nil when contui has no
// contacts with a birthday (or is not there).
func birthdayCalendar() *CalState {
	s, mod, err := davcache.Snapshot(contuiDataDir())
	if err != nil || mod.IsZero() {
		return nil
	}
	birthdaysCache.Lock()
	defer birthdaysCache.Unlock()
	if !birthdaysCache.mod.IsZero() && mod.Equal(birthdaysCache.mod) {
		return birthdaysCache.cal
	}
	cal := &CalState{Href: birthdaysHref, Name: "Birthdays", Color: "#8E8E93", ReadOnly: true,
		Account: "contacts", Objects: map[string]dav.Object{}}
	for _, b := range s.Collections {
		for _, o := range b.Objects {
			card, err := vcard.NewDecoder(strings.NewReader(o.Data)).Decode()
			if err != nil {
				continue
			}
			md, year := birthdayOf(card.Value(vcard.FieldBirthday))
			if md == "" {
				continue
			}
			name := strings.TrimSpace(card.Value(vcard.FieldFormattedName))
			if name == "" {
				continue
			}
			uid := "birthday-" + shortID(b.Href+"#"+card.Value(vcard.FieldUID))
			start := fmt.Sprintf("%04d%s", year, md)
			ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//koushamad//caltui birthdays//EN\r\nBEGIN:VEVENT\r\n" +
				"UID:" + uid + "\r\nDTSTAMP:20260101T000000Z\r\nDTSTART;VALUE=DATE:" + start + "\r\n" +
				"DTEND;VALUE=DATE:" + nextDay(start) + "\r\nRRULE:FREQ=YEARLY\r\n" +
				"SUMMARY:" + escapeText(name) + "’s Birthday\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
			href := birthdaysHref + uid
			cal.Objects[href] = dav.Object{Href: href, Data: ics}
		}
	}
	if len(cal.Objects) == 0 {
		cal = nil
	}
	birthdaysCache.mod, birthdaysCache.cal = mod, cal
	return cal
}

// birthdayOf reads a vCard BDAY into its month and day ("0312") and the
// year to repeat from (the birth year, or 2000 when it is not known).
func birthdayOf(v string) (md string, year int) {
	v = strings.TrimSpace(v)
	if i := strings.Index(v, "T"); i > 0 {
		v = v[:i]
	}
	if strings.HasPrefix(v, "--") {
		d := strings.ReplaceAll(v[2:], "-", "")
		if len(d) == 4 {
			return d, 2000
		}
		return "", 0
	}
	d := strings.ReplaceAll(v, "-", "")
	if len(d) != 8 {
		return "", 0
	}
	if _, err := time.Parse("20060102", d); err != nil {
		return "", 0
	}
	fmt.Sscanf(d[:4], "%d", &year)
	if year == 1604 || year < 1800 { // Apple's "no year"
		year = 2000
	}
	return d[4:], year
}

func nextDay(yyyymmdd string) string {
	t, _ := time.Parse("20060102", yyyymmdd)
	return t.AddDate(0, 0, 1).Format("20060102")
}

func escapeText(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\n", `\n`).Replace(s)
}

// withBirthdays are the calendars to show: the cache's, and Birthdays
// when it is on.
func withBirthdays(cals []*CalState, on bool) []*CalState {
	if !on {
		return cals
	}
	if b := birthdayCalendar(); b != nil {
		return append(append([]*CalState{}, cals...), b)
	}
	return cals
}
