package main

import (
	"bufio"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/cmdline"
)

// The command line, as in vim: ":" and a command. It takes every caltui
// command (":add Lunch --at mon 1pm") and the window's own (":goto oct 12",
// ":week", ":q"). edit and delete without an ID mean the selected event.
// Tab completes, up and down go through the history.

// windowCommands are the commands only the window has, with their help.
var windowCommands = [][2]string{
	{"goto WHEN", "go to a day: :goto fri, :goto oct 12, :goto 2027-01-01 (also g)"},
	{"today", "go to today (also t)"},
	{"day / week / month / year", "change the view (also 1 2 3 4)"},
	{"new [TITLE]", "a new event at the selected time, in the form (also n)"},
	{"open", "the selected event's details (also enter)"},
	{"hide NAME / unhide NAME", "hide or show a calendar"},
	{"set KEY VALUE", "a setting, as caltui config (week_start, day_start, ...)"},
	{"login [icloud|google]", "add an account (sign in)"},
	{"accounts", "the accounts and their calendars"},
	{"help [COMMAND]", "every key and command, or one command's options (also ?)"},
	{"q / quit", "leave caltui"},
}

// cliCommands are caltui's terminal commands, also usable here.
var cliCommands = []string{"add", "edit", "delete", "search", "show", "agenda", "next", "calendars", "sync"}

func historyPath() string { return filepath.Join(dataDir(), "history") }

func (m *model) openCmdline(text string) {
	if m.cmd == nil {
		m.cmd = cmdline.New(historyPath())
	}
	m.popup = popCmdline
	m.cmd.Open(text, m)
}

func (m *model) cmdlineKey(k tea.KeyMsg) tea.Cmd {
	switch res, line := m.cmd.Key(k, m); res {
	case cmdline.Run:
		m.popup = popNone
		return m.execute(line)
	case cmdline.Closed:
		m.popup = popNone
	}
	return nil
}

// Suggest and Hint are caltui's side of the command line (cmdline.Provider).
func (m *model) Suggest(*cmdline.Line) ([]cmdline.Suggestion, int) { return m.suggest() }
func (m *model) Hint(text string) string                           { return m.cmdHint(text) }

// allCommandNames is every command the line takes, for completion.
func allCommandNames() []string {
	names := append([]string{}, cliCommands...)
	names = append(names, "goto", "today", "day", "week", "month", "year", "new", "open", "hide", "unhide",
		"set", "login", "accounts", "help", "quit", "q")
	sort.Strings(names)
	return names
}

// commandFlags are the options each command takes, for the menu.
var commandFlags = map[string][][2]string{
	"add": {{"--at", "when it starts"}, {"--for", "how long: 30m, 1h30m"}, {"--until", "when it ends"},
		{"--all-day", "an all-day event"}, {"--cal", "the calendar"}, {"--where", "the place"},
		{"--alert", "an alert before: 15m, none"}, {"--notes", "notes"}, {"--repeat", "daily, weekly, monthly, yearly"}},
	"edit": {{"--title", "a new title"}, {"--at", "a new start (a day alone keeps the time)"},
		{"--for", "a new length"}, {"--until", "a new end"}, {"--all-day", "make it all-day"},
		{"--timed", "not all-day (with --at)"}, {"--cal", "move it to a calendar"}, {"--where", "a new place"},
		{"--alert", "a new alert, or none"}, {"--notes", "new notes"}, {"--repeat", "none, daily, weekly ... (with --all)"},
		{"--all", "every time it repeats, not only this one"}},
	"delete": {{"--all", "every time it repeats, not only this one"}, {"--yes", "without asking"}},
	"agenda": {{"--days", "how many days"}, {"--from", "from which day"}},
}

// eventCommands take an event (by name) as their first argument.
var eventCommands = map[string]bool{"edit": true, "e": true, "delete": true, "del": true, "rm": true, "open": true, "o": true}

