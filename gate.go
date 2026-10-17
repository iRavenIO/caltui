package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"gitlab.com/koushamad/tuikit/approve"
)

// A change to the calendar for a Claude Code agent (add, edit, delete) goes
// only with Kousha's yes to that exact change, given in susu's window
// (tuikit/approve). Kousha's own shell and window change freely.

// changeFromAgent: this caltui runs for a Claude Code agent (replaced in
// the tests, which Claude Code may run).
var changeFromAgent = func() bool { return approve.FromAgent(os.Getpid()) }

// gate refuses a change the agent has no yes for; the error carries the
// question to put to Kousha.
func gate(act approve.Action) error {
	if !changeFromAgent() || approve.TakeAction(act) {
		return nil
	}
	return fmt.Errorf("not done: Kousha has not said yes to this (susu askme --yesno %q)", act.Question())
}

func (a *app) whenOf(d Draft) string {
	return a.when(Event{Start: d.Start, End: d.End, AllDay: d.AllDay})
}

// digest stands for every field of a draft, so a yes fits only that event.
func digest(d Draft, cal string, more ...string) string {
	parts := []string{d.Title, d.Start.Format("2006-01-02T15:04:05Z07:00"), d.End.Format("2006-01-02T15:04:05Z07:00"),
		strconv.FormatBool(d.AllDay), d.Location, d.Notes, strconv.Itoa(d.Alert), d.Repeat, cal}
	return approve.Digest(append(parts, more...)...)
}

func (a *app) addAction(d Draft, cal *CalState) approve.Action {
	return approve.Action{Kind: approve.KindCalAdd,
		Summary: fmt.Sprintf("Add to calendar: '%s' on %s in %s", approve.Plain(d.Title), a.whenOf(d), approve.Plain(cal.Name)),
		Keys:    []string{"event=" + digest(d, cal.Href)}}
}

func (a *app) editAction(e Event, d Draft, calHref string, onlyThis bool) approve.Action {
	what := fmt.Sprintf("'%s' on %s", approve.Plain(e.Title), a.when(e))
	if d.Title != e.Title || a.whenOf(d) != a.when(e) {
		what += fmt.Sprintf(" to '%s' on %s", approve.Plain(d.Title), a.whenOf(d))
	}
	if !onlyThis && e.Repeats {
		what += " (every time it repeats)"
	}
	return approve.Action{Kind: approve.KindCalEdit, Summary: "Change calendar event " + what,
		Keys: []string{"event=" + e.ID, "to=" + digest(d, calHref, strconv.FormatBool(onlyThis))}}
}

func (a *app) deleteAction(e Event, all bool) approve.Action {
	what := fmt.Sprintf("'%s' on %s", approve.Plain(e.Title), a.when(e))
	if e.Repeats && all {
		what = fmt.Sprintf("'%s' (every time it repeats)", approve.Plain(e.Title))
	}
	return approve.Action{Kind: approve.KindCalDelete, Summary: "Delete calendar event " + what,
		Keys: []string{"event=" + strings.ToLower(e.ID), "all=" + strconv.FormatBool(all)}}
}
