package ui

import (
	"slices"
	"strings"

	"github.com/MawCeron/justwrite/internal/editor"
	"github.com/MawCeron/justwrite/internal/markdown"
	"github.com/charmbracelet/x/ansi"
)

const (
	// The page never grows past this many columns however wide the terminal
	// is: long lines of prose are hard to track back to the next line.
	measure = 82

	topMargin = 3
	bottomGap = 1

	minWidth  = 30
	minHeight = 10
)

func (a App) textWidth() int  { return max(min(measure, a.w-8), 1) }
func (a App) textHeight() int { return max(a.h-topMargin-bottomGap-1, 1) }

func (a App) View() string {
	if a.w < minWidth || a.h < minHeight {
		return textStyle.Render("terminal too small")
	}

	rows := make([]string, 0, a.h)
	for range topMargin {
		rows = append(rows, blankRow(a.w))
	}
	rows = append(rows, a.page()...)
	for range bottomGap {
		rows = append(rows, blankRow(a.w))
	}
	rows = append(rows, a.statusBar())

	if panel := a.panel(); panel != "" {
		rows = overlay(rows, panel, a.w)
	}
	return strings.Join(rows, "\n")
}

// page renders the visible rows of the document, centred.
func (a App) page() []string {
	width, height := a.textWidth(), a.textHeight()
	vlines := a.ed.VisualLines(width)

	cursorRow := a.ed.CursorVisualLine(vlines)
	leftPad := max((a.w-width)/2, 0)

	md := a.mdStyles()
	curLine := a.cursorLogicalLine()

	rows := make([]string, 0, height)
	for i := a.ed.Scroll; i < a.ed.Scroll+height; i++ {
		if i < 0 || i >= len(vlines) {
			rows = append(rows, blankRow(a.w))
			continue
		}
		rows = append(rows, padLine(a.renderLine(vlines[i], i == cursorRow, md, curLine), leftPad, a.w))
	}
	return rows
}

// cursorLogicalLine is the span of the line, between newlines, that the
// cursor is on — wrapped across however many rows it takes.
func (a App) cursorLogicalLine() editor.VisualLine {
	buf, cur := a.ed.Runes(), a.ed.Cursor()
	start, end := cur, cur
	for start > 0 && buf[start-1] != '\n' {
		start--
	}
	for end < len(buf) && buf[end] != '\n' {
		end++
	}
	return editor.VisualLine{Start: start, End: end}
}

// blankRow is one full-width row of nothing: the page background where a
// theme paints one, or an untouched terminal cell where it does not — which
// is how every theme behaved before any of them had a page background to
// paint.
func blankRow(width int) string {
	if !hasPageBg {
		return ""
	}
	return pageFillStyle.Render(strings.Repeat(" ", width))
}

// padLine centres line within width, painting the margins and whatever lies
// beyond a short line with the page background where a theme sets one.
func padLine(line string, leftPad, width int) string {
	if !hasPageBg {
		return strings.Repeat(" ", leftPad) + line
	}
	left := pageFillStyle.Render(strings.Repeat(" ", leftPad))
	right := pageFillStyle.Render(strings.Repeat(" ", max(width-leftPad-ansi.StringWidth(line), 0)))
	return left + line + right
}

// renderLine draws one row, painting the selection and the block cursor into
// it. Runs of identical styling are rendered together, so a full page costs a
// handful of styled writes rather than one per character.
//
// The cursor is only drawn on the row the cursor actually belongs to: where a
// line wraps, one position is both the end of a row and the start of the next,
// and drawing it on both puts two cursors on screen.
//
// md, when not nil, is the Markdown style of every rune of the document. A
// list marker is drawn as a bullet except on the line the cursor is on
// (curLine), where it shows as the character it really is.
func (a App) renderLine(vl editor.VisualLine, isCursorRow bool, md []markdown.Style, curLine editor.VisualLine) string {
	buf := a.ed.Runes()
	selStart, selEnd, hasSel := a.ed.Selection()
	cursor := -1
	if isCursorRow {
		cursor = a.ed.Cursor()
	}

	const (
		plain = iota
		selected
		atCursor
	)
	// The cursor and the selection paint over Markdown styling: they mark
	// where you are and what you have, and that matters more than how the
	// text under them is set.
	styleFor := func(class int, mds markdown.Style) func(...string) string {
		switch class {
		case atCursor:
			if !a.cursorBlink {
				return mdStyle(mds).Render
			}
			return cursorStyle.Render
		case selected:
			return selectStyle.Render
		default:
			if mds == markdown.Plain {
				return textStyle.Render
			}
			return mdStyle(mds).Render
		}
	}

	var out strings.Builder
	var run strings.Builder
	runClass := plain
	runMd := markdown.Plain

	flush := func() {
		if run.Len() > 0 {
			out.WriteString(styleFor(runClass, runMd)(run.String()))
			run.Reset()
		}
	}

	widths := editor.RowWidths(buf[vl.Start:vl.End])
	for i := vl.Start; i <= vl.End; i++ {
		text := " "
		switch {
		case i < vl.End:
			text = string(buf[i])
			if buf[i] == '\t' {
				text = strings.Repeat(" ", widths[i-vl.Start])
			}
		case i != cursor:
			// Past the end of the row, with no cursor to park here.
			flush()
			return out.String()
		}

		class := plain
		switch {
		case i == cursor:
			class = atCursor
		case hasSel && i >= selStart && i < selEnd:
			class = selected
		}

		mds := markdown.Plain
		if md != nil && i < vl.End {
			mds = md[i]
			if mds&markdown.Bullet != 0 && (i < curLine.Start || i > curLine.End) {
				text = bulletGlyph
			}
		}

		if class != runClass || mds != runMd {
			flush()
			runClass, runMd = class, mds
		}
		run.WriteString(text)
	}
	flush()
	return out.String()
}

// overlay composites a panel over the middle of the screen, leaving whatever
// is beside it visible — that is what makes it read as a panel floating over
// the page rather than a screen of its own.
func overlay(rows []string, panel string, width int) []string {
	lines := strings.Split(panel, "\n")
	panelWidth := 0
	for _, l := range lines {
		panelWidth = max(panelWidth, ansi.StringWidth(l))
	}

	x := max((width-panelWidth)/2, 0)
	y := max((len(rows)-len(lines))/2, 0)

	out := slices.Clone(rows)
	for i, l := range lines {
		row := y + i
		if row < 0 || row >= len(out) {
			continue
		}
		out[row] = spliceInto(out[row], l, x)
	}
	return out
}

// spliceInto puts fg into bg starting at column x, keeping bg on both sides.
func spliceInto(bg, fg string, x int) string {
	left := ansi.Truncate(bg, x, "")
	if gap := x - ansi.StringWidth(left); gap > 0 {
		left += strings.Repeat(" ", gap)
	}
	right := ansi.TruncateLeft(bg, x+ansi.StringWidth(fg), "")
	return left + fg + right
}
