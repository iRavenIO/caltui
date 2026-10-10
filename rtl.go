package main

import "unicode"

// Copied from amtui. foot (like most terminals) neither joins Arabic-script letters nor reorders
// right-to-left text, so Persian titles show up as isolated letters in the
// wrong order. visual() does both itself: it maps each letter to its
// contextual presentation form (initial/medial/final/isolated, plus lam-alef
// ligatures) and then lays the line out in visual order.

type joinForms struct {
	iso, fin, ini, med rune // ini/med are 0 for right-joining letters
}

var arabicForms = map[rune]joinForms{
	0x0621: {0xFE80, 0, 0, 0}, // hamza, non-joining
	0x0622: {0xFE81, 0xFE82, 0, 0},
	0x0623: {0xFE83, 0xFE84, 0, 0},
	0x0624: {0xFE85, 0xFE86, 0, 0},
	0x0625: {0xFE87, 0xFE88, 0, 0},
	0x0626: {0xFE89, 0xFE8A, 0xFE8B, 0xFE8C},
	0x0627: {0xFE8D, 0xFE8E, 0, 0},
	0x0628: {0xFE8F, 0xFE90, 0xFE91, 0xFE92},
	0x0629: {0xFE93, 0xFE94, 0, 0},
	0x062A: {0xFE95, 0xFE96, 0xFE97, 0xFE98},
	0x062B: {0xFE99, 0xFE9A, 0xFE9B, 0xFE9C},
	0x062C: {0xFE9D, 0xFE9E, 0xFE9F, 0xFEA0},
	0x062D: {0xFEA1, 0xFEA2, 0xFEA3, 0xFEA4},
	0x062E: {0xFEA5, 0xFEA6, 0xFEA7, 0xFEA8},
	0x062F: {0xFEA9, 0xFEAA, 0, 0},
	0x0630: {0xFEAB, 0xFEAC, 0, 0},
	0x0631: {0xFEAD, 0xFEAE, 0, 0},
	0x0632: {0xFEAF, 0xFEB0, 0, 0},
	0x0633: {0xFEB1, 0xFEB2, 0xFEB3, 0xFEB4},
	0x0634: {0xFEB5, 0xFEB6, 0xFEB7, 0xFEB8},
	0x0635: {0xFEB9, 0xFEBA, 0xFEBB, 0xFEBC},
	0x0636: {0xFEBD, 0xFEBE, 0xFEBF, 0xFEC0},
	0x0637: {0xFEC1, 0xFEC2, 0xFEC3, 0xFEC4},
	0x0638: {0xFEC5, 0xFEC6, 0xFEC7, 0xFEC8},
	0x0639: {0xFEC9, 0xFECA, 0xFECB, 0xFECC},
	0x063A: {0xFECD, 0xFECE, 0xFECF, 0xFED0},
	0x0640: {0x0640, 0x0640, 0x0640, 0x0640}, // tatweel
	0x0641: {0xFED1, 0xFED2, 0xFED3, 0xFED4},
	0x0642: {0xFED5, 0xFED6, 0xFED7, 0xFED8},
	0x0643: {0xFED9, 0xFEDA, 0xFEDB, 0xFEDC},
	0x0644: {0xFEDD, 0xFEDE, 0xFEDF, 0xFEE0},
	0x0645: {0xFEE1, 0xFEE2, 0xFEE3, 0xFEE4},
	0x0646: {0xFEE5, 0xFEE6, 0xFEE7, 0xFEE8},
	0x0647: {0xFEE9, 0xFEEA, 0xFEEB, 0xFEEC},
	0x0648: {0xFEED, 0xFEEE, 0, 0},
	0x0649: {0xFEEF, 0xFEF0, 0, 0},
	0x064A: {0xFEF1, 0xFEF2, 0xFEF3, 0xFEF4},
	// Persian letters
	0x067E: {0xFB56, 0xFB57, 0xFB58, 0xFB59}, // peh
	0x0686: {0xFB7A, 0xFB7B, 0xFB7C, 0xFB7D}, // tcheh
	0x0698: {0xFB8A, 0xFB8B, 0, 0},           // jeh
	0x06A9: {0xFB8E, 0xFB8F, 0xFB90, 0xFB91}, // keheh
	0x06AF: {0xFB92, 0xFB93, 0xFB94, 0xFB95}, // gaf
	0x06C0: {0xFBA4, 0xFBA5, 0, 0},           // heh with yeh above
	0x06CC: {0xFBFC, 0xFBFD, 0xFBFE, 0xFBFF}, // farsi yeh
}

// lam + alef variants -> {isolated, final} ligature
var lamAlef = map[rune][2]rune{
	0x0622: {0xFEF5, 0xFEF6},
	0x0623: {0xFEF7, 0xFEF8},
	0x0625: {0xFEF9, 0xFEFA},
	0x0627: {0xFEFB, 0xFEFC},
}

const zwnj = 0x200C

