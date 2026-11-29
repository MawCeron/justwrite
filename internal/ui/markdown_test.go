package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestIsMarkdown(t *testing.T) {
	for path, want := range map[string]bool{
		"":               true, // not saved yet
		"draft.md":       true,
		"Draft.MD":       true,
		"notes.markdown": true,
		"a/b/c.mkd":      true,
		"plain.txt":      false,
		"main.go":        false,
		"README":         false,
	} {
		if got := isMarkdown(path); got != want {
			t.Errorf("isMarkdown(%q) = %v, want %v", path, got, want)
		}
	}
}

// pageText is the page's rows with the styling stripped: what a reader
// would see, character for character.
func pageText(a App) []string {
	rows := a.page()
	for i, r := range rows {
		rows[i] = strings.TrimSpace(ansi.Strip(r))
	}
	return rows
}

func TestListMarkersAreBulletsAwayFromTheCursor(t *testing.T) {
	a := testApp(t)
	a.ed.Path = "list.md"
	a.ed.SetText("- one\n- two")
	a.ed.SetCursor(len([]rune("- one\n- t"))) // on the second item

	rows := pageText(a)
	if rows[0] != "• one" {
		t.Errorf("item away from the cursor = %q, want %q", rows[0], "• one")
	}
	if rows[1] != "- two" {
		t.Errorf("item under the cursor = %q, want %q", rows[1], "- two")
	}
}

func TestNonMarkdownDocumentsAreLeftAlone(t *testing.T) {
	a := testApp(t)
	a.ed.Path = "list.txt"
	a.ed.SetText("- one\n- two")
	a.ed.SetCursor(a.ed.Len())

	if rows := pageText(a); rows[0] != "- one" {
		t.Errorf("a .txt list item became %q", rows[0])
	}
}

func TestMarkdownNeverChangesTheText(t *testing.T) {
	// Every character of the document is on the page, exactly as typed:
	// Markdown is only ever paint. (Bar the bullet, which stands in for its
	// marker cell for cell.)
	const doc = "# Title\n\nSome *emphasis*, **strong**, `code` and a [link](http://x).\n\n> quoted\n\n1. first"
	a := testApp(t)
	a.ed.Path = "doc.md"
	a.ed.SetText(doc)
	a.ed.SetCursor(0)

	var got []string
	for _, r := range pageText(a) {
		if r != "" {
			got = append(got, r)
		}
	}
	var want []string
	for _, l := range strings.Split(doc, "\n") {
		if l != "" {
			want = append(want, l)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("page:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMarkdownIsStyled(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	render := func(path string) string {
		a := testApp(t)
		a.ed.Path = path
		a.ed.SetText("plain **strong**")
		a.ed.SetCursor(0)
		return a.page()[0]
	}
	if render("a.md") == render("a.txt") {
		t.Error("strong text in a .md looks the same as in a .txt")
	}
}

func TestPlainProseRendersAsBefore(t *testing.T) {
	// Prose with no Markdown in it must come out byte for byte as it did
	// before Markdown styling existed: the README's screens depend on it,
	// and so does anyone who never types an asterisk.
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(prev) })

	render := func(path string) []string {
		a := testApp(t)
		a.ed.Path = path
		a.ed.SetText(lorem)
		a.ed.SetCursor(10)
		return a.page()
	}
	md, txt := render("lorem.md"), render("lorem.txt")
	for i := range md {
		if md[i] != txt[i] {
			t.Fatalf("row %d differs:\n md %q\ntxt %q", i, md[i], txt[i])
		}
	}
}

func TestEnterContinuesAList(t *testing.T) {
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	for _, c := range []struct {
		name, path, text string
		cursor           int // -1 for the end
		want             string
	}{
		{"bullet", "a.md", "- milk", -1, "- milk\n- "},
		{"numbered", "a.md", "1. milk", -1, "1. milk\n2. "},
		{"task", "a.md", "- [x] milk", -1, "- [x] milk\n- [ ] "},
		{"split an item", "a.md", "- milk eggs", len("- milk"), "- milk\n-  eggs"},
		{"empty item ends the list", "a.md", "- milk\n- ", -1, "- milk\n"},
		{"cursor in the marker", "a.md", "- milk", 1, "-\n milk"},
		{"prose", "a.md", "milk", -1, "milk\n"},
		{"not markdown", "a.txt", "- milk", -1, "- milk\n"},
	} {
		a := testApp(t)
		a.ed.Path = c.path
		a.ed.SetText(c.text)
		if c.cursor < 0 {
			a.ed.SetCursor(a.ed.Len())
		} else {
			a.ed.SetCursor(c.cursor)
		}
		a, _ = press(a, enter)
		if got := a.ed.Text(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEnterTwiceLeavesTheList(t *testing.T) {
	a := testApp(t)
	a.ed.Path = "a.md"
	a.ed.SetText("- milk")
	a.ed.SetCursor(a.ed.Len())
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	a, _ = press(a, enter)
	a, _ = press(a, enter)
	for _, r := range "Prose" {
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if got, want := a.ed.Text(), "- milk\nProse"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
