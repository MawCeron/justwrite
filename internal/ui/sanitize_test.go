package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// hostile is text from outside the program that a terminal would obey if it
// were written raw: an OSC 52 clipboard write ended by BEL, a CSI clear
// screen, and a C1 CSI.
const hostile = "a\x1b]52;c;aGk=\x07b\x1b[2Jc\u009bd"

// assertInert fails if any of hostile's instructions reached out raw. The
// renderer's own styling is CSI SGR, so a bare ESC [ is not checked; the
// injected clear screen is, by its full sequence.
func assertInert(t *testing.T, where, out string) {
	t.Helper()
	for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\u009b"} {
		if strings.Contains(out, bad) {
			t.Errorf("%s: output holds %q", where, bad)
		}
	}
}

func TestThePageShowsControlCharactersAsPictures(t *testing.T) {
	a := testApp(t)
	a.ed.SetText(hostile)

	out := a.View()

	assertInert(t, "page", out)
	if !strings.Contains(out, "a␛]52;c;aGk=␇b␛[2Jc�d") {
		t.Errorf("page does not show the pictures:\n%s", ansi.Strip(out))
	}
	for i, row := range strings.Split(out, "\n") {
		if w := ansi.StringWidth(row); w > a.w {
			t.Errorf("row %d is %d cells wide, want at most %d", i, w, a.w)
		}
	}
}

// A file's name reaches the bar and the title, and an error quoting its path
// reaches the bar too.
func TestTheBarAndTitleShowControlCharactersAsPictures(t *testing.T) {
	a := testApp(t)
	a.ed.Path = "/tmp/" + hostile + ".md"
	a.status, a.statusErr = "open /tmp/"+hostile+": denied", true

	assertInert(t, "status bar", a.statusBar())
	assertInert(t, "title", a.windowTitle())
	if !strings.Contains(a.windowTitle(), "a␛]52") {
		t.Errorf("title = %q, want the pictures", a.windowTitle())
	}
}