func isMark(r rune) bool { return unicode.Is(unicode.Mn, r) }

func joinsNext(r rune) bool { f, ok := arabicForms[r]; return ok && f.ini != 0 }
func joinsPrev(r rune) bool { f, ok := arabicForms[r]; return ok && f.fin != 0 }

func isRTL(r rune) bool {
	switch {
	case r >= 0x0660 && r <= 0x0669, r >= 0x06F0 && r <= 0x06F9: // Arabic-Indic digits run LTR
		return false
	case r >= 0x0590 && r <= 0x08FF, r >= 0xFB1D && r <= 0xFDFF, r >= 0xFE70 && r <= 0xFEFF, r == zwnj:
		return true
	}
	return false
}

func hasRTL(s string) bool {
	for _, r := range s {
		if isRTL(r) {
			return true
		}
	}
	return false
}

// shape replaces Arabic-script letters with their contextual forms.
func shape(rs []rune) []rune {
	prevBase := func(i int) rune {
		for j := i - 1; j >= 0; j-- {
			if !isMark(rs[j]) {
				return rs[j]
			}
		}
		return 0
	}
	nextBase := func(i int) (rune, int) {
		for j := i + 1; j < len(rs); j++ {
			if !isMark(rs[j]) {
				return rs[j], j
			}
		}
		return 0, -1
	}
	out := make([]rune, 0, len(rs))
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		f, ok := arabicForms[r]
		if !ok {
			if r != zwnj {
				out = append(out, r)
			}
			continue
		}
		joinedBefore := joinsNext(prevBase(i)) && f.fin != 0
		next, ni := nextBase(i)
		if r == 0x0644 { // lam-alef ligature
			if lig, ok := lamAlef[next]; ok {
				// keep any marks that sat between lam and alef
				for j := i + 1; j < ni; j++ {
					out = append(out, rs[j])
				}
				if joinedBefore {
					out = append(out, lig[1])
				} else {
					out = append(out, lig[0])
				}
				i = ni
				continue
			}
		}
		joinedAfter := f.ini != 0 && joinsPrev(next)
		switch {
		case joinedBefore && joinedAfter:
			out = append(out, f.med)
		case joinedBefore:
			out = append(out, f.fin)
		case joinedAfter:
			out = append(out, f.ini)
		default:
			out = append(out, f.iso)
		}
	}
	return out
}

var mirror = map[rune]rune{'(': ')', ')': '(', '[': ']', ']': '[', '{': '}', '}': '{', '<': '>', '>': '<', '«': '»', '»': '«'}

// visual returns s shaped and in left-to-right display order.
func visual(s string) string {
	if !hasRTL(s) {
		return s
	}
	rs := shape([]rune(s))

	const (
		dN = iota
		dL
		dR
	)
	dir := make([]int, len(rs))
	para := dN
	for i, r := range rs {
		switch {
		case isRTL(r):
			dir[i] = dR
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			dir[i] = dL
		case isMark(r) && i > 0:
			dir[i] = dir[i-1]
		}
		if para == dN && dir[i] != dN {
			para = dir[i]
		}
	}
	// Neutrals take the direction of their surroundings when both sides
	// agree, otherwise the paragraph direction.
	for i := 0; i < len(rs); i++ {
		if dir[i] != dN {
			continue
		}
		j := i
		for j < len(rs) && dir[j] == dN {
			j++
		}
		before, after := para, para
		if i > 0 {
			before = dir[i-1]
		}
		if j < len(rs) {
			after = dir[j]
		}
		d := para
		if before == after {
			d = before
		}
		for k := i; k < j; k++ {
			dir[k] = d
		}
		i = j - 1
	}

	type run struct {
		rtl bool
		rs  []rune
	}
	var runs []run
	for i, r := range rs {
		rtl := dir[i] == dR
		if len(runs) == 0 || runs[len(runs)-1].rtl != rtl {
			runs = append(runs, run{rtl: rtl})
		}
		runs[len(runs)-1].rs = append(runs[len(runs)-1].rs, r)
	}
	if para == dR {
		for a, b := 0, len(runs)-1; a < b; a, b = a+1, b-1 {
			runs[a], runs[b] = runs[b], runs[a]
		}
	}
	out := make([]rune, 0, len(rs))
	for _, rn := range runs {
		if !rn.rtl {
			out = append(out, rn.rs...)
			continue
		}
		// Reverse by cluster so combining marks stay after their base letter.
		var clusters [][]rune
		for _, r := range rn.rs {
			if isMark(r) && len(clusters) > 0 {
				clusters[len(clusters)-1] = append(clusters[len(clusters)-1], r)
				continue
			}
			if m, ok := mirror[r]; ok {
				r = m
			}
			clusters = append(clusters, []rune{r})
		}
		for c := len(clusters) - 1; c >= 0; c-- {
			out = append(out, clusters[c]...)
		}
	}
	return string(out)
}
