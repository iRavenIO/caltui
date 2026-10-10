package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"
)

// A small cell canvas the window is drawn on: event blocks, the now line
// and popovers are placed by position, which plain string joining cannot
// do. It renders to ANSI text with as few style changes as it can.

// style of a cell. Colours are "#RRGGBB", or "" for the terminal's own.
type style struct {
	fg, bg                     string
	bold, faint, under, italic bool
}

type cell struct {
	r    rune
	st   style
	wide bool // the right half of a wide character: not printed
}

type colorMode int

const (
	colorsOff colorMode = iota
	colors256
	colorsTrue
)

type canvas struct {
	w, h  int
	cells []cell
}

func newCanvas(w, h int) *canvas {
	cv := &canvas{w: max(w, 1), h: max(h, 1)}
	cv.cells = make([]cell, cv.w*cv.h)
	for i := range cv.cells {
		cv.cells[i].r = ' '
	}
	return cv
}

func (cv *canvas) in(x, y int) bool { return x >= 0 && y >= 0 && x < cv.w && y < cv.h }

func (cv *canvas) at(x, y int) *cell { return &cv.cells[y*cv.w+x] }

// set puts one character; a wide one takes two cells.
func (cv *canvas) set(x, y int, r rune, st style) {
	if !cv.in(x, y) {
		return
	}
	// Writing over half of a wide character blanks the other half.
	if c := cv.at(x, y); c.wide && x > 0 {
		cv.at(x-1, y).r = ' '
	}
	if x+1 < cv.w && cv.at(x+1, y).wide {
		cv.at(x+1, y).r, cv.at(x+1, y).wide = ' ', false
	}
	w := runewidth.RuneWidth(r)
	if w == 2 && x+1 >= cv.w {
		r, w = ' ', 1
	}
	*cv.at(x, y) = cell{r: r, st: st}
	if w == 2 {
		*cv.at(x+1, y) = cell{r: ' ', st: st, wide: true}
	}
}

// text writes s from x, cut to max cells with an ellipsis, and returns the
// cells used. Right-to-left text (Persian) is shaped and put in visual
// order first.
func (cv *canvas) text(x, y int, s string, st style, max int) int {
	if max <= 0 {
		return 0
	}
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if runewidth.StringWidth(s) > max {
		s = runewidth.Truncate(s, max, "…")
	}
	if hasRTL(s) {
		s = visual(s)
	}
	used := 0
	for _, r := range s {
		w := runewidth.RuneWidth(r)
		if w == 0 {
			continue
		}
		if used+w > max {
			break
		}
		cv.set(x+used, y, r, st)
		used += w
	}
	return used
}

// textRight writes s so it ends just before x+w.
func (cv *canvas) textRight(x, y, w int, s string, st style) {
	sw := min(runewidth.StringWidth(s), w)
	cv.text(x+w-sw, y, s, st, sw)
}

// fill paints a rectangle with spaces in st.
func (cv *canvas) fill(x, y, w, h int, st style) {
	for j := y; j < y+h; j++ {
		for i := x; i < x+w; i++ {
			if cv.in(i, j) {
				*cv.at(i, j) = cell{r: ' ', st: st}
			}
		}
	}
}

// restyle changes the style of what is already in a rectangle.
func (cv *canvas) restyle(x, y, w, h int, f func(*style)) {
	for j := y; j < y+h; j++ {
		for i := x; i < x+w; i++ {
			if cv.in(i, j) {
				f(&cv.at(i, j).st)
			}
		}
	}
}

// box draws a rounded frame with a filled inside.
func (cv *canvas) box(x, y, w, h int, frame, inside style) {
	cv.fill(x, y, w, h, inside)
	for i := x + 1; i < x+w-1; i++ {
		cv.set(i, y, '─', frame)
		cv.set(i, y+h-1, '─', frame)
	}
	for j := y + 1; j < y+h-1; j++ {
		cv.set(x, j, '│', frame)
		cv.set(x+w-1, j, '│', frame)
	}
	cv.set(x, y, '╭', frame)
	cv.set(x+w-1, y, '╮', frame)
	cv.set(x, y+h-1, '╰', frame)
	cv.set(x+w-1, y+h-1, '╯', frame)
}

