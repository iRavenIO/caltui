package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"gitlab.com/koushamad/tuikit/ui"
)

// The commands, for people, scripts and assistants. Each reads the cache
// and syncs first when it is more than a minute old; add and delete send
// their change at once (or leave it in the outbox when offline). --json
// prints what a program can read; IDs from it are what delete takes.

type app struct {
	out, err io.Writer
	in       *bufio.Reader
	now      func() time.Time
	cfg      Config
	connect  func(Config, Account) (*Client, error)
	isTTY    bool
	files    *fileIndex // which events have files, read when first needed
}

func newApp() *app {
	fi, _ := os.Stdin.Stat()
	return &app{out: os.Stdout, err: os.Stderr, in: bufio.NewReader(os.Stdin), now: time.Now,
		connect: accountClient, isTTY: fi != nil && fi.Mode()&os.ModeCharDevice != 0}
}

// run executes one command; ok is false when name is not one.
func (a *app) run(name string, args []string) (ok bool, err error) {
	cmds := map[string]func([]string) error{
		"today": a.cmdToday, "agenda": a.cmdAgenda, "show": a.cmdShow, "search": a.cmdSearch,
		"add": a.cmdAdd, "edit": a.cmdEdit, "delete": a.cmdDelete, "calendars": a.cmdCalendars, "sync": a.cmdSync, "watch": a.cmdWatch,
		"next": a.cmdNext, "attach": a.cmdAttach, "files": a.cmdFiles, "detach": a.cmdDetach,
	}
	f, ok := cmds[name]
	if !ok {
		return false, nil
	}
	for _, arg := range args {
		if arg == "-h" || arg == "--help" {
			return true, printCommandHelp(a.out, name)
		}
	}
	cfg, err := loadConfig()
	if err != nil {
		return true, err
	}
	a.cfg = cfg
	a.files = nil
	return true, f(args)
}

// parseArgs reads flags wherever they stand, so "add Lunch with Ali --at
// mon 1pm" works as well as the usual order. The words that are not flags
// are returned.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var flags, words []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, _, hasValue := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !strings.HasPrefix(arg, "-") || arg == "-" || fs.Lookup(name) == nil {
			if arg == "--" {
				words = append(words, args[i+1:]...)
				break
			}
			words = append(words, arg)
			continue
		}
		flags = append(flags, arg)
		if _, isBool := fs.Lookup(name).Value.(interface{ IsBoolFlag() bool }); !isBool && !hasValue && i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	if err := fs.Parse(flags); err != nil {
		return nil, err
	}
	return words, nil
}

// --- the store, synced -----------------------------------------------------------

