package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// readSecret reads a password at the terminal, showing a • for each
// character so a paste that did not arrive is seen at once. Backspace and
// ctrl-u edit, ctrl-c cancels, escape sequences (bracketed-paste markers,
// arrow keys) are ignored. While it waits, watch is asked now and then
// for a password found elsewhere (the clipboard); one it gives ends the
// prompt as if typed.
func readSecret(in *os.File, out io.Writer, watch func() (string, bool)) (string, error) {
	fd := int(in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(fd, state)
	return editSecret(pollReader{in}, out, watch)
}

// pollReader reads what is there, or nothing after a short wait, so the
// prompt can look at the clipboard between keys.
type pollReader struct{ f *os.File }

func (r pollReader) Read(p []byte) (int, error) {
	fds := []unix.PollFd{{Fd: int32(r.f.Fd()), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, 300)
	if n == 0 || errors.Is(err, unix.EINTR) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return r.f.Read(p)
}

func editSecret(in io.Reader, out io.Writer, watch func() (string, bool)) (string, error) {
	var pw []byte
	buf := make([]byte, 256)
	esc := 0 // 1 after ESC, 2 inside a CSI sequence
	for {
		n, err := in.Read(buf)
		for _, b := range buf[:n] {
			switch {
			case esc == 1:
				esc = 0
				if b == '[' {
					esc = 2
				}
			case esc == 2:
				if b >= 0x40 && b <= 0x7e {
					esc = 0
				}
			case b == 0x1b:
				esc = 1
			case b == '\r' || b == '\n':
				io.WriteString(out, "\r\n")
				return string(pw), nil
			case b == 3: // ctrl-c
				io.WriteString(out, "\r\n")
				return "", errors.New("cancelled")
			case b == 4 && len(pw) == 0: // ctrl-d
				io.WriteString(out, "\r\n")
				return "", io.EOF
			case b == 0x7f || b == 8: // backspace
				if len(pw) > 0 {
					_, size := utf8.DecodeLastRune(pw)
					pw = pw[:len(pw)-size]
					io.WriteString(out, "\b \b")
				}
			case b == 0x15: // ctrl-u
				io.WriteString(out, strings.Repeat("\b \b", utf8.RuneCount(pw)))
				pw = pw[:0]
			case b < 0x20:
				// other control keys mean nothing here
			default:
				pw = append(pw, b)
				if b&0xc0 != 0x80 { // one mark per character, not per byte
					io.WriteString(out, "•")
				}
			}
		}
		if err != nil {
			io.WriteString(out, "\r\n")
			if len(pw) > 0 {
				return string(pw), nil
			}
			return "", err
		}
		if n == 0 && len(pw) == 0 && watch != nil {
			if found, ok := watch(); ok {
				io.WriteString(out, strings.Repeat("•", utf8.RuneCountInString(found))+"  (from the clipboard)\r\n")
				return found, nil
			}
		}
	}
}

// readClipboard gives the clipboard's text, with whatever tool this
// system has: pbpaste on a Mac; wl-paste, xclip or xsel on Linux.
func readClipboard() (string, bool) {
	var tries [][]string
	if runtime.GOOS == "darwin" {
		tries = [][]string{{"pbpaste"}}
	} else {
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			tries = append(tries, []string{"wl-paste", "--no-newline", "--type", "text"})
		}
		if os.Getenv("DISPLAY") != "" {
			tries = append(tries, []string{"xclip", "-o", "-selection", "clipboard"}, []string{"xsel", "--clipboard", "--output"})
		}
	}
	for _, t := range tries {
		if _, err := exec.LookPath(t[0]); err != nil {
			continue
		}
		cmd := exec.Command(t[0], t[1:]...)
		done := make(chan struct{})
		timer := time.AfterFunc(time.Second, func() {
			select {
			case <-done:
			default:
				if cmd.Process != nil {
					cmd.Process.Kill()
				}
			}
		})
		out, err := cmd.Output()
		close(done)
		timer.Stop()
		if err == nil {
			return string(out), true
		}
	}
	return "", false
}

// canReadClipboard reports whether readClipboard has a tool to use.
func canReadClipboard() bool {
	if runtime.GOOS == "darwin" {
		return true
	}
	for _, t := range []struct{ env, tool string }{{"WAYLAND_DISPLAY", "wl-paste"}, {"DISPLAY", "xclip"}, {"DISPLAY", "xsel"}} {
		if os.Getenv(t.env) != "" {
			if _, err := exec.LookPath(t.tool); err == nil {
				return true
			}
		}
	}
	return false
}

// openURL opens a page in the default browser; false when there is no
// browser to open (no desktop, as over SSH).
func openURL(u string) bool {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	} else if os.Getenv("WAYLAND_DISPLAY") == "" && os.Getenv("DISPLAY") == "" {
		return false
	}
	cmd := exec.Command(name, u)
	if cmd.Start() != nil {
		return false
	}
	go cmd.Wait()
	return true
}