// suggest works out what the word at the cursor could be, and where that
// word starts.
func (m *model) suggest() ([]cmdline.Suggestion, int) {
	c := m.cmd
	before := string([]rune(c.Text)[:c.Cursor])
	fields := strings.Fields(before)
	typing := !strings.HasSuffix(before, " ") && len(fields) > 0
	word := ""
	if typing {
		word = fields[len(fields)-1]
	}
	from := c.Cursor - len([]rune(word))
	prev := ""
	if n := len(fields); typing && n >= 2 {
		prev = fields[n-2]
	} else if !typing && n > 0 {
		prev = fields[n-1]
	}
	match := func(opts []cmdline.Suggestion, q string) []cmdline.Suggestion {
		var out []cmdline.Suggestion
		for _, o := range opts {
			if strings.HasPrefix(strings.ToLower(o.Insert), strings.ToLower(q)) {
				out = append(out, o)
			}
		}
		return out
	}

	// The command itself.
	if len(fields) == 0 || len(fields) == 1 && typing {
		var opts []cmdline.Suggestion
		for _, n := range allCommandNames() {
			opts = append(opts, cmdline.Suggestion{Insert: n, Label: n, Detail: commandSummary(n)})
		}
		return match(opts, word), from
	}
	name := strings.ToLower(fields[0])

	// The value after an option.
	switch prev {
	case "--cal":
		return match(m.calendarSuggestions(), word), from
	case "--repeat":
		var opts []cmdline.Suggestion
		for _, v := range []string{"none", "daily", "weekly", "monthly", "yearly"} {
			opts = append(opts, cmdline.Suggestion{Insert: v, Label: v})
		}
		return match(opts, word), from
	case "--alert":
		var opts []cmdline.Suggestion
		for _, v := range []string{"none", "0m", "5m", "10m", "15m", "30m", "1h", "2h", "1d"} {
			opts = append(opts, cmdline.Suggestion{Insert: v, Label: v})
		}
		return match(opts, word), from
	}
	if strings.HasPrefix(word, "-") || !typing && strings.HasSuffix(before, " -") {
		var opts []cmdline.Suggestion
		for _, f := range commandFlags[name] {
			opts = append(opts, cmdline.Suggestion{Insert: f[0], Label: f[0], Detail: f[1]})
		}
		return match(opts, word), from
	}

	switch {
	case eventCommands[name]:
		// Events by name, while no option has been typed yet.
		for _, f := range fields[1:] {
			if strings.HasPrefix(f, "-") {
				return nil, from
			}
		}
		lead := strings.TrimLeft(before, " ")
		rem := lead[len(fields[0]):]
		start := len([]rune(before)) - len([]rune(lead)) + len([]rune(fields[0])) + len(rem) - len(strings.TrimLeft(rem, " "))
		q := strings.Trim(strings.TrimSpace(string([]rune(before)[start:])), `"`)
		if _, taken := c.Picked[q]; taken && strings.HasSuffix(before, " ") {
			return nil, start // a whole name: options come next
		}
		return m.eventSuggestions(q), start
	case name == "hide" || name == "unhide":
		start := len([]rune(fields[0])) + 1
		return match(m.calendarSuggestions(), strings.TrimSpace(string([]rune(before)[min(start, len([]rune(before))):]))), start
	case name == "set" && len(fields) <= 2:
		var opts []cmdline.Suggestion
		for _, k := range sortedKeys(configKeys) {
			opts = append(opts, cmdline.Suggestion{Insert: k, Label: k, Detail: configKeys[k]})
		}
		return match(opts, word), from
	case name == "help" && len(fields) <= 2:
		var opts []cmdline.Suggestion
		for _, n := range allCommandNames() {
			opts = append(opts, cmdline.Suggestion{Insert: n, Label: n, Detail: commandSummary(n)})
		}
		return match(opts, word), from
	}
	return nil, from
}

func (m *model) calendarSuggestions() []cmdline.Suggestion {
	var out []cmdline.Suggestion
	if m.store == nil {
		return nil
	}
	for _, c := range m.store.Collections {
		ins := c.Name
		if strings.Contains(ins, " ") {
			ins = `"` + ins + `"`
		}
		out = append(out, cmdline.Suggestion{Insert: ins, Label: c.Name, Color: m.calColor(c.Href)})
	}
	return out
}

// eventSuggestions are the events whose title contains q: each once, at
// its time on or after the selected day (else its last), the selected
// day's first, then the soonest.
func (m *model) eventSuggestions(q string) []cmdline.Suggestion {
	if m.store == nil {
		return nil
	}
	now := m.now()
	base := m.day
	q = strings.ToLower(q)
	pick := map[string]Event{}
	var order []string
	for _, e := range collectEvents(m.store.Collections, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), false, m.parse) {
		if q != "" && !strings.Contains(strings.ToLower(e.Title), q) {
			continue
		}
		cur, seen := pick[e.UID]
		if !seen {
			order = append(order, e.UID)
			pick[e.UID] = e
		} else if cur.Start.Before(base) {
			pick[e.UID] = e
		}
	}
	evs := make([]Event, 0, len(order))
	for _, uid := range order {
		evs = append(evs, pick[uid])
	}
	sort.SliceStable(evs, func(i, j int) bool {
		di, dj := !evs[i].Start.Before(base), !evs[j].Start.Before(base)
		if di != dj {
			return di
		}
		if di {
			return evs[i].Start.Before(evs[j].Start)
		}
		return evs[i].Start.After(evs[j].Start)
	})
	var out []cmdline.Suggestion
	for _, e := range evs {
		ins := e.Title
		if strings.ContainsAny(ins, ` "'`) {
			ins = `"` + strings.ReplaceAll(ins, `"`, `\"`) + `"`
		}
		when := e.Start.Format("Mon 2 Jan")
		if !e.AllDay {
			when += e.Start.Format(" 15:04")
		}
		if e.Repeats {
			when += " ↻"
		}
		out = append(out, cmdline.Suggestion{Insert: ins, Label: e.Title, Detail: when, Color: m.calColor(e.Calendar), ID: e.ID})
	}
	return out
}

