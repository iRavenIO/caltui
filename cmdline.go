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
	m.cmd.text, m.cmd.cursor, m.cmd.hint = text, len([]rune(text)), ""
	m.cmd.hpos = len(m.cmd.history)
	m.popup = popCmdline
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
	_ = writeFileAtomic(historyPath(), []byte(strings.Join(c.history[max(0, len(c.history)-500):], "\n")+"\n"), 0o600)
}

func (m *model) cmdlineKey(k tea.KeyMsg) tea.Cmd {
	c := m.cmd
	r := []rune(c.text)
	switch k.String() {
	case "esc", "ctrl+c":
		m.popup = popNone
		return nil
	case "enter":
		line := strings.TrimSpace(c.text)
		m.popup = popNone
		if line == "" {
			return nil
		}
		c.remember(line)
		return m.execute(line)
	case "backspace", "ctrl+h":
		if c.cursor > 0 {
			c.text = string(append(r[:c.cursor-1], r[c.cursor:]...))
			c.cursor--
		} else if len(r) == 0 {
			m.popup = popNone // as in vim, backspace on an empty line leaves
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
	case "up", "ctrl+p":
		if c.hpos > 0 {
			c.hpos--
			c.text = c.history[c.hpos]
			c.cursor = len([]rune(c.text))
		}
	case "down", "ctrl+n":
		if c.hpos < len(c.history) {
			c.hpos++
			c.text = ""
			if c.hpos < len(c.history) {
				c.text = c.history[c.hpos]
			}
			c.cursor = len([]rune(c.text))
		}
	case "tab":
		m.complete()
		return nil // complete leaves its own hint (the matches)
	default:
		if k.Type == tea.KeyRunes || k.Type == tea.KeySpace {
			ins := k.Runes
			if k.Type == tea.KeySpace {
				ins = []rune{' '}
			}
			c.text = string(r[:c.cursor]) + string(ins) + string(r[c.cursor:])
			c.cursor += len(ins)
		}
	}
	c.hint = m.cmdHint(c.text)
	return nil
}

// allCommandNames is every command the line takes, for completion.
func allCommandNames() []string {
	names := append([]string{}, cliCommands...)
	names = append(names, "goto", "today", "day", "week", "month", "year", "new", "open", "hide", "unhide",
		"set", "help", "quit", "q")
	sort.Strings(names)
	return names
}

// complete finishes the command name, a calendar name after hide, unhide
// or --cal, or a setting after set.
func (m *model) complete() {
	c := m.cmd
	before := string([]rune(c.text)[:c.cursor])
	fields := strings.Fields(before)
	word := ""
	if !strings.HasSuffix(before, " ") && len(fields) > 0 {
		word = fields[len(fields)-1]
	}
	var options []string
	switch {
	case len(fields) == 0 || len(fields) == 1 && word != "":
		options = allCommandNames()
	case fields[0] == "hide" || fields[0] == "unhide" || strings.HasSuffix(before, "--cal ") || len(fields) > 1 && fields[len(fields)-2] == "--cal":
		if m.store != nil {
			for _, cal := range m.store.Calendars {
				options = append(options, cal.Name)
			}
		}
	case fields[0] == "set" && len(fields) <= 2:
		for k := range configKeys {
			options = append(options, k)
		}
		sort.Strings(options)
	case fields[0] == "help":
		options = allCommandNames()
	}
	var hits []string
	for _, o := range options {
		if strings.HasPrefix(strings.ToLower(o), strings.ToLower(word)) {
			hits = append(hits, o)
		}
	}
	if len(hits) == 0 {
		return
	}
	fill := commonPrefix(hits)
	if len(hits) == 1 {
		fill = hits[0] + " "
	} else {
		c.hint = strings.Join(hits, "  ")
	}
	r := []rune(c.text)
	start := c.cursor - len([]rune(word))
	c.text = string(r[:start]) + fill + string(r[c.cursor:])
	c.cursor = start + len([]rune(fill))
	if len(hits) > 1 {
		return
	}
	c.hint = m.cmdHint(c.text)
}

func commonPrefix(ss []string) string {
	p := ss[0]
	for _, s := range ss[1:] {
		for !strings.HasPrefix(strings.ToLower(s), strings.ToLower(p)) {
			p = p[:len(p)-1]
		}
	}
	return p
}

// cmdHint is a short line under the prompt: what the command takes.
func (m *model) cmdHint(text string) string {
	f := strings.Fields(text)
	if len(f) == 0 {
		return "a command: add, edit, delete, goto, search, week, help ...  (tab completes)"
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
			first += "   (no ID: the selected event)"
		}
		return first
	}
	// Half a name: what it could become.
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
		return strings.Join(hits, "  ")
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
	case "edit", "e", "delete", "del", "rm":
		if name == "e" {
			name = "edit"
		}
		if name == "del" || name == "rm" {
			name = "delete"
		}
		if !hasID(rest) {
			if m.sel == "" {
				m.setStatus("select an event first, or give its ID", true)
				return nil
			}
			rest = append([]string{m.sel}, rest...)
		}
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
			connect: client}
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

func hasID(args []string) bool {
	return len(args) > 0 && !strings.HasPrefix(args[0], "-") && len(args[0]) == 12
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
	return m.store.Calendar(name)
}

// findEventAnywhere finds an occurrence by ID, a year back and two ahead.
func (m *model) findEventAnywhere(id string) (Event, bool) {
	if e, ok := m.findEvent(id); ok {
		return e, true
	}
	now := m.now()
	for _, e := range collectEvents(m.store.Calendars, now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), true, m.parse) {
		if e.ID == id {
			return e, true
		}
	}
	return Event{}, false
}
