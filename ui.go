package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"gitlab.com/koushamad/tuikit/auth"
	"gitlab.com/koushamad/tuikit/cmdline"
	"gitlab.com/koushamad/tuikit/ui"
)

// The window: Calendar's day, week, month and year views over the local
// cache. It reads the cache without its lock and redraws when it changes
// (a sync, or a command such as caltui add), syncs every minute in the
// background, and writes through the outbox like the commands.

type viewKind int

const (
	vDay viewKind = iota
	vWeek
	vMonth
	vYear
)

var viewNames = []string{"Day", "Week", "Month", "Year"}

type popupKind int

const (
	popNone popupKind = iota
	popDetail
	popForm
	popConfirm
	popHelp
	popSearch
	popCmdline
	popOutput
	popDayList
)

type parsedObj struct {
	data string
	vs   []vevent
}

type model struct {
	cfg  Config
	now  func() time.Time
	mode ui.ColorMode
	dark bool
	w, h int

	view   viewKind
	day    time.Time // the selected day, at midnight
	slot   int       // the selected half hour in the day and week grid, -1 for none
	sel    string    // the selected event's ID
	scroll int       // the first half hour shown in the grid
	follow bool      // keep the selection in view after the next draw

	store    *Store // the last snapshot of the cache
	loadedAt time.Time
	parsed   map[string]parsedObj

	loggedIn bool
	syncing  bool
	offline  bool
	status   string
	bad      bool // status is an error

	focusSide bool
	sideSel   int

	popup   popupKind
	detail  Event
	form    *eventForm
	confirm *confirmState
	search  *searchState
	cmd     *cmdline.Line
	output  *outputState
	dayList *dayListState
	helpTop int // the first line of the help shown

	loginKind string // the account the next sign-in adds ("": ask)

	hits      *[]hit
	lastClick click
}

type click struct {
	at  time.Time
	key string
}

// --- messages ------------------------------------------------------------------

type tickMsg time.Time
type syncDoneMsg struct {
	rep  SyncReport
	err  error
	note string // what a write said, shown after the sync
}
type loginDoneMsg struct{ err error }

func newModel(cfg Config, now func() time.Time, mode ui.ColorMode, dark bool) *model {
	m := &model{cfg: cfg, now: now, mode: mode, dark: dark, view: vWeek, slot: -1,
		parsed: map[string]parsedObj{}, hits: &[]hit{}, follow: true}
	m.day = startOfDay(now())
	m.loggedIn = loggedIn(cfg)
	m.reload()
	return m
}

func loggedIn(cfg Config) bool { return signedIn(cfg) }

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{tick()}
	if m.loggedIn {
		cmds = append(cmds, m.startSync(""))
	}
	return tea.Batch(cmds...)
}