func sortedKeys(mp map[string]string) []string {
	var ks []string
	for k := range mp {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// commandSummary is a few words on what a command does.
func commandSummary(name string) string {
	return map[string]string{
		"add": "a new event", "edit": "change an event", "delete": "delete an event", "search": "find events",
		"show": "go to a day", "agenda": "the coming days as a list", "next": "the next event",
		"calendars": "the calendars", "sync": "sync with iCloud", "goto": "go to a day", "today": "go to today",
		"day": "day view", "week": "week view", "month": "month view", "year": "year view",
		"new": "the form for a new event", "open": "an event's details", "hide": "hide a calendar",
		"unhide": "show a calendar", "set": "a setting", "help": "keys and commands", "quit": "leave caltui",
		"login": "add an account: icloud or google", "accounts": "the accounts",
		"q": "leave caltui",
	}[name]
}

// cmdHint is a short line under the prompt: what the command takes.
func (m *model) cmdHint(text string) string {
	f := strings.Fields(text)
	if len(f) == 0 {
		return "a command: add, edit, delete, goto, search, week, help ...  (tab or ↑↓ choose, enter takes)"
	}
	name := f[0]
	for _, w := range windowCommands {
		for _, n := range strings.Split(w[0], " / ") {
			if strings.Fields(n)[0] == name {
				return w[0] + ": " + w[1]
			}
		}
	}
	if h, ok := commandHelp[name]; ok {
		first := strings.SplitN(h, "\n", 2)[0]
		if name == "edit" || name == "delete" {
			first += "   (no EVENT: the selected one)"
		}
		return first
	}
	// Half a name: what it would be, when there is only one.
	if len(f) == 1 && !strings.HasSuffix(text, " ") {
		var hits []string
		for _, n := range allCommandNames() {
			if strings.HasPrefix(n, name) {
				hits = append(hits, n)
			}
		}
		if len(hits) == 1 {
			return m.cmdHint(hits[0])
		}
	}
	return ""
}

// execute runs one command line.
func (m *model) execute(line string) tea.Cmd {
	args, err := cmdline.SplitArgs(line)
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	if len(args) == 0 {
		return nil
	}
	name, rest := strings.ToLower(args[0]), args[1:]
	switch name {
	case "q", "quit", "q!", "wq", "x", "exit":
		return tea.Quit
	case "today", "t":
		m.today()
		return nil
	case "goto", "go", "g", "show":
		if len(rest) == 0 {
			m.setStatus("go where? :goto fri, :goto oct 12, :goto 2027-01-01", true)
			return nil
		}
		t, _, err := parseWhen(strings.Join(rest, " "), m.now())
		if err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		m.setDay(t)
		m.slot = -1
		m.follow = true
		m.setStatus("", false)
		return nil
	case "day", "d", "week", "w", "month", "m", "year", "y":
		m.view = map[string]viewKind{"day": vDay, "d": vDay, "week": vWeek, "w": vWeek,
			"month": vMonth, "m": vMonth, "year": vYear, "y": vYear}[name]
		m.follow = true
		return nil
	case "new", "n":
		m.newEvent()
		if len(rest) > 0 {
			m.form.fields[ffTitle].input.SetValue(strings.Join(rest, " "))
			m.form.fields[ffTitle].input.CursorEnd()
		}
		return nil
	case "open", "o":
		if len(rest) > 0 {
			e, err := m.resolveRef(strings.Join(rest, " "))
			if err != nil {
				m.setStatus(err.Error(), true)
				return nil
			}
			m.setDay(e.Start)
			m.sel, m.follow = e.ID, true
			m.detail, m.popup = e, popDetail
			return nil
		}
		return m.enter()
	case "hide", "unhide":
		c := m.calendarNamed(strings.Join(rest, " "))
		if c == nil {
			m.setStatus("no calendar "+strings.Join(rest, " "), true)
			return nil
		}
		if c.Hidden == (name == "hide") {
			return nil
		}
		return m.toggleCalendar(c.Href)
	case "set":
		if len(rest) < 1 {
			m.setStatus("set KEY VALUE; :help set", true)
			return nil
		}
		if err := setConfigValue(rest[0], strings.Join(rest[1:], " ")); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		if cfg, err := loadConfig(); err == nil {
			m.cfg = cfg
		}
		m.setStatus(rest[0]+" = "+configValue(m.cfg, rest[0]), false)
		return nil
	case "help", "h", "?":
		if len(rest) > 0 {
			if h, ok := commandHelp[rest[0]]; ok {
				m.showOutput(":help "+rest[0], h)
				return nil
			}
		}
		m.popup, m.helpTop = popHelp, 0
		return nil
	case "search", "find", "/":
		m.openSearch()
		m.search.query = strings.Join(rest, " ")
		m.search.results = m.searchEvents(m.search.query)
		return nil
	case "r", "refresh":
		return m.startSync("Synced")
	case "login":
		if len(rest) > 0 {
			m.loginKind = strings.ToLower(rest[0])
		}
		return m.runLogin()
	case "accounts":
		var b strings.Builder
		accountsCmd(&b, m.cfg)
		m.showOutput(":accounts", strings.TrimRight(b.String(), "\n"))
		return nil
	case "edit", "e", "delete", "del", "rm":
		if name == "e" {
			name = "edit"
		}
		if name == "del" || name == "rm" {
			name = "delete"
		}
		// The event: the words before the options, a name or an ID; none
		// means the selected one.
		n := 0
		for n < len(rest) && !strings.HasPrefix(rest[n], "-") {
			n++
		}
		ref := strings.Join(rest[:n], " ")
		id := m.sel
		if ref != "" {
			e, err := m.resolveRef(ref)
			if err != nil {
				m.setStatus(err.Error(), true)
				return nil
			}
			id = e.ID
		} else if id == "" {
			m.setStatus("which event? :"+name+" and its name (tab lists them), or select one first", true)
			return nil
		}
		rest = append([]string{id}, rest[n:]...)
		if name == "delete" && !contains(rest, "--yes") {
			// In the window, deleting asks as the x key does.
			if e, ok := m.findEventAnywhere(rest[0]); ok {
				m.sel = e.ID
				if contains(rest, "--all") || !e.Repeats {
					return m.confirmDelete(e, true)
				}
				return m.deleteSelected()
			}
		}
	}
	if !contains(cliCommands, name) {
		m.setStatus(fmt.Sprintf("no command %q; :help lists them", name), true)
		return nil
	}
	if name == "sync" {
		return m.startSync("Synced")
	}
	// A caltui command, run as in the terminal; what it prints is shown.
	m.syncing = true
	m.setStatus(":"+line+" …", false)
	now := m.now
	return func() tea.Msg {
		var out strings.Builder
		a := &app{out: &out, err: &out, in: bufio.NewReader(strings.NewReader("")), now: now,
			connect: accountClient}
		_, err := a.run(name, rest)
		return cmdDoneMsg{line: line, out: strings.TrimRight(out.String(), "\n"), err: err}
	}
}

type cmdDoneMsg struct {
	line, out string
	err       error
}

func (m *model) cmdDone(msg cmdDoneMsg) {
	m.syncing = false
	m.reload()
	switch {
	case msg.err != nil:
		m.setStatus(msg.err.Error(), true)
	case !strings.Contains(msg.out, "\n"):
		m.setStatus(msg.out, false)
	default:
		m.setStatus("", false)
		m.showOutput(":"+msg.line, msg.out)
	}
}

func (m *model) showOutput(title, text string) {
	m.output = &outputState{title: title, lines: strings.Split(text, "\n")}
	m.popup = popOutput
}

type outputState struct {
	title string
	lines []string
	top   int
}

// resolveRef finds the event a command names: one taken from the menu, an
// ID, or a title (the time on or after the selected day).
func (m *model) resolveRef(ref string) (Event, error) {
	if id, ok := m.cmd.Picked[ref]; ok {
		ref = id
	}
	if m.store == nil {
		return Event{}, errors.New("nothing is loaded yet")
	}
	now := m.now()
	return resolveEvent(collectEvents(m.store.Collections, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), true, m.parse), ref, m.day)
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func (m *model) calendarNamed(name string) *CalState {
	if m.store == nil || name == "" {
		return nil
	}
	return m.store.Collection(name)
}

// findEventAnywhere finds an occurrence by ID, a year back and two ahead.
func (m *model) findEventAnywhere(id string) (Event, bool) {
	if e, ok := m.findEvent(id); ok {
		return e, true
	}
	now := m.now()
	for _, e := range collectEvents(m.store.Collections, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), true, m.parse) {
		if e.ID == id {
			return e, true
		}
	}
	return Event{}, false
}