// store opens the cache and syncs it when it is older than maxAge (0:
// always). Being offline is not an error; the cache is used as it is.
func (a *app) store(maxAge time.Duration) (*Store, error) {
	if !signedIn(a.cfg) {
		return nil, errNoPassword
	}
	s, err := openStore()
	if err != nil {
		return nil, err
	}
	if maxAge >= 0 && (maxAge == 0 || a.now().Sub(s.Synced) > maxAge || len(s.Outbox) > 0) {
		if _, err := a.sync(s); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (a *app) sync(s *Store) (SyncReport, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := syncStore(ctx, s, a.cfg.Accounts, func(acc Account) (*Client, error) { return a.connect(a.cfg, acc) })
	if err != nil {
		return rep, err
	}
	if len(rep.Failed) == len(a.cfg.Accounts) && len(rep.Failed) > 0 {
		for _, err := range rep.Failed {
			return rep, err // not one account could sync: say why
		}
	}
	for id, err := range rep.Failed {
		fmt.Fprintf(a.err, "caltui: %s: %v\n", a.cfg.accountLabel(id), err)
	}
	if rep.Offline {
		if s.Synced.IsZero() {
			return rep, errors.New("the calendars cannot be reached and nothing is cached yet")
		}
		fmt.Fprintf(a.err, "caltui: offline; showing the calendars as of %s\n", s.Synced.In(a.now().Location()).Format("Mon 2 Jan 15:04"))
	}
	for _, t := range rep.Conflicts {
		fmt.Fprintf(a.err, "caltui: %q was changed elsewhere, so your change to it was not saved\n", t)
	}
	return rep, s.Save()
}

// --- reading -------------------------------------------------------------------

func (a *app) cmdToday(args []string) error {
	fs := flag.NewFlagSet("today", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	if _, err := parseArgs(fs, args); err != nil {
		return err
	}
	return a.days(startOfDay(a.now()), 1, *asJSON)
}

func (a *app) cmdAgenda(args []string) error {
	fs := flag.NewFlagSet("agenda", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	n := fs.Int("days", 7, "")
	from := fs.String("from", "", "")
	if _, err := parseArgs(fs, args); err != nil {
		return err
	}
	if *n < 1 || *n > 366 {
		return errors.New("--days is 1 to 366")
	}
	start := startOfDay(a.now())
	if *from != "" {
		t, _, err := parseWhen(*from, a.now())
		if err != nil {
			return err
		}
		start = startOfDay(t)
	}
	return a.days(start, *n, *asJSON)
}

func (a *app) cmdShow(args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return errors.New(`which day? e.g. caltui show tomorrow`)
	}
	t, _, err := parseWhen(strings.Join(words, " "), a.now())
	if err != nil {
		return err
	}
	return a.days(startOfDay(t), 1, *asJSON)
}

func (a *app) days(start time.Time, n int, asJSON bool) error {
	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	end := start.AddDate(0, 0, n)
	events := storeEvents(s, start, end, a.now().Location(), false)
	if asJSON {
		return a.printJSON(s, events)
	}
	if len(events) == 0 {
		if n == 1 {
			fmt.Fprintf(a.out, "%s: nothing\n", a.dayName(start))
		} else {
			fmt.Fprintln(a.out, "Nothing in the next", n, "days.")
		}
		return nil
	}
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		var today []Event
		for _, e := range events {
			if e.Start.Before(d.AddDate(0, 0, 1)) && e.End.After(d) || e.Start.Equal(d) {
				today = append(today, e)
			}
		}
		if len(today) == 0 && n > 1 {
			continue
		}
		fmt.Fprintln(a.out, a.dayName(d))
		for _, e := range today {
			a.printEvent(s, e, d)
		}
		if n > 1 {
			fmt.Fprintln(a.out)
		}
	}
	return nil
}

func (a *app) cmdSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	q := strings.ToLower(strings.TrimSpace(strings.Join(words, " ")))
	if q == "" {
		return errors.New("search for what?")
	}
	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	now := a.now()
	var found []Event
	at := map[string]int{} // UID: index in found
	for _, e := range storeEvents(s, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), now.Location(), true) {
		if !strings.Contains(strings.ToLower(e.Title+"\n"+e.Location+"\n"+e.Notes), q) {
			continue
		}
		// A repeating event shows once: its next occurrence, or else its last.
		if i, ok := at[e.UID]; ok {
			if found[i].Start.Before(now) {
				found[i] = e
			}
			continue
		}
		at[e.UID] = len(found)
		found = append(found, e)
	}
	if *asJSON {
		return a.printJSON(s, found)
	}
	if len(found) == 0 {
		fmt.Fprintln(a.out, "Nothing found.")
	}
	for _, e := range found {
		fmt.Fprint(a.out, a.dayName(e.Start)+"  ")
		a.printEvent(s, e, time.Time{})
	}
	return nil
}

