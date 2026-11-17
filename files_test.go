package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.com/koushamad/tuikit/approve"
)

const me = "kousha@example.com"

// meeting is a Monday 12 October 2026 event with the lines given.
func meeting(uid, lines string) string {
	return ics(`
BEGIN:VEVENT
UID:` + uid + `
DTSTART;TZID=Europe/Amsterdam:20261012T140000
DTEND;TZID=Europe/Amsterdam:20261012T150000
SUMMARY:Review ` + uid + `
` + lines + `
END:VEVENT`)
}

// peopleOf reads the single event of data as an event of Kousha's account.
func peopleOf(t *testing.T, data string) Event {
	t.Helper()
	cal := &CalState{Href: "/c/", Account: "icloud:" + me, Objects: map[string]Object{"/c/x.ics": {Href: "/c/x.ics", Data: data}}}
	evs := collectEvents([]*CalState{cal}, time.Date(2026, 10, 1, 0, 0, 0, 0, ams), time.Date(2026, 11, 1, 0, 0, 0, 0, ams), true,
		func(o Object) []vevent { vs, _ := parseObject(o.Data, ams); return vs })
	if len(evs) != 1 {
		t.Fatalf("%d events", len(evs))
	}
	return evs[0]
}

func TestAttendeeCount(t *testing.T) {
	cases := []struct {
		name  string
		lines string
		n     int
		org   bool
	}{
		{"none", "", 0, false},
		{"only him", "ORGANIZER:mailto:Kousha@Example.com\nATTENDEE;PARTSTAT=ACCEPTED:mailto:KOUSHA@example.com", 0, true},
		{"him and two", "ORGANIZER;CN=Ali:mailto:ali@example.com\nATTENDEE:mailto:kousha@example.com\nATTENDEE:mailto:ali@example.com\nATTENDEE:MAILTO:sara@example.com", 2, false},
		{"organiser him", "ORGANIZER:mailto:kousha@example.com\nATTENDEE:mailto:kousha@example.com\nATTENDEE:mailto:ali@example.com\nATTENDEE:mailto:sara@example.com", 2, true},
		{"organiser someone else", "ORGANIZER:mailto:ali@example.com\nATTENDEE:mailto:ali@example.com\nATTENDEE:mailto:kousha@example.com", 1, false},
	}
	for _, c := range cases {
		e := peopleOf(t, meeting("m", c.lines))
		if e.Attendees != c.n || e.OrganizerMe != c.org {
			t.Errorf("%s: attendees %d, organizer_me %v; want %d, %v", c.name, e.Attendees, e.OrganizerMe, c.n, c.org)
		}
	}
	// An account that is not known counts everyone.
	e := Event{attendeeAddrs: []string{me, "ali@example.com"}, organizerAddr: me}
	e.countPeople("")
	if e.Attendees != 2 || e.OrganizerMe {
		t.Errorf("unknown account: %d %v", e.Attendees, e.OrganizerMe)
	}
	// Nobody else is said as 0, so a reader can tell it from "not known"; the organiser is only said when true.
	b, _ := json.Marshal(peopleOf(t, meeting("m", "")))
	if !strings.Contains(string(b), `"attendees":0`) || strings.Contains(string(b), "organizer_me") {
		t.Errorf("want attendees 0 and no organizer_me: %s", b)
	}
}

func TestAttendeesOfAnOverriddenOccurrence(t *testing.T) {
	data := ics(`
BEGIN:VEVENT
UID:s
DTSTART;TZID=Europe/Amsterdam:20261005T090000
DTEND;TZID=Europe/Amsterdam:20261005T093000
RRULE:FREQ=WEEKLY;COUNT=3
SUMMARY:Sync
ORGANIZER:mailto:ali@example.com
ATTENDEE:mailto:kousha@example.com
ATTENDEE:mailto:ali@example.com
END:VEVENT
BEGIN:VEVENT
UID:s
RECURRENCE-ID;TZID=Europe/Amsterdam:20261012T090000
DTSTART;TZID=Europe/Amsterdam:20261012T100000
DTEND;TZID=Europe/Amsterdam:20261012T103000
SUMMARY:Sync (moved)
ORGANIZER:mailto:kousha@example.com
ATTENDEE:mailto:kousha@example.com
ATTENDEE:mailto:a@example.com
ATTENDEE:mailto:b@example.com
ATTENDEE:mailto:c@example.com
END:VEVENT
BEGIN:VEVENT
UID:s
RECURRENCE-ID;TZID=Europe/Amsterdam:20261019T090000
DTSTART;TZID=Europe/Amsterdam:20261019T110000
DTEND;TZID=Europe/Amsterdam:20261019T113000
SUMMARY:Sync (later)
END:VEVENT`)
	cal := &CalState{Href: "/c/", Account: "icloud:" + me, Objects: map[string]Object{"/c/x.ics": {Href: "/c/x.ics", Data: data}}}
	evs := collectEvents([]*CalState{cal}, time.Date(2026, 10, 1, 0, 0, 0, 0, ams), time.Date(2026, 11, 1, 0, 0, 0, 0, ams), true,
		func(o Object) []vevent { vs, _ := parseObject(o.Data, ams); return vs })
	if len(evs) != 3 {
		t.Fatalf("%d events", len(evs))
	}
	want := []struct {
		n   int
		org bool
	}{{1, false}, {3, true}, {1, false}} // the second has its own lists; the third has the series'
	for i, e := range evs {
		if e.Attendees != want[i].n || e.OrganizerMe != want[i].org {
			t.Errorf("%s: %d %v, want %d %v", e.Title, e.Attendees, e.OrganizerMe, want[i].n, want[i].org)
		}
	}
}

