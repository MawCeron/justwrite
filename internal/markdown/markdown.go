// Package markdown works out how each character of a Markdown document should
// look on the page: which runs are headings, emphasis, code or links, and
// which characters are only syntax.
//
// It never adds, removes or moves a character. The page shows exactly the
// text that is in the file, one cell per cell; Markdown only changes how that
// text is painted. Syntax is dimmed rather than hidden, so wrapping, cursor
// movement and selection stay what they are for plain prose, and what you see
// is always what you would be editing.
//
// The parser is deliberately small: it covers the Markdown people write
// prose in (headings, emphasis, lists, quotes, code, links, rules), line by
// line, and does not try to be a CommonMark implementation. Where it guesses
// wrong, the cost is a word painted plainly or in italics, never a change to
// the document.
package markdown

import (
	"slices"
	"unicode"
)

// Style is a set of flags describing one character. Flags combine: a word in
// bold inside a heading is Heading|Strong.
type Style uint16

const (
	Syntax  Style = 1 << iota // a character that is Markdown, not prose: dimmed
	Heading                   // the text of a heading
	Strong                    // **strong** or __strong__
	Emph                      // *emphasis* or _emphasis_
	Strike                    // ~~struck~~
	Code                      // `code` and fenced code blocks
	Link                      // the text of a [link](...)
	Quote                     // the text of a > blockquote
	Rule                      // a thematic break: --- *** ___
	Bullet                    // a - * + list marker, which the page may draw as a bullet
)

// A heading's level, 1 to 6, is kept in the bits above the flags, on every
// character of the heading line, so the page can set an h1 apart from an h3.
const (
	levelShift       = 11
	levelMask  Style = 7 << levelShift
)

// Level is the heading level s belongs to, or 0 outside a heading.
func (s Style) Level() int { return int(s&levelMask) >> levelShift }

func withLevel(n int) Style { return Style(n) << levelShift }

// Plain is ordinary prose.
const Plain Style = 0

// Highlighter caches the styles of the last document it saw, so the many
// renders a document gets between edits (a blinking cursor redraws the page
// twice a second) cost a comparison rather than a parse.
type Highlighter struct {
	buf    []rune
	styles []Style
}

// Styles returns one Style per rune of buf. The slice is shared with the
// cache: callers must not modify it.
func (h *Highlighter) Styles(buf []rune) []Style {
	if h.styles != nil && slices.Equal(h.buf, buf) {
		return h.styles
	}
	h.styles = Parse(buf)
	h.buf = append(h.buf[:0], buf...)
	return h.styles
}

// Parse styles every rune of buf.
func Parse(buf []rune) []Style {
	out := make([]Style, len(buf))
	var fence []rune // the fence that opened the code block we are in, if any

	for start := 0; start <= len(buf); {
		end := start
		for end < len(buf) && buf[end] != '\n' {
			end++
		}
		fence = parseLine(buf[start:end], out[start:end], fence)
		start = end + 1
	}
	return out
}

// parseLine styles one line and reports the fence still open after it.
func parseLine(line []rune, out []Style, fence []rune) []rune {
	indent := leadingSpaces(line)

	// Inside a fenced code block everything is code, until the closing fence.
	if fence != nil {
		if indent <= 3 && closesFence(line[indent:], fence) {
			fill(out, Syntax)
			return nil
		}
		fill(out, Code)
		return fence
	}

	if indent > 3 {
		// An indented code block in CommonMark; in prose it is far more often
		// a deliberately indented paragraph. Leave it as written.
		inline(line, out, Plain)
		return nil
	}
	rest := line[indent:]

	if f := opensFence(rest); f != nil {
		fill(out, Syntax)
		return f
	}

	if isRule(rest) {
		fill(out, Syntax|Rule)
		return nil
	}

	if n := headingMarker(rest); n > 0 {
		mark := indent + n
		hashes := hashRun(rest)
		fill(out[:mark], Syntax)
		body := line[mark:]
		// A closing run of #s is syntax too: "## Title ##".
		bodyEnd := closingHashes(body)
		fill(out[mark+bodyEnd:], Syntax)
		inline(body[:bodyEnd], out[mark:mark+bodyEnd], Heading)
		level := withLevel(hashes)
		for i := range out {
			out[i] |= level
		}
		return nil
	}

	// Block quotes, then a list item inside one if there is one.
	base := Plain
	pos := indent
	for pos < len(line) && line[pos] == '>' {
		out[pos] = Syntax
		base |= Quote
		pos++
		if pos < len(line) && line[pos] == ' ' {
			pos++
		}
		pos += leadingSpaces(line[pos:])
	}

	if n, bullet := listMarker(line[pos:]); n > 0 {
		marker := Syntax
		if bullet {
			marker |= Bullet
		}
		out[pos] = marker
		for i := pos + 1; i < pos+n; i++ {
			out[i] = Syntax
		}
		pos += n
		// A task list box: "- [ ] " or "- [x] ".
		if t := taskBox(line[pos:]); t > 0 {
			fill(out[pos:pos+t], Syntax)
			pos += t
		}
	}

	inline(line[pos:], out[pos:], base)
	return nil
}