// cmdNext prints the next event that has not started, for a status bar.
func (a *app) cmdNext(args []string) error {
	fs := flag.NewFlagSet("next", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	if _, err := parseArgs(fs, args); err != nil {
		return err
	}
	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	now := a.now()
	var next *Event
	for _, e := range storeEvents(s, now, now.AddDate(0, 0, 8), now.Location(), false) {
		if !e.AllDay && !e.Start.Before(now) {
			next = &e
			break
		}
	}
	if *asJSON {
		if next == nil {
			fmt.Fprintln(a.out, "null")
			return nil
		}
		return a.printJSON(s, *next)
	}
	if next == nil {
		fmt.Fprintln(a.out, "Nothing in the next week.")
		return nil
	}
	at := next.Start.Format("15:04")
	if !startOfDay(next.Start).Equal(startOfDay(now)) {
		at = next.Start.Format("Mon 15:04")
	}
	fmt.Fprintf(a.out, "%s %s (in %s)\n", at, next.Title, humanDuration(next.Start.Sub(now).Round(time.Minute)))
	return nil
}

func (a *app) cmdCalendars(args []string) error {
	fs := flag.NewFlagSet("calendars", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	if _, err := parseArgs(fs, args); err != nil {
		return err
	}
	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	cals := s.Collections
	if b := birthdayCalendar(); b != nil {
		bc := *b
		bc.Hidden = !a.cfg.Birthdays
		cals = append(append([]*CalState{}, cals...), &bc)
	}
	if *asJSON {
		type cal struct {
			Name     string `json:"name"`
			Account  string `json:"account"`
			Writable bool   `json:"writable"`
			Color    string `json:"color"`
			Href     string `json:"href"`
			Hidden   bool   `json:"hidden"`
			Events   int    `json:"events"`
		}
		out := []cal{}
		for _, c := range cals {
			out = append(out, cal{Name: calendarName(a.cfg, s, c), Account: a.cfg.accountLabel(c.Account), Writable: !c.ReadOnly,
				Color: c.Color, Href: c.Href, Hidden: c.Hidden, Events: len(c.Objects)})
		}
		return a.encode(out)
	}
	for _, c := range cals {
		mark := ""
		if c.Hidden {
			mark = "  (hidden)"
		}
		if c.ReadOnly {
			mark += "  (read only)"
		}
		fmt.Fprintf(a.out, "%s %s%s\n", a.dot(c.Color), calendarName(a.cfg, s, c), mark)
	}
	return nil
}

func (a *app) cmdSync(args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("sync takes no arguments")
	}
	s, err := a.store(-1) // -1: opened without the automatic sync
	if err != nil {
		return err
	}
	defer s.Close()
	rep, err := a.sync(s)
	if err != nil {
		return err
	}
	if !rep.Offline {
		fmt.Fprintf(a.out, "Synced: %d calendars, %d events read, %d removed, %d changes sent.\n",
			len(s.Collections), rep.Fetched, rep.Removed, rep.Sent)
	}
	return nil
}

// --- writing -------------------------------------------------------------------

func (a *app) cmdAdd(args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	at := fs.String("at", "", "")
	length := fs.String("for", "", "")
	until := fs.String("until", "", "")
	allDay := fs.Bool("all-day", false, "")
	calName := fs.String("cal", "", "")
	where := fs.String("where", "", "")
	alert := fs.String("alert", "", "")
	notes := fs.String("notes", "", "")
	repeat := fs.String("repeat", "", "")
	asJSON := fs.Bool("json", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	now := a.now()
	d := Draft{Title: strings.TrimSpace(strings.Join(words, " ")), Location: *where, Notes: *notes,
		Alert: a.cfg.DefaultAlert}
	if d.Title == "" {
		return errors.New(`what is it called? e.g. caltui add Lunch with Ali --at "mon 1pm"`)
	}
	if *at == "" {
		return errors.New(`when? add --at, e.g. --at "tomorrow 10:00"`)
	}
	start, hasTime, err := parseWhen(*at, now)
	if err != nil {
		return err
	}
	d.Start, d.AllDay = start, *allDay || !hasTime
	if d.AllDay {
		d.Start = startOfDay(start)
	}
	switch {
	case *length != "" && *until != "":
		return errors.New("--for or --until, not both")
	case *length != "":
		dur, err := parseDuration(*length)
		if err != nil {
			return err
		}
		if d.AllDay {
			d.End = d.Start.AddDate(0, 0, max(1, int((dur+23*time.Hour)/(24*time.Hour))))
		} else {
			d.End = d.Start.Add(dur)
		}
	case *until != "":
		end, endHasTime, err := parseWhen(*until, d.Start)
		if err != nil {
			return err
		}
		if d.AllDay {
			d.End = startOfDay(end).AddDate(0, 0, 1) // "until fri" includes friday
		} else {
			// Read from the start: "--until 15:00" is that day, and an end
			// before the start ("--at 23:00 --until 1:00") the next.
			if !endHasTime {
				return errors.New("--until needs a time, e.g. --until 15:00")
			}
			d.End = end
		}
	case d.AllDay:
		d.End = d.Start.AddDate(0, 0, 1)
	default:
		d.End = d.Start.Add(time.Hour)
	}
	if *alert != "" {
		if strings.EqualFold(*alert, "none") {
			d.Alert = -1
		} else {
			dur, err := parseDuration(*alert)
			if err != nil {
				return fmt.Errorf("--alert: %v", err)
			}
			d.Alert = int(dur / time.Minute)
		}
	}
	switch strings.ToLower(*repeat) {
	case "", "daily", "weekly", "monthly", "yearly":
		d.Repeat = strings.ToLower(*repeat)
	default:
		return errors.New("--repeat is daily, weekly, monthly or yearly")
	}

	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	cal, err := a.pickCalendar(s, *calName)
	if err != nil {
		return err
	}
	if err := gate(a.addAction(d, cal)); err != nil {
		return err
	}
	uid, data, err := newEventICS(d, now)
	if err != nil {
		return err
	}
	href := strings.TrimSuffix(cal.Href, "/") + "/" + uid + ".ics"
	s.Queue(Change{Op: "put", Collection: cal.Href, Href: href, Data: data, Title: d.Title})
	if err := s.Save(); err != nil {
		return err
	}
	if _, err := a.sync(s); err != nil {
		return fmt.Errorf("the event is saved here and will be sent with the next sync: %v", err)
	}
	var added Event
	for _, e := range storeEvents(s, d.Start.Add(-time.Minute), d.End.Add(time.Minute), now.Location(), true) {
		if e.UID == uid {
			added = e
			break
		}
	}
	if *asJSON {
		return a.printJSON(s, added)
	}
	fmt.Fprint(a.out, "Added: ")
	a.printEvent(s, added, time.Time{})
	if s.Pending(href) {
		fmt.Fprintln(a.out, "(offline: it goes to iCloud with the next sync)")
	}
	return nil
}

func (a *app) cmdEdit(args []string) error {
	fs := flag.NewFlagSet("edit", flag.ContinueOnError)
	title := fs.String("title", "", "")
	at := fs.String("at", "", "")
	length := fs.String("for", "", "")
	until := fs.String("until", "", "")
	allDay := fs.Bool("all-day", false, "")
	timed := fs.Bool("timed", false, "")
	calName := fs.String("cal", "", "")
	where := fs.String("where", "", "")
	alert := fs.String("alert", "", "")
	notes := fs.String("notes", "", "")
	repeat := fs.String("repeat", "", "")
	all := fs.Bool("all", false, "")
	asJSON := fs.Bool("json", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return errors.New("which event? its title or ID; see caltui edit --help")
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if len(set) == 0 || len(set) == 1 && set["json"] {
		return errors.New("nothing to change; see caltui edit --help")
	}
	if *allDay && *timed {
		return errors.New("--all-day or --timed, not both")
	}
	if set["for"] && set["until"] {
		return errors.New("--for or --until, not both")
	}

	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	now := a.now()
	e, err := findEventRef(s, strings.Join(words, " "), now)
	if err != nil {
		return err
	}
	onlyThis := e.Repeats && !*all
	if onlyThis && (set["repeat"] || set["cal"]) {
		return errors.New("--repeat and --cal change the whole repeating event: add --all")
	}

	d := draftOf(e)
	if set["title"] {
		d.Title = *title
	}
	if set["where"] {
		d.Location = *where
	}
	if set["notes"] {
		d.Notes = *notes
	}
	length0 := e.End.Sub(e.Start)
	switch {
	case *allDay:
		d.AllDay = true
	case *timed:
		if !e.AllDay {
			break
		}
		if !set["at"] {
			return errors.New("say when it starts: --at 10:00")
		}
		d.AllDay, length0 = false, time.Hour
	}
	if set["at"] {
		start, hasDay, hasTime, err := parseWhenParts(*at, now)
		if err != nil {
			return err
		}
		if !hasDay {
			// A time alone keeps the event's day: --at 10:00.
			start, _, _, _ = parseWhenParts(*at, startOfDay(e.Start))
		}
		if !hasTime && !d.AllDay {
			// A new day only: the same time of day as before.
			start = startOfDay(start).Add(e.Start.Sub(startOfDay(e.Start)))
		}
		if hasTime && e.AllDay && !*allDay {
			d.AllDay, length0 = false, time.Hour
		}
		d.Start = start
	}
	if d.AllDay {
		days := max(1, int((length0+12*time.Hour)/(24*time.Hour)))
		if !e.AllDay {
			days = max(1, dayIndex(e.Start, e.End.Add(-time.Second))+1)
		}
		d.Start = startOfDay(d.Start)
		d.End = d.Start.AddDate(0, 0, days)
	} else {
		d.End = d.Start.Add(length0)
	}
	if set["for"] {
		dur, err := parseDuration(*length)
		if err != nil {
			return err
		}
		if d.AllDay {
			d.End = d.Start.AddDate(0, 0, max(1, int((dur+23*time.Hour)/(24*time.Hour))))
		} else {
			d.End = d.Start.Add(dur)
		}
	}
	if set["until"] {
		end, endHasTime, err := parseWhen(*until, d.Start)
		if err != nil {
			return err
		}
		if d.AllDay {
			d.End = startOfDay(end).AddDate(0, 0, 1)
		} else if !endHasTime {
			return errors.New("--until needs a time, e.g. --until 15:00")
		} else {
			d.End = end
		}
	}
	if !d.End.After(d.Start) {
		return errors.New("the event has to end after it starts")
	}
	if set["alert"] {
		if strings.EqualFold(*alert, "none") {
			d.Alert = alertNone
		} else {
			dur, err := parseDuration(*alert)
			if err != nil {
				return fmt.Errorf("--alert: %v", err)
			}
			d.Alert = int(dur / time.Minute)
		}
	}
	if set["repeat"] {
		switch r := strings.ToLower(*repeat); r {
		case "none", "never":
			d.Repeat = ""
		case "daily", "weekly", "monthly", "yearly":
			d.Repeat = r
		default:
			return errors.New("--repeat is none, daily, weekly, monthly or yearly")
		}
	}
	calHref := ""
	if set["cal"] {
		c, err := a.pickCalendar(s, *calName)
		if err != nil {
			return err
		}
		calHref = c.Href
	}

	if err := gate(a.editAction(e, d, calHref, onlyThis)); err != nil {
		return err
	}
	if err := queueEdit(s, e, d, calHref, onlyThis); err != nil {
		return err
	}
	if err := s.Save(); err != nil {
		return err
	}
	if _, err := a.sync(s); err != nil {
		return fmt.Errorf("saved here; it goes to iCloud with the next sync: %v", err)
	}
	var edited Event
	for _, ev := range storeEvents(s, d.Start.Add(-time.Minute), d.End.Add(time.Minute), now.Location(), true) {
		if ev.UID == e.UID && ev.Start.Equal(d.Start) {
			edited = ev
			break
		}
	}
	if *asJSON {
		return a.printJSON(s, edited)
	}
	fmt.Fprint(a.out, "Saved: ")
	a.printEvent(s, edited, time.Time{})
	if s.Pending(edited.Href) {
		fmt.Fprintln(a.out, "(offline: it goes to iCloud with the next sync)")
	}
	return nil
}

func (a *app) pickCalendar(s *Store, name string) (*CalState, error) {
	if name == "" {
		name = a.cfg.DefaultCalendar
	}
	if name == "" {
		for _, c := range s.Collections {
			if !c.ReadOnly {
				return c, nil
			}
		}
		return nil, errors.New("there are no calendars to write to yet; run caltui sync")
	}
	c, err := findCalendar(s, a.cfg, name)
	if err != nil {
		return nil, err
	}
	if c.ReadOnly {
		return nil, fmt.Errorf("%s cannot be written to (it is shared to read only)", c.Name)
	}
	return c, nil
}

// findCalendar finds a calendar by name (any case), or ACCOUNT/NAME when
// two accounts have one of that name ("Google/Work", "icloud/Home").
func findCalendar(s *Store, cfg Config, name string) (*CalState, error) {
	acct, cal, scoped := strings.Cut(name, "/")
	if c := s.Collection(name); c != nil && c.Href == name {
		return c, nil
	}
	var hits []*CalState
	for _, c := range s.Collections {
		if strings.EqualFold(c.Name, name) {
			hits = append(hits, c)
			continue
		}
		if scoped && strings.EqualFold(c.Name, cal) {
			if a, err := cfg.findAccount(acct); err == nil && a.ID() == c.Account {
				hits = append(hits, c)
			} else if strings.EqualFold(cfg.accountLabel(c.Account), acct) {
				hits = append(hits, c)
			}
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		var names []string
		for _, c := range s.Collections {
			names = append(names, calendarName(cfg, s, c))
		}
		return nil, fmt.Errorf("no calendar %q; there are: %s", name, strings.Join(names, ", "))
	}
	var names []string
	for _, c := range hits {
		names = append(names, cfg.accountLabel(c.Account)+"/"+c.Name)
	}
	return nil, fmt.Errorf("%q is a calendar in more than one account: %s", name, strings.Join(names, ", "))
}

// calendarName is a calendar's name, with its account when another
// account has a calendar of the same name.
func calendarName(cfg Config, s *Store, c *CalState) string {
	for _, o := range s.Collections {
		if o != c && strings.EqualFold(o.Name, c.Name) {
			return cfg.accountLabel(c.Account) + "/" + c.Name
		}
	}
	return c.Name
}

func (a *app) cmdDelete(args []string) error {
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "")
	all := fs.Bool("all", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return errors.New("which event? its title or ID: caltui delete \"Lunch with Ali\"")
	}
	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	e, err := findEventRef(s, strings.Join(words, " "), a.now())
	if err != nil {
		return err
	}
	what := fmt.Sprintf("%q on %s", e.Title, a.when(e))
	if e.Repeats {
		if *all {
			what = fmt.Sprintf("every %q (the whole repeating event)", e.Title)
		} else {
			what += " (only this one; --all for every one)"
		}
	}
	if err := gate(a.deleteAction(e, *all)); err != nil {
		return err
	}
	if !*yes {
		if !a.isTTY {
			return errors.New("add --yes to delete without asking")
		}
		fmt.Fprintf(a.out, "Delete %s? [y/N] ", what)
		ans, _ := a.in.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			return errors.New("not deleted")
		}
	}
	if err := queueDelete(s, e, *all); err != nil {
		return err
	}
	if err := s.Save(); err != nil {
		return err
	}
	rep, err := a.sync(s)
	if err != nil {
		return fmt.Errorf("deleted here; it goes to iCloud with the next sync: %v", err)
	}
	if len(rep.Conflicts) == 0 {
		fmt.Fprintf(a.out, "Deleted %s.\n", what)
	}
	return nil
}

// findEventRef finds an event by ID or title, a year back and two ahead;
// of a repeating one the next occurrence from today.
func findEventRef(s *Store, ref string, now time.Time) (Event, error) {
	return resolveEvent(storeEvents(s, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), now.Location(), true), ref, startOfDay(now))
}

// findEvent finds an occurrence by its ID, a year back and two ahead.
func findEvent(s *Store, id string, now time.Time) (Event, bool) {
	for _, e := range storeEvents(s, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), now.Location(), true) {
		if e.ID == id {
			return e, true
		}
	}
	return Event{}, false
}

