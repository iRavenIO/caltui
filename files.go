package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gitlab.com/koushamad/tuikit/approve"
)

// Files on an event: a calendar server takes no large files, so what goes
// "on" an event (a report, a recording) is kept here, in a folder of this
// computer: <data folder>/files/<event ID>/. They are not synced, and
// deleting the event leaves them. The ID is the one the JSON prints.

var eventIDRe = regexp.MustCompile(`^[0-9a-f]{12}$`)

func filesRoot() string { return filepath.Join(dataDir(), "files") }

// filesDir is the folder of one event's files (it may not exist).
func filesDir(id string) string { return filepath.Join(filesRoot(), id) }

// StoredFile is one file on an event.
type StoredFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Path string `json:"path"`
}

// storedFiles lists the files of one event, by name; none when there is no
// folder.
func storedFiles(id string) []StoredFile {
	if !eventIDRe.MatchString(id) {
		return nil
	}
	ents, err := os.ReadDir(filesDir(id))
	if err != nil {
		return nil
	}
	var out []StoredFile
	for _, de := range ents {
		if !de.Type().IsRegular() {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		out = append(out, StoredFile{Name: de.Name(), Size: fi.Size(), Path: filepath.Join(filesDir(id), de.Name())})
	}
	return out // ReadDir sorts by name
}

// fileIndex tells which events have files, from one read of the files
// folder; a folder is read only when asked about.
type fileIndex struct {
	has   map[string]bool
	names map[string][]string
}

func newFileIndex() *fileIndex {
	ix := &fileIndex{has: map[string]bool{}, names: map[string][]string{}}
	ents, _ := os.ReadDir(filesRoot())
	for _, de := range ents {
		if de.IsDir() && eventIDRe.MatchString(de.Name()) {
			ix.has[de.Name()] = true
		}
	}
	return ix
}

// of gives the names of the files on an event (nil for none).
func (ix *fileIndex) of(id string) []string {
	if !ix.has[id] {
		return nil
	}
	if n, ok := ix.names[id]; ok {
		return n
	}
	var names []string
	for _, f := range storedFiles(id) {
		names = append(names, f.Name)
	}
	ix.names[id] = names
	return names
}

// filesOf is the index of this command, made when first needed.
func (a *app) filesOf(id string) []string {
	if a.files == nil {
		a.files = newFileIndex()
	}
	return a.files.of(id)
}

// cleanFileName makes a safe name for a file in the folder: no path, no
// control characters, no leading dot, a sensible length.
func cleanFileName(name string) string {
	name = strings.NewReplacer("\\", "/").Replace(name)
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimLeft(strings.TrimSpace(name), ".")
	name = strings.TrimSpace(name)
	if name == "" {
		return "file"
	}
	if len(name) > 200 {
		ext := filepath.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		stem := name[:200-len(ext)]
		for !utf8.ValidString(stem) {
			stem = stem[:len(stem)-1]
		}
		name = stem + ext
	}
	return name
}

// copyInto copies src into dir under name; a name that exists becomes
// "name 2.ext", "name 3.ext" and so on. It gives the name used.
func copyInto(dir, name, src string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for n := 1; n < 10000; n++ {
		try := name
		if n > 1 {
			try = fmt.Sprintf("%s %d%s", stem, n, ext)
		}
		out, err := os.OpenFile(filepath.Join(dir, try), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			os.Remove(out.Name())
			return "", err
		}
		if err := out.Close(); err != nil {
			os.Remove(out.Name())
			return "", err
		}
		return try, nil
	}
	return "", errors.New("too many files of that name")
}

func humanSize(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1000*1000:
		return fmt.Sprintf("%.1f KB", float64(n)/1000)
	case n < 1000*1000*1000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

// --- the gate -------------------------------------------------------------------

// A file change is a change to the event for an agent, so it takes the
// calendar-change kind of yes; its keys tell it from an edit.

func (a *app) attachAction(e Event, names []string) approve.Action {
	return approve.Action{Kind: approve.KindCalEdit,
		Summary: fmt.Sprintf("Change calendar event '%s' on %s: attach %s", approve.Plain(e.Title), a.when(e), approve.Plain(strings.Join(names, ", "))),
		Keys:    []string{"event=" + e.ID, "attach=" + approve.Digest(names...)}}
}

func (a *app) detachAction(e Event, name string) approve.Action {
	return approve.Action{Kind: approve.KindCalEdit,
		Summary: fmt.Sprintf("Change calendar event '%s' on %s: remove the file %s", approve.Plain(e.Title), a.when(e), approve.Plain(name)),
		Keys:    []string{"event=" + e.ID, "detach=" + approve.Digest(name)}}
}

// --- the commands ---------------------------------------------------------------

func (a *app) cmdAttach(args []string) error {
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(words) < 2 {
		return errors.New("which event and which files? caltui attach EVENT FILE...")
	}
	ref, srcs := words[0], words[1:]
	var names []string
	for _, src := range srcs {
		fi, err := os.Stat(src)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a file", src)
		}
		names = append(names, cleanFileName(filepath.Base(src)))
	}
	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	e, err := findEventRef(s, ref, a.now())
	if err != nil {
		return err
	}
	if err := gate(a.attachAction(e, names)); err != nil {
		return err
	}
	dir := filesDir(e.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	var stored []StoredFile
	for i, src := range srcs {
		name, err := copyInto(dir, names[i], src)
		if err != nil {
			return fmt.Errorf("%s: %v", src, err)
		}
		fi, _ := os.Stat(filepath.Join(dir, name))
		stored = append(stored, StoredFile{Name: name, Size: fi.Size(), Path: filepath.Join(dir, name)})
	}
	a.files = nil
	if *asJSON {
		return a.printJSON(s, e)
	}
	fmt.Fprintf(a.out, "Attached to %q (%s) [%s]:\n", e.Title, a.when(e), e.ID)
	for _, f := range stored {
		fmt.Fprintf(a.out, "  %s  %s  %s\n", f.Name, humanSize(f.Size), f.Path)
	}
	return nil
}

func (a *app) cmdFiles(args []string) error {
	fs := flag.NewFlagSet("files", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return errors.New("which event? its title or ID: caltui files \"Lunch with Ali\"")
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
	list := storedFiles(e.ID)
	if *asJSON {
		if list == nil {
			list = []StoredFile{}
		}
		return a.encode(list)
	}
	if len(list) == 0 {
		fmt.Fprintf(a.out, "No files on %q.\n", e.Title)
		return nil
	}
	for _, f := range list {
		fmt.Fprintf(a.out, "%s  %s  %s\n", f.Name, humanSize(f.Size), f.Path)
	}
	return nil
}

func (a *app) cmdDetach(args []string) error {
	fs := flag.NewFlagSet("detach", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "")
	words, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(words) != 2 {
		return errors.New("which event and which file? caltui detach EVENT NAME")
	}
	s, err := a.store(time.Minute)
	if err != nil {
		return err
	}
	defer s.Close()
	e, err := findEventRef(s, words[0], a.now())
	if err != nil {
		return err
	}
	var found *StoredFile
	var names []string
	list := storedFiles(e.ID)
	for i, f := range list {
		names = append(names, f.Name)
		if f.Name == words[1] {
			found = &list[i]
		}
	}
	if found == nil {
		if len(names) == 0 {
			return fmt.Errorf("no files on %q", e.Title)
		}
		sort.Strings(names)
		return fmt.Errorf("no file %q on %q; there are: %s", words[1], e.Title, strings.Join(names, ", "))
	}
	if err := gate(a.detachAction(e, found.Name)); err != nil {
		return err
	}
	if !*yes {
		if !a.isTTY {
			return errors.New("add --yes to remove the file without asking")
		}
		fmt.Fprintf(a.out, "Remove %q from %q? [y/N] ", found.Name, e.Title)
		ans, _ := a.in.ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(ans)); a != "y" && a != "yes" {
			return errors.New("not removed")
		}
	}
	if err := os.Remove(found.Path); err != nil {
		return err
	}
	_ = os.Remove(filesDir(e.ID)) // the folder goes with its last file
	a.files = nil
	fmt.Fprintf(a.out, "Removed %q from %q.\n", found.Name, e.Title)
	return nil
}