// inline styles a run of text within a line, every character starting from
// base: code spans, links, emphasis and escapes.
func inline(text []rune, out []Style, base Style) {
	fill(out, base)
	code := codeSpans(text)

	for i := 0; i < len(text); {
		if span, ok := code[i]; ok {
			fill(out[i:i+span.open], base|Syntax)
			fill(out[i+span.open:span.close], base|Code)
			fill(out[span.close:span.end], base|Syntax)
			i = span.end
			continue
		}

		c := text[i]
		switch {
		case c == '\\' && i+1 < len(text) && isASCIIPunct(text[i+1]):
			out[i] = base | Syntax
			i += 2 // the escaped character keeps the plain style

		case c == '[' || (c == '!' && i+1 < len(text) && text[i+1] == '['):
			if n := link(text, i, code, out, base); n > 0 {
				i += n
				continue
			}
			i++

		case c == '*' || c == '_' || c == '~':
			if n := emphasis(text, i, code, out, base); n > 0 {
				i += n
				continue
			}
			// An unmatched run is literal: skip all of it so its second
			// character is not mistaken for an opener of its own.
			i += runLength(text, i)

		default:
			i++
		}
	}
}

// emphasis styles a delimited run starting at text[i], if there is a closer
// for it on the line, and reports how many characters it covered.
func emphasis(text []rune, i int, code map[int]codeSpan, out []Style, base Style) int {
	c := text[i]
	n := runLength(text, i)
	if n > 3 || (c == '~' && n != 2) {
		return 0
	}
	if !canOpen(text, i, n) {
		return 0
	}

	for j := i + n; j < len(text); {
		if span, ok := code[j]; ok {
			j = span.end
			continue
		}
		if text[j] == '\\' {
			j += 2
			continue
		}
		if text[j] != c {
			j++
			continue
		}
		m := runLength(text, j)
		if m == n && canClose(text, j, n) {
			var style Style
			switch {
			case c == '~':
				style = Strike
			case n == 1:
				style = Emph
			case n == 2:
				style = Strong
			default:
				style = Strong | Emph
			}
			fill(out[i:i+n], base|Syntax)
			fill(out[j:j+n], base|Syntax)
			inline(text[i+n:j], out[i+n:j], base|style)
			return j + n - i
		}
		j += m
	}
	return 0
}

// canOpen reports whether the run of n delimiters at i may open emphasis:
// something other than a space must follow it, and an underscore may not sit
// inside a word (snake_case_names are not emphasis).
func canOpen(text []rune, i, n int) bool {
	next := i + n
	if next >= len(text) || unicode.IsSpace(text[next]) {
		return false
	}
	if text[i] == '_' && i > 0 && isWordRune(text[i-1]) {
		return false
	}
	return true
}

// canClose is canOpen's mirror for a closing run at j.
func canClose(text []rune, j, n int) bool {
	if j == 0 || unicode.IsSpace(text[j-1]) {
		return false
	}
	if text[j] == '_' && j+n < len(text) && isWordRune(text[j+n]) {
		return false
	}
	return true
}

// link styles [text](destination) or ![alt](destination) starting at text[i]
// and reports how many characters it covered.
func link(text []rune, i int, code map[int]codeSpan, out []Style, base Style) int {
	open := i
	if text[i] == '!' {
		open++
	}

	// The closing bracket, skipping code spans and nested brackets.
	depth := 0
	close := -1
	for j := open; j < len(text) && close < 0; j++ {
		if span, ok := code[j]; ok {
			j = span.end - 1
			continue
		}
		switch text[j] {
		case '\\':
			j++
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				close = j
			}
		}
	}
	if close < 0 || close+1 >= len(text) || text[close+1] != '(' {
		return 0
	}

	end := -1
	parens := 0
	for j := close + 1; j < len(text); j++ {
		if text[j] == '(' {
			parens++
		} else if text[j] == ')' {
			parens--
			if parens == 0 {
				end = j + 1
				break
			}
		}
	}
	if end < 0 {
		return 0
	}

	fill(out[i:open+1], base|Syntax)
	inline(text[open+1:close], out[open+1:close], base|Link)
	fill(out[close:end], base|Syntax)
	return end - i
}

// codeSpan is one `code span`: the backticks that open it, the code, and the
// backticks that close it, as offsets into the line.
type codeSpan struct {
	open  int // how many backticks open it
	close int // where the closing backticks start
	end   int // just past the closing backticks
}