// render turns the canvas into terminal text.
func (cv *canvas) render(mode colorMode) string {
	var b strings.Builder
	for y := 0; y < cv.h; y++ {
		cur := style{}
		for x := 0; x < cv.w; x++ {
			c := cv.at(x, y)
			if c.wide {
				continue
			}
			if mode != colorsOff && c.st != cur {
				b.WriteString(sgr(c.st, mode))
				cur = c.st
			}
			b.WriteRune(c.r)
		}
		if mode != colorsOff && cur != (style{}) {
			b.WriteString("\x1b[0m")
		}
		if y < cv.h-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// plain is the canvas as text without styles (tests).
func (cv *canvas) plain() string { return cv.render(colorsOff) }

func sgr(st style, mode colorMode) string {
	codes := []string{"0"}
	if st.bold {
		codes = append(codes, "1")
	}
	if st.faint {
		codes = append(codes, "2")
	}
	if st.italic {
		codes = append(codes, "3")
	}
	if st.under {
		codes = append(codes, "4")
	}
	if st.fg != "" {
		codes = append(codes, colorCode(st.fg, mode, 38))
	}
	if st.bg != "" {
		codes = append(codes, colorCode(st.bg, mode, 48))
	}
	return "\x1b[" + strings.Join(codes, ";") + "m"
}

func colorCode(hex string, mode colorMode, base int) string {
	r, g, b, ok := rgb(hex)
	if !ok {
		return strconv.Itoa(base - 1) // 37/47: the terminal's default-ish
	}
	if mode == colorsTrue {
		return fmt.Sprintf("%d;2;%d;%d;%d", base, r, g, b)
	}
	return fmt.Sprintf("%d;5;%d", base, nearest256(r, g, b))
}

// nearest256 is the closest colour of the xterm 256-colour palette (the
// 6x6x6 cube or the grey ramp).
func nearest256(r, g, b int) int {
	q := func(v int) int {
		if v < 48 {
			return 0
		}
		if v < 115 {
			return 1
		}
		return (v - 35) / 40
	}
	lv := []int{0, 95, 135, 175, 215, 255}
	cr, cg, cb := q(r), q(g), q(b)
	cube := 16 + 36*cr + 6*cg + cb
	d1 := (r-lv[cr])*(r-lv[cr]) + (g-lv[cg])*(g-lv[cg]) + (b-lv[cb])*(b-lv[cb])
	avg := (r + g + b) / 3
	gi := 23
	if avg < 238 {
		gi = max(0, (avg-3)/10)
	}
	gv := 8 + 10*gi
	d2 := (r-gv)*(r-gv) + (g-gv)*(g-gv) + (b-gv)*(b-gv)
	if d2 < d1 {
		return 232 + gi
	}
	return cube
}

// mix blends two colours: t=0 is a, t=1 is b.
func mix(a, b string, t float64) string {
	ar, ag, ab, ok1 := rgb(a)
	br, bg, bb, ok2 := rgb(b)
	if !ok1 || !ok2 {
		return a
	}
	f := func(x, y int) int { return int(float64(x)*(1-t) + float64(y)*t + 0.5) }
	return fmt.Sprintf("#%02X%02X%02X", f(ar, br), f(ag, bg), f(ab, bb))
}

// readableOn is black or white, whichever reads better on bg.
func readableOn(bg string) string {
	r, g, b, ok := rgb(bg)
	if !ok {
		return ""
	}
	if 0.299*float64(r)+0.587*float64(g)+0.114*float64(b) > 150 {
		return "#000000"
	}
	return "#FFFFFF"
}
