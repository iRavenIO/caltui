package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/fsx"
)

// The command line, as in vim: ":" and a command. It takes every caltui
// command (":add Lunch --at mon 1pm") and the window's own (":goto oct 12",
// ":week", ":q"). edit and delete without an ID mean the selected event.
// Tab completes, up and down go through the history.

type cmdline struct {
	text    string
	cursor  int // in runes
	history []string
	hpos    int // len(history) when not browsing
	hint    string

	menu   []suggestion      // what the word being typed could be
	from   int               // where the word being typed starts (runes)
	msel   int               // the chosen suggestion, -1 for none
	picked map[string]string // event names taken from the menu: their IDs
}

// suggestion is one line of the menu over the command line.
type suggestion struct {
	insert string // what goes into the line
	label  string // what the menu shows
	detail string // after it, faint
	color  string // a ● in this colour first
	id     string // an event's ID
}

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
		m.cmd = &cmdline{history: loadHistory()}
	}
	m.cmd.text, m.cmd.cursor = text, len([]rune(text))
	m.cmd.hpos = len(m.cmd.history)
	m.cmd.picked = map[string]string{}
	m.popup = popCmdline
	m.refreshMenu()
}

func loadHistory() []string {
	f, err := os.Open(historyPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var h []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			h = append(h, l)
		}
	}
	return h[max(0, len(h)-500):]
}

func (c *cmdline) remember(line string) {
	if n := len(c.history); n > 0 && c.history[n-1] == line {
		return
	}
	c.history = append(c.history, line)
	_ = fsx.WriteFileAtomic(historyPath(), []byte(strings.Join(c.history[max(0, len(c.history)-500):], "\n")+"\n"), 0o600)
}

func (m *model) cmdlineKey(k tea.KeyMsg) tea.Cmd {
	c := m.cmd
	r := []rune(c.text)
	browsing := c.text == "" || c.hpos < len(c.history)
	switch k.String() {
	case "esc", "ctrl+c":
		if c.msel >= 0 {
			c.msel = -1
			return nil
		}
		m.popup = popNone
		return nil
	case "enter":
		if c.msel >= 0 && c.msel < len(c.menu) {
			m.accept(c.menu[c.msel])
			return nil
		}
		line := strings.TrimSpace(c.text)
		m.popup = popNone
		if line == "" {
			return nil
		}
		c.remember(line)
		return m.execute(line)
	case "tab", "ctrl+n":
		if len(c.menu) == 1 {
			m.accept(c.menu[0])
		} else if len(c.menu) > 1 {
			c.msel = (c.msel + 1) % len(c.menu)
		}
		return nil
	case "shift+tab", "ctrl+p":
		if len(c.menu) > 0 {
			c.msel = (c.msel - 1 + len(c.menu)) % len(c.menu)
		}
		return nil
	case "down":
		if !browsing && len(c.menu) > 0 {
			c.msel = (c.msel + 1) % len(c.menu)
			return nil
		}
		if c.hpos < len(c.history) {
			c.hpos++
			c.text = ""
			if c.hpos < len(c.history) {
				c.text = c.history[c.hpos]
			}
			c.cursor = len([]rune(c.text))
		}
	case "up":
		if !browsing && len(c.menu) > 0 {
			c.msel = (c.msel - 1 + len(c.menu)) % len(c.menu)
			return nil
		}
		if c.hpos > 0 {
			c.hpos--
			c.text = c.history[c.hpos]
			c.cursor = len([]rune(c.text))
		}
	case "backspace", "ctrl+h":
		if c.cursor > 0 {
			c.text = string(append(r[:c.cursor-1], r[c.cursor:]...))
			c.cursor--
		} else if len(r) == 0 {
			m.popup = popNone // as in vim, backspace on an empty line leaves
			return nil
		}
	case "delete", "ctrl+d":
		if c.cursor < len(r) {
			c.text = string(append(r[:c.cursor], r[c.cursor+1:]...))
		}
	case "left", "ctrl+b":
		c.cursor = max(0, c.cursor-1)
	case "right", "ctrl+f":
		c.cursor = min(len(r), c.cursor+1)
	case "home", "ctrl+a":
		c.cursor = 0
	case "end", "ctrl+e":
		c.cursor = len(r)
	case "ctrl+u":
		c.text, c.cursor = string(r[c.cursor:]), 0
	case "ctrl+w":
		i := c.cursor
		for i > 0 && r[i-1] == ' ' {
			i--
		}
		for i > 0 && r[i-1] != ' ' {
			i--
		}
		c.text, c.cursor = string(append(r[:i], r[c.cursor:]...)), i
	default:
		if k.Type != tea.KeyRunes && k.Type != tea.KeySpace {
			return nil
		}
		ins := k.Runes
		if k.Type == tea.KeySpace {
			ins = []rune{' '}
		}
		c.text = string(r[:c.cursor]) + string(ins) + string(r[c.cursor:])
		c.cursor += len(ins)
		c.hpos = len(c.history)
	}
	m.refreshMenu()
	return nil
}

