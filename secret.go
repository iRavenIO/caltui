package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"
)

// readSecret reads a password at the terminal, showing a • for each
// character so a paste that did not arrive is seen at once. Backspace and
// ctrl-u edit, ctrl-c cancels, escape sequences (bracketed-paste markers,
// arrow keys) are ignored.
func readSecret(in *os.File, out io.Writer) (string, error) {
	fd := int(in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return "", err
	}
	defer term.Restore(fd, state)
	return editSecret(in, out)
}

func editSecret(in io.Reader, out io.Writer) (string, error) {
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
	}
}
