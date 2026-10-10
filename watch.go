package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gitlab.com/koushamad/tuikit/cli"
	"gitlab.com/koushamad/tuikit/fsx"
	"gitlab.com/koushamad/tuikit/notify"
)

// caltui watch: runs in the background, keeps the cache synced, and tells
// (the notify setting: susu, a command, or off) when a new event appears
// in a calendar and when an event's alert time comes. Each is told once;
// a reminder whose event has begun is never told late.

type watchState struct {
	Started  bool                 `json:"started"`
	Known    map[string]time.Time `json:"known"`    // event UIDs seen, with their start
	Reminded map[string]time.Time `json:"reminded"` // "ID#alert", with the start
}

func watchStatePath() string { return filepath.Join(dataDir(), "watch.json") }

func loadWatchState() watchState {
	st := watchState{Known: map[string]time.Time{}, Reminded: map[string]time.Time{}}
	if data, err := os.ReadFile(watchStatePath()); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	if st.Known == nil {
		st.Known = map[string]time.Time{}
	}
	if st.Reminded == nil {
		st.Reminded = map[string]time.Time{}
	}
	return st
}

func saveWatchState(st watchState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return fsx.WriteFileAtomic(watchStatePath(), data, 0o600)
}

// the new-event look reaches this far ahead
const watchAhead = 60 * 24 * time.Hour

func (a *app) cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	once := fs.Bool("once", false, "")
	every := fs.Duration("sync", 5*time.Minute, "")
	if _, err := cli.ParseArgs(fs, args); err != nil {
		return err
	}
	if !notify.On(a.cfg.Notify) {
		fmt.Fprintln(a.err, "caltui: notify is off, so watch only keeps the calendar synced (caltui config notify susu)")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	lastSync := time.Time{}
	for {
		if cfg, err := loadConfig(); err == nil {
			a.cfg = cfg
		}
		syncNow := time.Since(lastSync) >= *every
		if err := a.watchOnce(ctx, syncNow); err != nil {
			fmt.Fprintln(a.err, "caltui watch:", err)
		}
		if syncNow {
			lastSync = time.Now()
		}
		if *once {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(30 * time.Second):
		}
	}
}

// watchOnce syncs (when asked), then tells what is new and what is due.
func (a *app) watchOnce(ctx context.Context, syncNow bool) error {
	maxAge := time.Duration(-1)
	if syncNow {
		maxAge = 0
	}
	s, err := a.store(maxAge)
	if err != nil && !isOffline(err) {
		return err
	}
	if s == nil {
		return err
	}
	now := a.now()
	loc := now.Location()
	evs := storeEvents(s, now.Add(-time.Hour), now.Add(watchAhead), loc, true)
	s.Close()
	st := loadWatchState()
	events := watchEvents(evs, &st, now)
	if err := notify.Send(ctx, a.cfg.Notify, events...); err != nil {
		return err // not saved: told next time
	}
	return saveWatchState(st)
}

// watchEvents works out what to tell, and remembers it in st.
func watchEvents(evs []Event, st *watchState, now time.Time) []notify.Event {
	var out []notify.Event
	first := !st.Started
	st.Started = true
	for _, e := range evs {
		if e.Calendar == birthdaysHref {
			continue
		}
		uid := e.Calendar + "#" + e.UID
		if _, ok := st.Known[uid]; !ok {
			st.Known[uid] = e.Start
			if !first && e.Start.After(now) {
				out = append(out, notify.Event{Source: "caltui", Kind: "event", ID: "new:" + uid,
					Title: "New in your calendar: " + eventWhen(e, now) + ".", Short: eventWhen(e, now),
					At: now, Expires: e.Start})
			}
		} else if e.Start.After(st.Known[uid]) {
			st.Known[uid] = e.Start // a repeating one: its last occurrence seen
		}
		out = append(out, dueAlerts(e, st, now)...)
	}
	// forget what is long over
	for k, t := range st.Known {
		if now.Sub(t) > 30*24*time.Hour {
			delete(st.Known, k)
		}
	}
	for k, t := range st.Reminded {
		if now.Sub(t) > 3*24*time.Hour {
			delete(st.Reminded, k)
		}
	}
	return out
}

// dueAlerts: the event's alerts whose time has come, as one reminder; an
// alert of an event that has begun is dropped (said late is no help).
func dueAlerts(e Event, st *watchState, now time.Time) []notify.Event {
	var r *notify.Event
	for _, al := range e.Alerts {
		key := fmt.Sprintf("%s#%d", e.ID, al)
		if _, done := st.Reminded[key]; done {
			continue
		}
		at := e.Start.Add(-time.Duration(al) * time.Minute)
		expires := e.Start
		if al == 0 {
			expires = e.Start.Add(5 * time.Minute)
		}
		if e.AllDay {
			expires = e.End
		}
		if now.Before(at) {
			continue
		}
		st.Reminded[key] = e.Start
		if !now.Before(expires) {
			continue
		}
		text := reminderText(e, al, now)
		if r == nil || (al == 0 && !e.AllDay) {
			r = &notify.Event{Source: "caltui", Kind: "reminder", ID: "alert:" + key, Title: text,
				Short: e.Title, At: now, Expires: expires, Urgent: true}
		}
	}
	if r == nil {
		return nil
	}
	return []notify.Event{*r}
}

// eventWhen: "Dentist, Friday at 10:00", as said.
func eventWhen(e Event, now time.Time) string {
	title := strings.TrimSpace(e.Title)
	if title == "" {
		title = "an event"
	}
	day := e.Start.Format("Monday 2 January")
	y1, m1, d1 := e.Start.Date()
	y2, m2, d2 := now.Date()
	switch {
	case y1 == y2 && m1 == m2 && d1 == d2:
		day = "today"
	case e.Start.Sub(now) < 48*time.Hour && now.AddDate(0, 0, 1).Day() == d1:
		day = "tomorrow"
	case e.Start.Sub(now) < 6*24*time.Hour:
		day = e.Start.Format("Monday")
	}
	if e.AllDay {
		return title + ", " + day
	}
	return title + ", " + day + " at " + spokenClock(e.Start)
}

// reminderText says the event with its clock time, not "in 10 minutes":
// it may wait a while before it is said, and a clock time stays right.
func reminderText(e Event, alert int, now time.Time) string {
	title := strings.TrimSpace(e.Title)
	if title == "" {
		title = "An event"
	}
	place := ""
	if l := strings.TrimSpace(strings.SplitN(e.Location, "\n", 2)[0]); l != "" {
		place = ", at " + l
	}
	if e.AllDay {
		when := "today"
		if e.Start.YearDay() != now.YearDay() || e.Start.Year() != now.Year() {
			when = e.Start.Format("Monday")
			if e.Start.Sub(now) < 36*time.Hour {
				when = "tomorrow"
			}
		}
		return fmt.Sprintf("Reminder: %s, %s%s.", title, when, place)
	}
	if alert == 0 {
		return fmt.Sprintf("%s is starting now%s.", title, place)
	}
	day := ""
	if e.Start.YearDay() != now.YearDay() {
		day = " tomorrow"
	}
	return fmt.Sprintf("Reminder: %s at %s%s%s.", title, spokenClock(e.Start), day, place)
}

func spokenClock(t time.Time) string {
	if t.Minute() == 0 {
		return t.Format("3 PM")
	}
	return t.Format("3:04 PM")
}

