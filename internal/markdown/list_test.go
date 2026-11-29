package markdown

import "testing"

func TestListItem(t *testing.T) {
	for _, c := range []struct {
		line string
		n    int
		next string
	}{
		{"- milk", 2, "- "},
		{"* milk", 2, "* "},
		{"+ ", 2, "+ "},
		{"  - nested", 4, "  - "},
		{"1. first", 3, "2. "},
		{"9) ninth", 3, "10) "},
		{"- [x] done", 6, "- [ ] "},
		{"- [ ] ", 6, "- [ ] "},
		{"Prose", 0, ""},
		{"-dash", 0, ""},
		{"* * *", 0, ""}, // a rule
		{"2026. was a year", 6, "2027. "},
	} {
		n, next := ListItem([]rune(c.line))
		if n != c.n || next != c.next {
			t.Errorf("ListItem(%q) = %d, %q; want %d, %q", c.line, n, next, c.n, c.next)
		}
	}
}
