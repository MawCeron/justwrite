package ui

import (
	"path/filepath"
	"strings"

	"github.com/MawCeron/justwrite/internal/markdown"
	"github.com/charmbracelet/lipgloss"
)

// markdownExts are the extensions whose documents get Markdown styling.
var markdownExts = []string{".md", ".markdown", ".mdown", ".mkd", ".mkdn"}

// isMarkdown reports whether the document at path is styled as Markdown. A
// document not saved anywhere yet is: Markdown is what most prose is written
// in, and plain prose with no Markdown in it looks exactly the same either
// way. Any other extension is left as plain text — a .txt is not Markdown
// just because it happens to contain an asterisk.
func isMarkdown(path string) bool {
	if path == "" {
		return true
	}
	ext := strings.ToLower(filepath.Ext(path))
	for _, e := range markdownExts {
		if ext == e {
			return true
		}
	}
	return false
}

// mdStyles is the style of every rune of the document, or nil when the
// document is not Markdown and every rune is plain text.
func (a App) mdStyles() []markdown.Style {
	if !isMarkdown(a.ed.Path) {
		return nil
	}
	if a.md == nil {
		return markdown.Parse(a.ed.Runes())
	}
	return a.md.Styles(a.ed.Runes())
}

// bulletGlyph is what a "-", "*" or "+" list marker is drawn as, away from
// the cursor. It is one cell wide, like the character it stands in for, so
// nothing on the page moves when the cursor arrives and the real character
// comes back.
const bulletGlyph = "•"

// mdPalette is the active theme's palette, kept for building Markdown styles
// on demand: there are too many combinations of flags to build them all
// up front, and most documents only ever use a handful.
var (
	mdPalette    palette
	mdStyleCache = map[markdown.Style]lipgloss.Style{}
)

// resetMarkdownStyles is called by applyTheme: every cached style was built
// from the old theme's colours.
func resetMarkdownStyles(p palette) {
	mdPalette = p
	clear(mdStyleCache)
}

// mdStyle is how text carrying s is painted on the page. It starts from
// textStyle so a theme's page background carries through.
//
// Colour is spent sparingly, as everywhere else in justwrite: headings take
// the accent, code and links the secondary accent, and syntax recedes into
// the quiet colour. Everything else is weight and slant, which every theme —
// mono included — can show without a colour to its name.
func mdStyle(s markdown.Style) lipgloss.Style {
	if st, ok := mdStyleCache[s]; ok {
		return st
	}
	p := mdPalette
	st := textStyle

	switch {
	case s&(markdown.Syntax|markdown.Rule) != 0:
		st = st.Foreground(p.quiet)
	case s&markdown.Heading != 0:
		st = st.Foreground(p.accent).Bold(true)
	case s&markdown.Code != 0:
		st = st.Foreground(p.accentText)
	case s&markdown.Link != 0:
		st = st.Foreground(p.accentText).Underline(true)
	}

	// Weight and slant carry through syntax too, so the asterisks around a
	// bold word are bold themselves and sit evenly with it.
	if s&(markdown.Strong|markdown.Heading) != 0 {
		st = st.Bold(true)
	}
	if s&(markdown.Emph|markdown.Quote) != 0 && s&markdown.Code == 0 {
		st = st.Italic(true)
	}
	if s&markdown.Strike != 0 && s&markdown.Syntax == 0 {
		st = st.Strikethrough(true)
	}

	mdStyleCache[s] = st
	return st
}
