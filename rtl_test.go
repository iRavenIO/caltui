package main

import "testing"

func TestVisual(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Hello", "Hello"},
		// seen initial, lam-alef final ligature, meem isolated; reversed for display
		{"سلام", "ﻡﻼﺳ"},
		// gaf initial + lam final (Persian letter from Forms-A)
		{"گل", "ﻞﮔ"},
		// two RTL words: word order is reversed as well
		{"من تو", "ﻮﺗ ﻦﻣ"},
		// RTL title with a Latin part: the Latin stays readable, on the left
		{"تنها/ Tanha", "Tanha /ﺎﻬﻨﺗ"},
		// ZWNJ breaks joining and is dropped
		{"می‌روم", "ﻡﻭﺭﯽﻣ"},
		// digits keep their LTR order inside an RTL line
		{"آهنگ 12", "12 ﮓﻨﻫﺁ"},
	}
	for _, c := range cases {
		if got := visual(c.in); got != c.want {
			t.Errorf("visual(%q) = %U, want %U", c.in, []rune(got), []rune(c.want))
		}
	}
}
