package jsstr

import "testing"

func TestLen(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"abc", 3},
		{"a😀", 3},
		{"é", 1},
		{"日本", 2},
		{"👍🏽", 4},
		{"\xff", 1},
	}
	for _, c := range cases {
		if got := Len(c.in); got != c.want {
			t.Errorf("Len(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestSlice(t *testing.T) {
	cases := []struct {
		in         string
		start, end int
		want       string
	}{
		{"hello", 0, 3, "hel"},
		{"hello", 1, 100, "ello"},
		{"hello", -3, 5, "llo"},
		{"hello", 0, -1, "hell"},
		{"hello", 3, 1, ""},
		{"a😀b", 0, 3, "a😀"},
		// JS would keep the first half of the pair; Slice drops the character.
		{"a😀b", 0, 2, "a"},
		{"a😀b", 2, 4, "b"},
		{"a😀b", 1, 4, "😀b"},
		{"😀😀", 0, 4, "😀😀"},
		{"", 0, 10, ""},
	}
	for _, c := range cases {
		if got := Slice(c.in, c.start, c.end); got != c.want {
			t.Errorf("Slice(%q, %d, %d) = %q, want %q", c.in, c.start, c.end, got, c.want)
		}
	}
}
