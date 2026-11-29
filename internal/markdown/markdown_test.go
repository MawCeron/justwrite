package markdown

import (
	"strings"
	"testing"
)

// show renders the styles of text as one letter per character, so a test
// can state what it expects as a picture of the line:
//
//	. plain   s syntax   h heading   b strong   e emphasis   B strong+emph
//	~ struck  c code     l link      q quote    r rule       • bullet
//
// A character with Syntax set shows as s (or • for a bullet), whatever else
// it carries: syntax is what the page dims, so that is what matters.
func show(text string) string {
	styles := Parse([]rune(text))
	var b strings.Builder
	for i, r := range []rune(text) {
		if r == '\n' {
			b.WriteByte('\n')
			continue
		}
		s := styles[i]
		switch {
		case s&Bullet != 0:
			b.WriteString("•")
		case s&Rule != 0:
			b.WriteByte('r')
		case s&Syntax != 0:
			b.WriteByte('s')
		case s&Code != 0:
			b.WriteByte('c')
		case s&Link != 0:
			b.WriteByte('l')
		case s&Strong != 0 && s&Emph != 0:
			b.WriteByte('B')
		case s&Strong != 0:
			b.WriteByte('b')
		case s&Emph != 0:
			b.WriteByte('e')
		case s&Strike != 0:
			b.WriteByte('~')
		case s&Heading != 0:
			b.WriteByte('h')
		case s&Quote != 0:
			b.WriteByte('q')
		default:
			b.WriteByte('.')
		}
	}
	return b.String()
}

func TestParse(t *testing.T) {
	tests := []struct {
		name, text, want string
	}{
		{"prose is left alone", "Just some words.", "................"},
		{"heading", "## Title", "ssshhhhh"},
		{"heading with closing hashes", "# Title #", "sshhhhhss"},
		{"a hash in a word is not a closing run", "# C#", "sshh"},
		{"hashtag is not a heading", "#tag", "...."},
		{"seven hashes is not a heading", "####### x", "........."},
		{"emphasis", "an *idea* here", "...seeees....."},
		{"underscore emphasis", "an _idea_ here", "...seeees....."},
		{"strong", "a **big** one", "..ssbbbss...."},
		{"strong and emphasis", "***both***", "sssBBBBsss"},
		{"emphasis inside strong", "**a *b* c**", "ssbbsBsbbss"},
		{"strikethrough", "~~gone~~", "ss~~~~ss"},
		{"a lone asterisk is literal", "2 * 3 = 6", "........."},
		{"an unclosed asterisk is literal", "*not closed", "..........."},
		{"space after the opener is not emphasis", "* not *", "•s....."},
		{"snake_case is not emphasis", "a_b_c", "....."},
		{"code span", "use `go vet` now", "....sccccccs...."},
		{"no emphasis inside code", "`a*b*c`", "scccccs"},
		{"double backtick code", "``a`b``", "sscccss"},
		{"link", "see [the docs](http://x) ok", "....sllllllllsssssssssss..."},
		{"image", "![alt](p.png)", "sslllssssssss"},
		{"link text keeps its emphasis delimiters dim", "[an *x*](u)", "slllslsssss"},
		{"escaped asterisk", `\*not\*`, "s....s."},
		{"bullet list", "- item", "•s...."},
		{"star bullet", "* item", "•s...."},
		{"numbered list", "12. item", "ssss...."},
		{"task list", "- [x] done", "•sssss...."},
		{"quote", "> said *so*", "s.qqqqqsees"},
		{"quote with a list", "> - item", "s.•sqqqq"},
		{"rule", "---", "rrr"},
		{"spaced rule", "* * *", "rrrrr"},
		{"indented text is left as written", "     *x*", ".....ses"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := show(tt.text); got != tt.want {
				t.Errorf("\ntext %q\n got %q\nwant %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestEmphasisInsideALink(t *testing.T) {
	styles := Parse([]rune("[an *x*](u)"))
	if want := Link | Emph; styles[5] != want {
		t.Errorf("x = %b, want Link|Emph (%b)", styles[5], want)
	}
}

func TestQuoteSpaceIsQuoteStyled(t *testing.T) {
	// The space after ">" is part of the marker in CommonMark, but it is
	// painted with the quote: dimming a space would show nothing anyway.
	styles := Parse([]rune("> a"))
	if styles[0] != Syntax {
		t.Errorf("'>' = %b, want Syntax", styles[0])
	}
	if styles[2]&Quote == 0 {
		t.Errorf("quoted text = %b, want Quote", styles[2])
	}
}

func TestFencedCode(t *testing.T) {
	text := "before *x*\n```go\nfunc *f*()\n```\nafter *y*"
	want := ".......ses\n" +
		"sssss\n" +
		"cccccccccc\n" +
		"sss\n" +
		"......ses"
	if got := show(text); got != want {
		t.Errorf("\n got:\n%s\nwant:\n%s", got, want)
	}
}

func TestUnclosedFenceRunsToTheEnd(t *testing.T) {
	if got := show("~~~\n# not a heading"); got != "sss\nccccccccccccccc" {
		t.Errorf("got %q", got)
	}
}

func TestShorterFenceDoesNotClose(t *testing.T) {
	if got := show("````\n```\n````"); got != "ssss\nccc\nssss" {
		t.Errorf("got %q", got)
	}
}

func TestEmptyDocument(t *testing.T) {
	if got := Parse(nil); len(got) != 0 {
		t.Errorf("Parse(nil) = %v", got)
	}
}

func TestStylesMatchTheDocumentLength(t *testing.T) {
	// One style per rune, whatever the text: the page indexes it by rune.
	for _, text := range []string{"", "\n", "\n\n", "é *ü*\n", "# 日本語\n- 🌍"} {
		if got, want := len(Parse([]rune(text))), len([]rune(text)); got != want {
			t.Errorf("%q: %d styles for %d runes", text, got, want)
		}
	}
}

func TestHighlighterCaches(t *testing.T) {
	var h Highlighter
	buf := []rune("*a*")
	first := h.Styles(buf)
	if &h.Styles(buf)[0] != &first[0] {
		t.Error("the same text was parsed again")
	}

	buf[1] = 'b'
	if h.Styles(buf)[1] != Emph {
		t.Error("a changed text kept the old styles")
	}

	// Modifying the caller's slice afterwards must not corrupt the cache.
	buf[0] = 'x'
	if h.Styles([]rune("*b*"))[0] != Syntax {
		t.Error("the cache shares memory with the caller's buffer")
	}
}

func TestHeadingLevel(t *testing.T) {
	for text, want := range map[string]int{
		"# Title":      1,
		"### Title":    3,
		"###### Title": 6,
		"##":           2,
		"Prose":        0,
		"#hashtag":     0,
	} {
		for i, s := range Parse([]rune(text)) {
			if s.Level() != want {
				t.Errorf("%q: character %d is level %d, want %d", text, i, s.Level(), want)
			}
		}
	}
}