// put places an event on the fake server and reads it into the cache.
func (ta *testApp) put(cal, name, data string) {
	ta.t.Helper()
	ta.f.mu.Lock()
	ta.f.token++
	ta.f.objects[cal][name] = fakeObj{etag: `"` + name + `"`, data: data}
	ta.f.mu.Unlock()
	ta.must("sync")
}

func TestAttendeesInTheJSON(t *testing.T) {
	ta := newTestApp(t)
	ta.put("work", "a.ics", meeting("a", "ORGANIZER:mailto:kousha@example.com\nATTENDEE:mailto:kousha@example.com\nATTENDEE:mailto:ali@example.com"))
	out := ta.must("show", "2026-10-12", "--json")
	for _, want := range []string{`"attendees": 1`, `"organizer_me": true`} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %s in\n%s", want, out)
		}
	}
	ta.must("add", "Alone", "--at", "2026-10-13 9:00")
	if out := ta.must("show", "2026-10-13", "--json"); !strings.Contains(out, `"attendees": 0`) || strings.Contains(out, `"files"`) {
		t.Fatalf("want attendees 0 and no files:\n%s", out)
	}
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAttachFilesDetach(t *testing.T) {
	ta := newTestApp(t)
	ta.must("add", "Dentist", "--at", "2026-10-12 14:00")
	id := ta.events("show", "2026-10-12")[0].ID
	src := t.TempDir()
	report := writeFile(t, src, "report.md", "# Notes\n")
	audio := writeFile(t, src, "call.m4a", strings.Repeat("a", 2500))
	dir := filepath.Join(dataDir(), "files", id)

	if out := ta.must("files", "dentist"); out != "No files on \"Dentist\".\n" {
		t.Fatalf("files of none:\n%q", out)
	}
	if out := ta.must("files", "dentist", "--json"); out != "[]\n" {
		t.Fatalf("files of none, json:\n%q", out)
	}

	out := ta.must("attach", "dentist", report, audio)
	want := "Attached to \"Dentist\" (Mon 12 Oct 14:00) [" + id + "]:\n" +
		"  report.md  8 B  " + filepath.Join(dir, "report.md") + "\n" +
		"  call.m4a  2.5 KB  " + filepath.Join(dir, "call.m4a") + "\n"
	if out != want {
		t.Fatalf("attach:\n%q\nwant\n%q", out, want)
	}
	if _, err := os.Stat(report); err != nil {
		t.Fatal("the source was moved")
	}
	for _, p := range []struct {
		path string
		mode os.FileMode
	}{{dir, 0o700}, {filepath.Join(dir, "report.md"), 0o600}} {
		if fi, err := os.Stat(p.path); err != nil || fi.Mode().Perm() != p.mode {
			t.Fatalf("%s: %v %v", p.path, fi, err)
		}
	}

	// The same name again, a name with a path in it, and what is not a file.
	if out := ta.must("attach", id, report); !strings.Contains(out, "report 2.md") {
		t.Fatalf("a name that is taken:\n%s", out)
	}
	ta.must("attach", id, report)
	if _, err := os.Stat(filepath.Join(dir, "report 3.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := ta.cmd("attach", id, src); err == nil || !strings.Contains(err.Error(), "not a file") {
		t.Fatalf("a folder: %v", err)
	}
	if _, err := ta.cmd("attach", id, filepath.Join(src, "missing")); err == nil {
		t.Fatal("a missing file went through")
	}
	if _, err := ta.cmd("attach", "no such event", report); err == nil {
		t.Fatal("an unknown event")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 4 {
		t.Fatalf("a refused attach left files: %v", entries)
	}

	// files, in text and JSON
	if out := ta.must("files", "Dentist"); !strings.HasPrefix(out, "call.m4a  2.5 KB  "+filepath.Join(dir, "call.m4a")+"\n") || strings.Count(out, "\n") != 4 {
		t.Fatalf("files:\n%s", out)
	}
	var list []StoredFile
	if err := json.Unmarshal([]byte(ta.must("files", "Dentist", "--json")), &list); err != nil || len(list) != 4 || list[0].Name != "call.m4a" || list[0].Size != 2500 || list[0].Path != filepath.Join(dir, "call.m4a") {
		t.Fatalf("files json: %+v %v", list, err)
	}

	// the JSON of events, and the mark of the plain line
	for _, c := range [][]string{{"show", "2026-10-12"}, {"agenda", "--days", "5"}, {"search", "dentist"}} {
		evs := ta.events(c...)
		if len(evs) != 1 || strings.Join(evs[0].Files, ",") != "call.m4a,report 2.md,report 3.md,report.md" {
			t.Fatalf("%v: %+v", c, evs)
		}
	}
	if out := ta.must("show", "2026-10-12"); !strings.Contains(out, "Dentist  ⎘  ") {
		t.Fatalf("no mark:\n%s", out)
	}
	if out := ta.must("attach", "dentist", report, "--json"); !strings.Contains(out, `"files": [`) || !strings.Contains(out, `"report 4.md"`) {
		t.Fatalf("attach --json:\n%s", out)
	}
	ta.must("add", "Lunch", "--at", "2026-10-12 12:00")
	if out := ta.must("show", "2026-10-12"); strings.Count(out, "⎘") != 1 {
		t.Fatalf("only the event with files has the mark:\n%s", out)
	}

	// detach
	if _, err := ta.cmd("detach", "dentist", "report.md"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("detach without --yes: %v", err)
	}
	if _, err := ta.cmd("detach", "dentist", "nope.md", "--yes"); err == nil || !strings.Contains(err.Error(), "call.m4a") {
		t.Fatalf("an unknown file: %v", err)
	}
	if _, err := ta.cmd("detach", "dentist", "../../x", "--yes"); err == nil {
		t.Fatal("a path went through")
	}
	if out := ta.must("detach", "dentist", "report.md", "--yes"); out != "Removed \"report.md\" from \"Dentist\".\n" {
		t.Fatalf("detach:\n%q", out)
	}
	ta.isTTY = true
	ta.in.Reset(strings.NewReader("n\n"))
	if _, err := ta.cmd("detach", "dentist", "call.m4a"); err == nil || !strings.Contains(err.Error(), "not removed") {
		t.Fatalf("a no: %v", err)
	}
	ta.in.Reset(strings.NewReader("y\n"))
	ta.must("detach", "dentist", "call.m4a")
	if _, err := os.Stat(filepath.Join(dir, "call.m4a")); err == nil {
		t.Fatal("not removed")
	}

	// Deleting the event leaves its files.
	ta.must("delete", "Dentist", "--yes")
	if _, err := os.Stat(filepath.Join(dir, "report 2.md")); err != nil {
		t.Fatal("the files went with the event")
	}
}

func TestCleanFileName(t *testing.T) {
	for in, want := range map[string]string{
		"a.m4a":           "a.m4a",
		"../../etc/pw":    "pw",
		`C:\x\y.txt`:      "y.txt",
		"bad\x00na\nme.b": "bad_na_me.b",
		".hidden":         "hidden",
		"..":              "file",
		"":                "file",
		"  spaced .md ":   "spaced .md",
	} {
		if got := cleanFileName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if got := cleanFileName(strings.Repeat("é", 150) + ".mp3"); len(got) > 200 || !strings.HasSuffix(got, ".mp3") {
		t.Errorf("a long name: %d bytes", len(got))
	}
}

// For an agent, attach and detach need Kousha's yes to that exact change.
func TestAgentFileChangesNeedKoushasYes(t *testing.T) {
	t.Setenv("SUSU_HOME", t.TempDir())
	ta := newTestApp(t)
	ta.must("add", "Dentist", "--at", "mon 14:00")
	src := writeFile(t, t.TempDir(), "report.md", "x")
	other := writeFile(t, t.TempDir(), "other.md", "y")

	changeFromAgent = func() bool { return true }
	t.Cleanup(func() { changeFromAgent = func() bool { return false } })

	_, err := ta.cmd("attach", "dentist", src)
	q := question(t, err)
	if !strings.HasPrefix(q, "Change calendar event 'Dentist' on Mon 12 Oct 14:00: attach report.md [") {
		t.Fatal(q)
	}
	if _, err := os.Stat(filepath.Join(dataDir(), "files")); err == nil {
		t.Fatal("files were stored without a yes")
	}
	approve.Add(q)
	if _, err := ta.cmd("attach", "dentist", other); err == nil {
		t.Fatal("another file went through on that yes")
	}
	if _, err := ta.cmd("attach", "dentist", src); err != nil {
		t.Fatalf("with his yes it goes: %v", err)
	}
	if _, err := ta.cmd("attach", "dentist", src); err == nil {
		t.Fatal("one yes, one attach")
	}
	if _, err := ta.cmd("edit", "dentist", "--notes", "x"); err == nil {
		t.Fatal("an attach yes is not an edit yes")
	}

	_, err = ta.cmd("detach", "dentist", "report.md", "--yes")
	dq := question(t, err)
	if !strings.HasPrefix(dq, "Change calendar event 'Dentist' on Mon 12 Oct 14:00: remove the file report.md [") {
		t.Fatal(dq)
	}
	if dq == q {
		t.Fatal("detach asks what attach asked")
	}
	approve.Add(dq)
	if _, err := ta.cmd("detach", "dentist", "report.md", "--yes"); err != nil {
		t.Fatalf("the approved detach: %v", err)
	}
}