// --- printing ------------------------------------------------------------------

type jsonEvent struct {
	Event
	CalendarName string   `json:"calendar_name"`
	Files        []string `json:"files,omitempty"` // names of the files kept for it on this computer
}

func (a *app) printJSON(s *Store, v any) error {
	conv := func(e Event) jsonEvent {
		je := jsonEvent{Event: e, Files: a.filesOf(e.ID)}
		if c := s.Collection(e.Calendar); c != nil {
			je.CalendarName = c.Name
		} else if e.Calendar == birthdaysHref {
			je.CalendarName = "Birthdays"
		}
		return je
	}
	switch v := v.(type) {
	case Event:
		return a.encode(conv(v))
	case []Event:
		out := make([]jsonEvent, 0, len(v))
		for _, e := range v {
			out = append(out, conv(e))
		}
		return a.encode(out)
	}
	return a.encode(v)
}

func (a *app) encode(v any) error {
	enc := json.NewEncoder(a.out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// printEvent prints one line: time, title, place, calendar, ID. On day
// (when given), a multi-day event shows what part of it falls that day.
func (a *app) printEvent(s *Store, e Event, day time.Time) {
	when := "all-day     "
	if !e.AllDay {
		start, end := e.Start.Format("15:04"), e.End.Format("15:04")
		if !day.IsZero() && e.Start.Before(day) {
			start = "  ..."
		}
		if !day.IsZero() && !e.End.Before(day.AddDate(0, 0, 1)) {
			end = "..."
		}
		when = start + "-" + end
		if e.End.Equal(e.Start) {
			when = start + "      "
		}
	}
	line := when + "  " + a.dot(colorOf(s, e)) + " " + e.Title
	if e.Location != "" {
		line += "  @ " + strings.ReplaceAll(e.Location, "\n", ", ")
	}
	if e.Repeats {
		line += "  ↻"
	}
	if len(a.filesOf(e.ID)) > 0 {
		line += "  ⎘"
	}
	fmt.Fprintf(a.out, "  %s  %s\n", line, a.faint("["+e.ID+"]"))
}

func colorOf(s *Store, e Event) string {
	if c := s.Collection(e.Calendar); c != nil {
		return c.Color
	}
	return ""
}

func (a *app) dayName(t time.Time) string {
	today := startOfDay(a.now())
	switch startOfDay(t).Sub(today).Round(time.Hour) / (24 * time.Hour) {
	case 0:
		return "Today, " + t.Format("Monday 2 January")
	case 1:
		return "Tomorrow, " + t.Format("Monday 2 January")
	case -1:
		return "Yesterday, " + t.Format("Monday 2 January")
	}
	if t.Year() != today.Year() {
		return t.Format("Monday 2 January 2006")
	}
	return t.Format("Monday 2 January")
}

func (a *app) when(e Event) string {
	if e.AllDay {
		return e.Start.Format("Mon 2 Jan")
	}
	return e.Start.Format("Mon 2 Jan 15:04")
}

// dot is a calendar's colour as a coloured ●, when output is a terminal.
func (a *app) dot(hex string) string {
	r, g, b, ok := ui.RGB(hex)
	if !ok || !a.colors() {
		return "●"
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm●\x1b[0m", r, g, b)
}

func (a *app) faint(s string) string {
	if !a.colors() {
		return s
	}
	return "\x1b[2m" + s + "\x1b[0m"
}

func (a *app) colors() bool {
	if !a.cfg.Colors || os.Getenv("NO_COLOR") != "" {
		return false
	}
	f, ok := a.out.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func startOfDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d/time.Minute))
	case d < 24*time.Hour:
		h, m := int(d/time.Hour), int(d%time.Hour/time.Minute)
		if m == 0 {
			return fmt.Sprintf("%dh", h)
		}
		return fmt.Sprintf("%dh %dm", h, m)
	}
	days, h := int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour)
	out := "1 day"
	if days > 1 {
		out = fmt.Sprintf("%d days", days)
	}
	if h > 0 && days < 3 {
		out += fmt.Sprintf(" %dh", h)
	}
	return out
}