func tick() tea.Cmd {
	return tea.Tick(5*time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

// reload reads the cache again when it changed.
func (m *model) reload() {
	s, mod, err := loadSnapshot()
	if err != nil {
		m.setStatus("The cache cannot be read: "+err.Error(), true)
		return
	}
	if m.store != nil && mod.Equal(m.loadedAt) {
		return
	}
	m.store, m.loadedAt = s, mod
	if m.sideSel >= len(s.Collections) {
		m.sideSel = max(0, len(s.Collections)-1)
	}
}

func (m *model) startSync(note string) tea.Cmd {
	if m.syncing && note == "" {
		return nil
	}
	m.syncing = true
	cfg := m.cfg
	return func() tea.Msg {
		rep, err := syncOnce(cfg, nil)
		return syncDoneMsg{rep: rep, err: err, note: note}
	}
}

// syncOnce opens the cache, applies change (if any), syncs and saves.
func syncOnce(cfg Config, change func(*Store) error) (SyncReport, error) {
	s, err := openStore()
	if err != nil {
		return SyncReport{}, err
	}
	defer s.Close()
	if change != nil {
		if err := change(s); err != nil {
			return SyncReport{}, err
		}
		if err := s.Save(); err != nil {
			return SyncReport{}, err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rep, err := syncStore(ctx, s, cfg.Accounts, func(a Account) (*Client, error) { return accountClient(cfg, a) })
	if err != nil {
		return rep, err
	}
	return rep, s.Save()
}

// write applies a change to the cache and sends it.
func (m *model) write(note string, change func(*Store) error) tea.Cmd {
	m.syncing = true
	m.setStatus("Saving…", false)
	cfg := m.cfg
	return func() tea.Msg {
		rep, err := syncOnce(cfg, change)
		return syncDoneMsg{rep: rep, err: err, note: note}
	}
}

func (m *model) setStatus(s string, bad bool) { m.status, m.bad = s, bad }

// --- events --------------------------------------------------------------------

func (m *model) loc() *time.Location { return m.now().Location() }

func (m *model) parse(o Object) []vevent {
	if p, ok := m.parsed[o.Href]; ok && p.data == o.Data {
		return p.vs
	}
	vs, _ := parseObject(o.Data, m.loc())
	m.parsed[o.Href] = parsedObj{data: o.Data, vs: vs}
	return vs
}

func (m *model) events(from, to time.Time) []Event {
	if m.store == nil {
		return nil
	}
	return collectEvents(m.allCalendars(), from, to, false, m.parse)
}

func (m *model) dayEvents(day time.Time) []Event {
	return m.events(day, day.AddDate(0, 0, 1))
}

func (m *model) calendar(href string) *CalState {
	if href == birthdaysHref {
		return birthdayCalendar()
	}
	if m.store == nil {
		return nil
	}
	return m.store.Collection(href)
}

// allCalendars are the calendars events come from: the cache's and
// Birthdays when it is on.
func (m *model) allCalendars() []*CalState {
	if m.store == nil {
		return nil
	}
	return withBirthdays(m.store.Collections, m.cfg.Birthdays)
}

// listedCalendars are the sidebar's: Birthdays too when it is off (shown
// as hidden, so space brings it back).
func (m *model) listedCalendars() []*CalState {
	if m.store == nil {
		return nil
	}
	cals := m.store.Collections
	if b := birthdayCalendar(); b != nil {
		bc := *b
		bc.Hidden = !m.cfg.Birthdays
		cals = append(append([]*CalState{}, cals...), &bc)
	}
	return cals
}

func (m *model) findEvent(id string) (Event, bool) {
	if id == "" {
		return Event{}, false
	}
	from, to := m.visibleRange()
	for _, e := range m.events(from.AddDate(0, 0, -1), to.AddDate(0, 0, 1)) {
		if e.ID == id {
			return e, true
		}
	}
	return Event{}, false
}

// --- dates ---------------------------------------------------------------------

func (m *model) weekStart(d time.Time) time.Time {
	back := (int(d.Weekday()) - int(m.cfg.WeekStart) + 7) % 7
	return startOfDay(d).AddDate(0, 0, -back)
}

func (m *model) visibleRange() (time.Time, time.Time) {
	switch m.view {
	case vDay:
		return m.day, m.day.AddDate(0, 0, 1)
	case vWeek:
		s := m.weekStart(m.day)
		return s, s.AddDate(0, 0, 7)
	case vMonth:
		first := time.Date(m.day.Year(), m.day.Month(), 1, 0, 0, 0, 0, m.loc())
		s := m.weekStart(first)
		return s, s.AddDate(0, 0, 42)
	}
	first := time.Date(m.day.Year(), 1, 1, 0, 0, 0, 0, m.loc())
	return first, first.AddDate(1, 0, 0)
}

func (m *model) setDay(d time.Time) {
	d = startOfDay(d)
	if !d.Equal(m.day) {
		m.day = d
		m.sel = ""
	}
}

// page moves a whole day, week, month or year.
func (m *model) page(n int) {
	switch m.view {
	case vDay:
		m.setDay(m.day.AddDate(0, 0, n))
	case vWeek:
		m.setDay(m.day.AddDate(0, 0, 7*n))
	case vMonth:
		first := time.Date(m.day.Year(), m.day.Month()+time.Month(n), 1, 0, 0, 0, 0, m.loc())
		m.setDay(first.AddDate(0, 0, min(m.day.Day(), daysIn(first))-1))
	case vYear:
		m.setDay(time.Date(m.day.Year()+n, m.day.Month(), min(m.day.Day(), daysIn(time.Date(m.day.Year()+n, m.day.Month(), 1, 0, 0, 0, 0, m.loc()))), 0, 0, 0, 0, m.loc()))
	}
	m.follow = true
}

func daysIn(t time.Time) int {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, t.Location()).Day()
}

func (m *model) today() {
	m.setDay(m.now())
	m.slot = -1
	m.follow = true
}

// --- update --------------------------------------------------------------------

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tickMsg:
		m.reload()
		var cmd tea.Cmd
		if m.loggedIn && !m.syncing && m.now().Sub(m.lastSync()) > time.Minute {
			cmd = m.startSync("")
		}
		return m, tea.Batch(tick(), cmd)
	case syncDoneMsg:
		m.syncing = false
		m.reload()
		m.afterSync(msg)
		return m, nil
	case loginDoneMsg:
		if cfg, err := loadConfig(); err == nil {
			m.cfg = cfg
		}
		m.loggedIn = loggedIn(m.cfg)
		if m.loggedIn {
			m.store, m.loadedAt = nil, time.Time{}
			m.reload()
			return m, m.startSync("")
		}
		return m, nil
	case cmdDoneMsg:
		m.cmdDone(msg)
		return m, nil
	case tea.MouseMsg:
		return m, m.mouse(msg)
	case tea.KeyMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *model) lastSync() time.Time {
	if m.store == nil {
		return time.Time{}
	}
	return m.store.Synced
}

func (m *model) afterSync(msg syncDoneMsg) {
	switch {
	case errors.Is(msg.err, ErrAuth):
		m.setStatus("iCloud refused the password: run caltui login", true)
	case errors.Is(msg.err, errNoPassword):
		m.loggedIn = false
	case msg.err != nil:
		m.setStatus(msg.err.Error(), true)
	case len(msg.rep.Failed) > 0:
		for id, err := range msg.rep.Failed {
			m.setStatus(m.cfg.accountLabel(id)+": "+err.Error(), true)
			break
		}
	case len(msg.rep.Conflicts) > 0:
		m.setStatus(fmt.Sprintf("%q was changed elsewhere, so your change was not saved", msg.rep.Conflicts[0]), true)
	case msg.rep.Offline:
		m.offline = true
		m.setStatus("", false)
		if msg.note != "" {
			m.setStatus(msg.note+" (offline: it goes to iCloud with the next sync)", false)
		}
	default:
		m.offline = false
		m.setStatus(msg.note, false)
	}
}

func (m *model) key(k tea.KeyMsg) tea.Cmd {
	s := k.String()
	if s == "ctrl+c" {
		return tea.Quit
	}
	if !m.loggedIn {
		switch s {
		case "enter", "l":
			return m.runLogin()
		case "i":
			m.loginKind = kindICloud
			return m.runLogin()
		case "g":
			m.loginKind = kindGoogle
			return m.runLogin()
		case "q", "esc":
			return tea.Quit
		}
		return nil
	}
	switch m.popup {
	case popForm:
		return m.formKey(k)
	case popSearch:
		return m.searchKey(k)
	case popConfirm:
		return m.confirmKey(s)
	case popCmdline:
		return m.cmdlineKey(k)
	case popHelp:
		return m.helpKey(s)
	case popOutput:
		return m.outputKey(s)
	case popDayList:
		return m.dayListKey(s)
	case popDetail:
		switch s {
		case "esc", "enter", "q", " ":
			m.popup = popNone
			return nil
		case "e":
			m.popup = popNone
			return m.editSelected()
		case ":":
			m.openCmdline("")
			return nil
		case "x", "delete", "backspace":
			m.popup = popNone
			return m.deleteSelected()
		case "f":
			m.openFiles(m.detail)
			return nil
		}
		return nil
	}
	if m.focusSide {
		switch s {
		case "tab", "esc":
			m.focusSide = false
		case "up", "k":
			m.sideSel = max(0, m.sideSel-1)
		case "down", "j":
			if m.store != nil {
				m.sideSel = min(len(m.listedCalendars())-1, m.sideSel+1)
			}
		case " ", "enter":
			if cals := m.listedCalendars(); m.sideSel < len(cals) {
				return m.toggleCalendar(cals[m.sideSel].Href)
			}
		case "q":
			return tea.Quit
		}
		return nil
	}

	switch s {
	case "q":
		return tea.Quit
	case "1", "d":
		m.view = vDay
		m.follow = true
	case "2", "w":
		m.view = vWeek
		m.follow = true
	case "3", "m":
		m.view = vMonth
	case "4", "y":
		m.view = vYear
	case "t":
		m.today()
	case "left", "h":
		m.moveDay(-1)
	case "right", "l":
		m.moveDay(1)
	case "up", "k":
		m.moveVert(-1)
	case "down", "j":
		m.moveVert(1)
	case "[", "pgup", "shift+left", "H":
		m.page(-1)
	case "]", "pgdown", "shift+right", "L":
		m.page(1)
	case "ctrl+u", "K":
		m.scroll -= 4
	case "ctrl+d", "J":
		m.scroll += 4
	case "enter":
		return m.enter()
	case "n":
		m.newEvent()
	case "e":
		return m.editSelected()
	case "x", "delete", "backspace":
		return m.deleteSelected()
	case "f":
		if e, ok := m.selected(); ok {
			m.openFiles(e)
		} else {
			m.setStatus("Select an event first", false)
		}
	case "/":
		m.openSearch()
	case ":":
		m.openCmdline("")
	case "g":
		m.openCmdline("goto ")
	case "tab":
		if m.sidebarShown() {
			m.focusSide = true
		}
	case "r":
		m.setStatus("", false)
		return m.startSync("Synced")
	case "?":
		m.popup, m.helpTop = popHelp, 0
	case "esc":
		m.sel, m.slot = "", -1
	}
	return nil
}

// moveDay moves the selected day (the week or month follows).
func (m *model) moveDay(n int) {
	m.setDay(m.day.AddDate(0, 0, n))
	m.follow = true
}

// moveVert: in the day and week grid, the previous or next event of the
// day (or half hour when it has none); in month and year, a week.
func (m *model) moveVert(n int) {
	if m.view == vMonth || m.view == vYear {
		m.setDay(m.day.AddDate(0, 0, 7*n))
		return
	}
	evs := m.dayEvents(m.day)
	if len(evs) == 0 {
		if m.slot < 0 {
			m.slot = m.defaultSlot()
		} else {
			m.slot = min(47, max(0, m.slot+n))
		}
		m.follow = true
		return
	}
	i := -1
	for k, e := range evs {
		if e.ID == m.sel {
			i = k
		}
	}
	switch {
	case i < 0 && n > 0:
		i = 0
	case i < 0:
		i = len(evs) - 1
	default:
		i = min(len(evs)-1, max(0, i+n))
	}
	m.sel, m.slot = evs[i].ID, -1
	m.follow = true
}

func (m *model) defaultSlot() int {
	if startOfDay(m.now()).Equal(m.day) {
		n := m.now()
		return min(47, (n.Hour()*60+n.Minute())/slotMinutes+1)
	}
	return m.cfg.DayStart * 2
}

func (m *model) enter() tea.Cmd {
	switch m.view {
	case vYear:
		m.view = vMonth
		return nil
	case vMonth:
		if e, ok := m.findEvent(m.sel); ok {
			m.detail, m.popup = e, popDetail
			return nil
		}
		if len(m.dayEvents(m.day)) > 0 {
			m.openDayList()
			return nil
		}
		m.view = vDay
		m.follow = true
		return nil
	}
	if e, ok := m.findEvent(m.sel); ok {
		m.detail, m.popup = e, popDetail
		return nil
	}
	m.newEvent()
	return nil
}

func (m *model) toggleCalendar(href string) tea.Cmd {
	if href == birthdaysHref {
		m.cfg.Birthdays = !m.cfg.Birthdays
		v := "on"
		if !m.cfg.Birthdays {
			v = "off"
		}
		if err := setConfigValue("birthdays", v); err != nil {
			m.setStatus(err.Error(), true)
		}
		return nil
	}
	c := m.calendar(href)
	if c == nil {
		return nil
	}
	c.Hidden = !c.Hidden // shown at once; the cache follows
	hidden := c.Hidden
	return func() tea.Msg {
		s, err := openStore()
		if err == nil {
			if sc := s.Collection(href); sc != nil {
				sc.Hidden = hidden
				err = s.Save()
			}
			s.Close()
		}
		return syncDoneMsg{err: err}
	}
}

func (m *model) runLogin() tea.Cmd {
	self, err := os.Executable()
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	args := []string{"login"}
	if m.loginKind != "" {
		args = append(args, m.loginKind)
	}
	m.loginKind = ""
	return tea.ExecProcess(exec.Command(self, args...), func(err error) tea.Msg {
		if err == nil {
			fmt.Print("\nPress enter to go back to the calendar.")
			fmt.Scanln()
		}
		return loginDoneMsg{err}
	})
}

// --- writing -------------------------------------------------------------------

func (m *model) selected() (Event, bool) { return m.findEvent(m.sel) }

// openFiles opens the folder of an event's files with the system's opener.
func (m *model) openFiles(e Event) {
	if len(storedFiles(e.ID)) == 0 {
		m.setStatus("No files on this event (caltui attach)", false)
		return
	}
	if !auth.OpenURL(filesDir(e.ID)) {
		m.setStatus("The folder cannot be opened here: "+filesDir(e.ID), true)
	}
}

func (m *model) editSelected() tea.Cmd {
	e, ok := m.selected()
	if !ok {
		m.setStatus("Select an event first", false)
		return nil
	}
	if m.readOnly(e) {
		return nil
	}
	m.form = editForm(m, e)
	m.popup = popForm
	return nil
}

// readOnly says so when e is in a calendar caltui cannot write to.
func (m *model) readOnly(e Event) bool {
	if e.Calendar == birthdaysHref {
		m.setStatus("Birthdays come from your contacts: change them in contui", true)
		return true
	}
	if c := m.calendar(e.Calendar); c != nil && c.ReadOnly {
		m.setStatus(c.Name+" is shared to read only: its events cannot be changed here", true)
		return true
	}
	return false
}

func (m *model) newEvent() {
	slot := m.slot
	if slot < 0 {
		slot = m.defaultSlot()
	}
	start := m.day.Add(time.Duration(slot*slotMinutes) * time.Minute)
	allDay := m.view == vMonth || m.view == vYear
	if allDay {
		start = m.day
	}
	m.form = newForm(m, start, allDay)
	m.popup = popForm
}

func (m *model) deleteSelected() tea.Cmd {
	e, ok := m.selected()
	if !ok {
		m.setStatus("Select an event first", false)
		return nil
	}
	if m.readOnly(e) {
		return nil
	}
	if e.Repeats {
		m.confirm = &confirmState{
			text:    fmt.Sprintf("Delete %q? It repeats.", e.Title),
			options: []string{"o Only this event", "a All events", "esc Cancel"},
			act: func(key string) tea.Cmd {
				switch key {
				case "o":
					return m.deleteEvent(e, false)
				case "a":
					return m.deleteEvent(e, true)
				}
				return nil
			}}
		m.popup = popConfirm
		return nil
	}
	return m.confirmDelete(e, true)
}

// confirmDelete asks before deleting e (all of it, when it repeats).
func (m *model) confirmDelete(e Event, all bool) tea.Cmd {
	text := fmt.Sprintf("Delete %q on %s?", e.Title, describeWhen(e))
	if e.Repeats && all {
		text = fmt.Sprintf("Delete every %q?", e.Title)
	}
	m.confirm = &confirmState{
		text:    text,
		options: []string{"y Delete", "esc Cancel"},
		act: func(key string) tea.Cmd {
			if key == "y" {
				return m.deleteEvent(e, all)
			}
			return nil
		}}
	m.popup = popConfirm
	return nil
}

func (m *model) deleteEvent(e Event, all bool) tea.Cmd {
	m.sel = ""
	return m.write(fmt.Sprintf("Deleted %q", e.Title), func(s *Store) error {
		return queueDelete(s, e, all)
	})
}

// --- confirm -------------------------------------------------------------------

type confirmState struct {
	text    string
	options []string // "key Label"
	act     func(key string) tea.Cmd
}

func (m *model) confirmKey(s string) tea.Cmd {
	c := m.confirm
	if s == "esc" || s == "q" || s == "n" {
		m.popup, m.confirm = popNone, nil
		return nil
	}
	for _, o := range c.options {
		if k, _, _ := strings.Cut(o, " "); k == s || (s == "enter" && k == "y") {
			m.popup, m.confirm = popNone, nil
			return c.act(k)
		}
	}
	return nil
}

// --- search --------------------------------------------------------------------

type searchState struct {
	query   string
	results []Event
	sel     int
}

func (m *model) openSearch() {
	m.search = &searchState{}
	m.popup = popSearch
}

func (m *model) searchKey(k tea.KeyMsg) tea.Cmd {
	st := m.search
	switch k.String() {
	case "esc":
		m.popup, m.search = popNone, nil
		return nil
	case "up", "ctrl+p":
		st.sel = max(0, st.sel-1)
		return nil
	case "down", "ctrl+n", "tab":
		st.sel = min(len(st.results)-1, st.sel+1)
		return nil
	case "enter":
		if st.sel >= 0 && st.sel < len(st.results) {
			e := st.results[st.sel]
			m.setDay(e.Start)
			m.sel = e.ID
			if m.view == vYear || m.view == vMonth {
				m.view = vWeek
			}
			m.follow = true
		}
		m.popup, m.search = popNone, nil
		return nil
	case "backspace":
		if r := []rune(st.query); len(r) > 0 {
			st.query = string(r[:len(r)-1])
		}
	case "ctrl+u":
		st.query = ""
	default:
		if k.Type == tea.KeyRunes || k.Type == tea.KeySpace {
			st.query += string(k.Runes)
			if k.Type == tea.KeySpace {
				st.query += " "
			}
		}
	}
	st.results = m.searchEvents(st.query)
	st.sel = 0
	return nil
}

// searchEvents finds events by title, place or notes: each repeating event
// once, at its next occurrence (or its last).
func (m *model) searchEvents(q string) []Event {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" || m.store == nil {
		return nil
	}
	now := m.now()
	at := map[string]int{}
	var found []Event
	for _, e := range collectEvents(m.allCalendars(), now.AddDate(-1, 0, 0), now.AddDate(2, 0, 0), true, m.parse) {
		if !strings.Contains(strings.ToLower(e.Title+"\n"+e.Location+"\n"+e.Notes), q) {
			continue
		}
		if i, ok := at[e.UID]; ok {
			if found[i].Start.Before(now) {
				found[i] = e
			}
			continue
		}
		at[e.UID] = len(found)
		found = append(found, e)
	}
	// Upcoming first, soonest first; then the past, latest first.
	sort.SliceStable(found, func(i, j int) bool {
		fi, fj := !found[i].Start.Before(now), !found[j].Start.Before(now)
		if fi != fj {
			return fi
		}
		if fi {
			return found[i].Start.Before(found[j].Start)
		}
		return found[i].Start.After(found[j].Start)
	})
	return found
}

// --- text helpers --------------------------------------------------------------

func describeWhen(e Event) string {
	if e.AllDay {
		last := e.End.AddDate(0, 0, -1)
		if !last.After(e.Start) {
			return e.Start.Format("Mon 2 Jan")
		}
		return e.Start.Format("Mon 2 Jan") + " – " + last.Format("Mon 2 Jan")
	}
	if startOfDay(e.Start).Equal(startOfDay(e.End)) || e.End.Equal(startOfDay(e.End)) && e.End.Sub(e.Start) <= 24*time.Hour {
		return e.Start.Format("Mon 2 Jan 15:04") + "–" + e.End.Format("15:04")
	}
	return e.Start.Format("Mon 2 Jan 15:04") + " – " + e.End.Format("Mon 2 Jan 15:04")
}

func alertText(min int) string {
	switch {
	case min == 0:
		return "at the time of the event"
	case min%(24*60) == 0:
		if min == 24*60 {
			return "1 day before"
		}
		return fmt.Sprintf("%d days before", min/(24*60))
	case min%60 == 0:
		if min == 60 {
			return "1 hour before"
		}
		return fmt.Sprintf("%d hours before", min/60)
	}
	return fmt.Sprintf("%d minutes before", min)
}

// --- the day list (month view) ---------------------------------------------------

// dayListState is a day's events in a list, as Calendar's popover in the
// month view, so every event can be reached from the keyboard.
type dayListState struct {
	events []Event
	sel    int
}

func (m *model) openDayList() {
	evs := m.dayEvents(m.day)
	st := &dayListState{events: evs}
	for i, e := range evs {
		if e.ID == m.sel {
			st.sel = i
		}
	}
	m.dayList = st
	if len(evs) > 0 {
		m.sel = evs[st.sel].ID
	}
	m.popup = popDayList
}

func (m *model) dayListKey(s string) tea.Cmd {
	st := m.dayList
	switch s {
	case "esc", "q":
		m.popup = popNone
	case "up", "k":
		st.sel = max(0, st.sel-1)
	case "down", "j":
		st.sel = min(len(st.events)-1, st.sel+1)
	case "enter", "o":
		if len(st.events) > 0 {
			m.detail, m.popup = st.events[st.sel], popDetail
		}
		return nil
	case "e":
		m.popup = popNone
		return m.editSelected()
	case "x", "delete", "backspace":
		m.popup = popNone
		return m.deleteSelected()
	case "n":
		m.popup = popNone
		m.newEvent()
		return nil
	case "1", "d":
		m.popup, m.view, m.follow = popNone, vDay, true
		return nil
	case ":":
		m.openCmdline("")
		return nil
	}
	if len(st.events) > 0 {
		m.sel = st.events[st.sel].ID
	}
	return nil
}

func (m *model) outputKey(s string) tea.Cmd {
	o := m.output
	switch s {
	case "up", "k":
		o.top = max(0, o.top-1)
	case "down", "j":
		o.top = min(max(0, len(o.lines)-1), o.top+1)
	case "pgup", "ctrl+u":
		o.top = max(0, o.top-10)
	case "pgdown", "ctrl+d", " ":
		o.top = min(max(0, len(o.lines)-1), o.top+10)
	case ":":
		m.openCmdline("")
	default:
		m.popup = popNone
	}
	return nil
}

func (m *model) helpKey(s string) tea.Cmd {
	switch s {
	case "up", "k":
		m.helpTop = max(0, m.helpTop-1)
	case "down", "j":
		m.helpTop++
	case "pgup", "ctrl+u":
		m.helpTop = max(0, m.helpTop-10)
	case "pgdown", "ctrl+d", " ":
		m.helpTop += 10
	case "g", "home":
		m.helpTop = 0
	case ":":
		m.openCmdline("")
	default:
		m.popup = popNone
	}
	return nil
}
