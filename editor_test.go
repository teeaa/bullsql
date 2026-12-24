package main

import "testing"

func apply(text string, start, end int, out string) string {
	runes := []rune(text)
	return string(runes[:start]) + out + string(runes[end:])
}

func TestIndent(t *testing.T) {
	for _, c := range []struct {
		text     string
		from, to int
		back     bool
		want     string
	}{
		{"a", 1, 1, false, "a  "},
		{"é\nb\nc", 0, 3, false, "  é\n  b\nc"},
		{"a\nb", 0, 2, false, "  a\nb"}, // ends at the start of the second line
		{"    a\n\tb\n c", 0, 11, true, "  a\nb\nc"},
	} {
		start, end, out, _, _ := indent(c.text, c.from, c.to, c.back)
		if got := apply(c.text, start, end, out); got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
	if got := indentation("  a\n    bc", 9); got != "    " {
		t.Errorf("got %q", got)
	}
}

func TestToggleComment(t *testing.T) {
	text := "SELECT 1\n  FROM é"
	start, end, out, _, _ := toggleComment(text, 0, 17)
	commented := apply(text, start, end, out)
	if want := "-- SELECT 1\n  -- FROM é"; commented != want {
		t.Fatalf("got %q", commented)
	}
	start, end, out, _, _ = toggleComment(commented, 0, len([]rune(commented)))
	if got := apply(commented, start, end, out); got != text {
		t.Errorf("got %q", got)
	}
}