// --- help ----------------------------------------------------------------------

var commandHelp = map[string]string{
	"today": `caltui today [--json]

Today's events, all-day ones first. --json prints them for programs, each
with the ID that show, edit and delete take.`,
	"agenda": `caltui agenda [--days 7] [--from WHEN] [--json]

The events of the coming days (1 to 366), from today or from WHEN.

  caltui agenda
  caltui agenda --days 30 --from "next monday"`,
	"show": `caltui show WHEN [--json]

One day's events. WHEN as you would say it: tomorrow, fri, oct 12,
2026-10-12, "next monday".`,
	"search": `caltui search TEXT [--json]

Events whose title, place or notes contain TEXT, a year back and two
ahead. A repeating event is shown once, at its next time.`,
	"add": `caltui add TITLE --at WHEN [options]

  --at WHEN          when it starts: "tomorrow 10:00", "fri 2pm", "oct 12"
                     (a day without a time makes an all-day event)
  --for LENGTH       how long: 30m, 1h30m, "2 hours", "3 days" (default 1h)
  --until WHEN       or when it ends: 15:00, "fri 17:00"
  --all-day          an all-day event
  --cal NAME         the calendar (default: default_calendar, or the first)
  --where TEXT       the place
  --alert LENGTH     an alert this long before; none for no alert
  --notes TEXT       notes
  --repeat EVERY     daily, weekly, monthly or yearly
  --json             print the new event as JSON

The title is the words that are not options, so quotes are not needed:

  caltui add Lunch with Ali --at "mon 1pm" --where "Cafe Loetje"
  caltui add Holiday --at "dec 24" --for "3 days" --cal Family`,
	"edit": `caltui edit EVENT [options]

EVENT is its title (or part of it) or its ID; of a repeating event, the
next time it happens. Quotes are not needed: caltui edit Lunch --at 2pm.

Changes only what is given; everything else stays as it is.

  --title TEXT       a new title
  --at WHEN          a new start; the length stays. A day alone keeps the
                     time of day: --at fri moves it to Friday
  --for LENGTH       a new length
  --until WHEN       a new end
  --all-day          make it all-day; --timed (with --at) the other way
  --where TEXT       a new place ("" to clear)
  --notes TEXT       new notes ("" to clear)
  --alert LENGTH     a new alert; none to remove the alerts
  --repeat EVERY     none, daily, weekly, monthly or yearly (needs --all)
  --cal NAME         move it to another calendar (needs --all for a repeat)
  --all              of a repeating event, change every occurrence (the
                     time change is applied to the whole series); without
                     it, only this one
  --json             print the event as JSON

  caltui edit Dentist --at "tomorrow 11:00"
  caltui edit Learning Dutch --title "Dutch class" --all`,
	"delete": `caltui delete EVENT [--all] [--yes]

Deletes an event, named by its title (or part of it) or ID (it asks
first; --yes does not). Of a repeating event only its next time, unless
--all.`,
	"attach": `caltui attach EVENT FILE... [--json]

Keeps copies of files on an event: a report, a recording. EVENT is its title
(or part of it) or its ID, as for edit. Each FILE is copied, not moved, into
a folder of this computer for the event, under its own name (a name that is
taken becomes "name 2.ext"). The files are not sent to the calendar's server
and are not synced; they stay when the event is deleted.

  caltui attach Standup notes.md call.m4a
  caltui attach 3f2a9c01b7de report.pdf --json

--json prints the event, with the names of its files in "files".`,
	"files": `caltui files EVENT [--json]

The files kept on an event with attach: name, size and path. --json prints
a list of {name, size, path}.`,
	"detach": `caltui detach EVENT NAME [--yes]

Removes one file kept on an event (it asks first; --yes does not). Only the
copy on this computer goes; the file you attached it from stays.`,
	"calendars": `caltui calendars [--json]

The calendars, with their colour, and which are hidden in the window.`,
	"watch": `caltui watch [--sync 5m] [--once]

Stays in the background: syncs every --sync, and tells what the notify setting
names (susu, or a command that gets the events as JSON) when a new event
appears in a calendar and when an event's alert time comes. Each is told once;
a reminder for an event that has begun is not told late.`,
	"sync": `caltui sync

Sends changes made offline and reads what changed in iCloud. The other
commands do this by themselves when the cache is over a minute old.`,
	"next": `caltui next [--json]

The next event that has not started, for a status bar: "14:00 Dentist
(in 25 min)". --json prints it (or null).`,
	"login": `caltui login [icloud|google]

Adds an account; without a kind it asks. caltui holds several at once.

iCloud: caltui opens Apple's account page, where you make an
app-specific password (your normal password does not work); when you
copy it, caltui takes it from the clipboard.

Google: caltui opens Google's sign-in in the browser; choose the account
and allow caltui, and the browser comes back to caltui by itself.

Either sign-in is kept in the system keychain.`,
	"accounts": `caltui accounts

The accounts caltui is signed in to, with how many calendars each has.`,
	"logout": `caltui logout [ACCOUNT]

Signs out of one account and forgets its sign-in and cached calendars.
ACCOUNT is icloud, google or an address; it may be left out when there
is only one account.`,
	"config": `caltui config [KEY [VALUE]]

Without arguments, every setting and its value; with KEY, its value; with
KEY VALUE, sets it (an empty VALUE removes it). The file is
~/.config/caltui/config.`,
}

func printCommandHelp(w io.Writer, name string) error {
	h, ok := commandHelp[name]
	if !ok {
		return fmt.Errorf("no command %q; see caltui help", name)
	}
	fmt.Fprintln(w, h)
	return nil
}