// accept puts a suggestion into the line in place of the word typed.
func (m *model) accept(sg suggestion) {
	c := m.cmd
	r := []rune(c.text)
	rest := strings.TrimLeft(string(r[c.cursor:]), " ")
	c.text = string(r[:c.from]) + sg.insert + " " + rest
	c.cursor = c.from + len([]rune(sg.insert)) + 1
	if sg.id != "" {
		c.picked[strings.Trim(sg.insert, `"`)] = sg.id
	}
	m.refreshMenu()
}

func (m *model) refreshMenu() {
	c := m.cmd
	c.menu, c.from = m.suggest()
	c.msel = -1
	c.hint = m.cmdHint(c.text)
}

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
func (m *model) suggest() ([]suggestion, int) {
	c := m.cmd
	before := string([]rune(c.text)[:c.cursor])
	fields := strings.Fields(before)
	typing := !strings.HasSuffix(before, " ") && len(fields) > 0
	word := ""
	if typing {
		word = fields[len(fields)-1]
	}
	from := c.cursor - len([]rune(word))
	prev := ""
	if n := len(fields); typing && n >= 2 {
		prev = fields[n-2]
	} else if !typing && n > 0 {
		prev = fields[n-1]
	}
	match := func(opts []suggestion, q string) []suggestion {
		var out []suggestion
		for _, o := range opts {
			if strings.HasPrefix(strings.ToLower(o.insert), strings.ToLower(q)) {
				out = append(out, o)
			}
		}
		return out
	}

	// The command itself.
	if len(fields) == 0 || len(fields) == 1 && typing {
		var opts []suggestion
		for _, n := range allCommandNames() {
			opts = append(opts, suggestion{insert: n, label: n, detail: commandSummary(n)})
		}
		return match(opts, word), from
	}
	name := strings.ToLower(fields[0])

	// The value after an option.
	switch prev {
	case "--cal":
		return match(m.calendarSuggestions(), word), from
	case "--repeat":
		var opts []suggestion
		for _, v := range []string{"none", "daily", "weekly", "monthly", "yearly"} {
			opts = append(opts, suggestion{insert: v, label: v})
		}
		return match(opts, word), from
	case "--alert":
		var opts []suggestion
		for _, v := range []string{"none", "0m", "5m", "10m", "15m", "30m", "1h", "2h", "1d"} {
			opts = append(opts, suggestion{insert: v, label: v})
		}
		return match(opts, word), from
	}
	if strings.HasPrefix(word, "-") || !typing && strings.HasSuffix(before, " -") {
		var opts []suggestion
		for _, f := range commandFlags[name] {
			opts = append(opts, suggestion{insert: f[0], label: f[0], detail: f[1]})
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
		if _, taken := c.picked[q]; taken && strings.HasSuffix(before, " ") {
			return nil, start // a whole name: options come next
		}
		return m.eventSuggestions(q), start
	case name == "hide" || name == "unhide":
		start := len([]rune(fields[0])) + 1
		return match(m.calendarSuggestions(), strings.TrimSpace(string([]rune(before)[min(start, len([]rune(before))):]))), start
	case name == "set" && len(fields) <= 2:
		var opts []suggestion
		for _, k := range sortedKeys(configKeys) {
			opts = append(opts, suggestion{insert: k, label: k, detail: configKeys[k]})
		}
		return match(opts, word), from
	case name == "help" && len(fields) <= 2:
		var opts []suggestion
		for _, n := range allCommandNames() {
			opts = append(opts, suggestion{insert: n, label: n, detail: commandSummary(n)})
		}
		return match(opts, word), from
	}
	return nil, from
}

func (m *model) calendarSuggestions() []suggestion {
	var out []suggestion
	if m.store == nil {
		return nil
	}
	for _, c := range m.store.Collections {
		ins := c.Name
		if strings.Contains(ins, " ") {
			ins = `"` + ins + `"`
		}
		out = append(out, suggestion{insert: ins, label: c.Name, color: m.calColor(c.Href)})
	}
	return out
}

// eventSuggestions are the events whose title contains q: each once, at
// its time on or after the selected day (else its last), the selected
// day's first, then the soonest.
func (m *model) eventSuggestions(q string) []suggestion {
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
	var out []suggestion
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
		out = append(out, suggestion{insert: ins, label: e.Title, detail: when, color: m.calColor(e.Calendar), id: e.ID})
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

// splitArgs splits a command line like a shell: spaces separate, quotes
// ("..." or '...') keep spaces, a backslash escapes.
func splitArgs(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	quote, has, esc := rune(0), false, false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\' && quote != '\'':
			esc = true
			has = true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			quote, has = r, true
		case r == ' ' || r == '\t':
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if quote != 0 {
		return nil, errors.New("a quote is not closed")
	}
	if has {
		out = append(out, cur.String())
	}
	return out, nil
}

// execute runs one command line.
func (m *model) execute(line string) tea.Cmd {
	args, err := splitArgs(line)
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
	if id, ok := m.cmd.picked[ref]; ok {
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