// codeSpans finds every code span in text, keyed by where it starts. They are
// found first because nothing inside one is Markdown: an asterisk in
// `a * b` is not emphasis.
func codeSpans(text []rune) map[int]codeSpan {
	var spans map[int]codeSpan
	for i := 0; i < len(text); {
		if text[i] == '\\' {
			i += 2
			continue
		}
		if text[i] != '`' {
			i++
			continue
		}
		n := runLength(text, i)
		found := false
		for j := i + n; j < len(text); {
			if text[j] != '`' {
				j++
				continue
			}
			m := runLength(text, j)
			if m == n {
				if spans == nil {
					spans = make(map[int]codeSpan)
				}
				spans[i] = codeSpan{open: n, close: j, end: j + m}
				i = j + m
				found = true
				break
			}
			j += m
		}
		if !found {
			i += n // unmatched backticks are literal
		}
	}
	return spans
}

// headingMarker reports the length of an ATX heading's opening "#… " (the
// hashes and the space after them), or 0 if rest is not a heading.
func headingMarker(rest []rune) int {
	n := hashRun(rest)
	if n == 0 || n > 6 {
		return 0
	}
	if n == len(rest) {
		return n // "#" alone is an empty heading
	}
	if rest[n] != ' ' && rest[n] != '\t' {
		return 0 // "#hashtag" is not a heading
	}
	return n + 1
}

// hashRun is how many #s rest starts with.
func hashRun(rest []rune) int {
	n := 0
	for n < len(rest) && rest[n] == '#' {
		n++
	}
	return n
}

// closingHashes reports where a heading's text ends, before any closing run
// of #s and the spaces around it.
func closingHashes(body []rune) int {
	end := len(body)
	for end > 0 && body[end-1] == ' ' {
		end--
	}
	h := end
	for h > 0 && body[h-1] == '#' {
		h--
	}
	if h == end || (h > 0 && body[h-1] != ' ') {
		// No closing run, or the hashes belong to a word ("C#").
		return len(body)
	}
	for h > 0 && body[h-1] == ' ' {
		h--
	}
	return h
}

// listMarker reports the length of a list item's marker and the space after
// it ("- ", "* ", "+ ", "1. ", "1) "), and whether it is a bullet rather than
// a number.
func listMarker(rest []rune) (int, bool) {
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && rest[1] == ' ' {
		return 2, true
	}
	d := 0
	for d < len(rest) && d < 9 && rest[d] >= '0' && rest[d] <= '9' {
		d++
	}
	if d > 0 && d+1 < len(rest) && (rest[d] == '.' || rest[d] == ')') && rest[d+1] == ' ' {
		return d + 2, false
	}
	return 0, false
}

// taskBox reports the length of a task list's "[ ] " or "[x] ".
func taskBox(rest []rune) int {
	if len(rest) >= 4 && rest[0] == '[' && rest[2] == ']' && rest[3] == ' ' &&
		(rest[1] == ' ' || rest[1] == 'x' || rest[1] == 'X') {
		return 4
	}
	return 0
}

// isRule reports whether rest is a thematic break: three or more of the same
// -, * or _, with nothing else but spaces.
func isRule(rest []rune) bool {
	var c rune
	count := 0
	for _, r := range rest {
		switch {
		case r == ' ' || r == '\t':
		case count == 0 && (r == '-' || r == '*' || r == '_'):
			c, count = r, 1
		case r == c:
			count++
		default:
			return false
		}
	}
	return count >= 3
}

// opensFence reports the fence a line opens (``` or ~~~, three or more), or
// nil if it opens none.
func opensFence(rest []rune) []rune {
	if len(rest) < 3 || (rest[0] != '`' && rest[0] != '~') {
		return nil
	}
	n := runLength(rest, 0)
	if n < 3 {
		return nil
	}
	if rest[0] == '`' && slices.Contains(rest[n:], '`') {
		return nil // a backtick fence's info string cannot hold a backtick
	}
	return rest[:n]
}

// closesFence reports whether rest closes fence: the same character, at least
// as many of them, and nothing after but spaces.
func closesFence(rest []rune, fence []rune) bool {
	n := 0
	for n < len(rest) && rest[n] == fence[0] {
		n++
	}
	if n < len(fence) {
		return false
	}
	for _, r := range rest[n:] {
		if r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

func runLength(text []rune, i int) int {
	n := 1
	for i+n < len(text) && text[i+n] == text[i] {
		n++
	}
	return n
}

func leadingSpaces(line []rune) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

func fill(out []Style, s Style) {
	for i := range out {
		out[i] = s
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func isASCIIPunct(r rune) bool {
	return r < 128 && unicode.IsPunct(r) || r == '`' || r == '~' || r == '^' || r == '|' || r == '<' || r == '>' || r == '=' || r == '+' || r == '$'
}
