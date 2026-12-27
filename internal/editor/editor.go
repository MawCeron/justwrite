// Package editor holds the document: the text, the cursor, the selection and
// the undo history. It knows nothing about terminals or Bubble Tea, so every
// rule in here can be tested by calling a method and reading the result.
package editor

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// noSel marks "no selection" in anchor. The document uses rune indexes
// throughout — never byte indexes — so a cursor never lands mid-character.
const noSel = -1

// unsaved is a saved sequence no edit ever reaches, for a buffer whose content
// is on no disk at all — undoing back to depth zero is not a return to it.
const unsaved = -1

// noGoal marks "no remembered column" in goalCol.
const noGoal = -1

// editOp is one undoable change. insert=true means text was put in at at;
// insert=false means text was taken out from at. Undo applies the opposite.
// seq is when it was created — never reused, even when undo and redo move
// the same op back and forth — so Modified can tell a genuine return to the
// saved state apart from a diverged history that only happens to be the same
// number of steps deep.
type editOp struct {
	insert bool
	at     int
	text   string
	seq    int
}

type Editor struct {
	buf    []rune
	cursor int
	anchor int
	crlf   bool // true if the loaded file used \r\n; Save() restores it

	// goalCol is the column, in terminal cells, consecutive vertical moves try to return to, so
	// passing through a short line does not permanently forget where a
	// longer line above or below it was. noGoal until the first vertical
	// move, and invalidated by anything that is not one.
	goalCol int
	// goalAt and goalLen are where the cursor and how long the buffer were when
	// the last vertical move finished. The goal only holds while both still
	// are: anything that moved the cursor or edited the text since has made it
	// belong to a column that is no longer the one being left.
	goalAt, goalLen int

	Path     string // "" until the document has been saved somewhere
	Modified bool
	Scroll   int

	// loadedModTime is what Save compares the file's mtime against to catch
	// a change from outside justwrite. The zero value means the file did not
	// exist the last time this was recorded.
	loadedModTime time.Time
	// loadedSize and loadedSum are the file's size and SHA-256 at the same
	// moment: an mtime can be kept by touch -r, a sync client, or a
	// filesystem with coarse times while the content changes under it.
	loadedSize int64
	loadedSum  [32]byte

	// offeredSwap is the swap PendingSwap last reported, the one RecoverSwap
	// and SetSwapAside act on. recoveredSwap is a swap whose text was
	// recovered; RemoveSwap clears it along with the live one.
	offeredSwap, recoveredSwap string
	found                      pendingSwap // what ReadDoc found for the document Adopt took in

	// UnnamedSwapDir is where an unnamed document autosaves, having no
	// directory of its own to sit beside. "" turns that autosave off.
	UnnamedSwapDir string
	sessionSwap    string // this editor's file name in UnnamedSwapDir, once chosen

	// LockDir is where documents are locked to the justwrite that has them
	// open; "" turns locking off. See lock.go.
	LockDir  string
	heldLock string // the lock file this editor wrote
	shared   bool   // another running justwrite holds this document's lock

	clipboard string

	// wrapped is VisualLines' last answer, valid for exactly the text in
	// wrappedBuf at wrappedWidth.
	wrapped      []VisualLine
	wrappedBuf   []rune
	wrappedWidth int

	undo  []editOp
	redo  []editOp
	seq   int // next sequence number to hand out to a new edit
	edits int // bumped by every change to buf, undo and redo included; see Edits
	saved int // the seq on top of undo when the document was last loaded or saved

	// A burst of typed characters, or a burst of contiguous backspaces,
	// collapses into a single undo step, so one ctrl+z takes back a word
	// rather than a letter. pendingDelete tells the two kinds of burst apart
	// — they never merge into one op even when adjacent. Committed by
	// anything that breaks it: a space, a newline, a move, a save.
	pendingAt     int
	pendingText   []rune
	pendingDelete bool

	// openWords is the word count at the moment the document was last loaded
	// or reset, so the stats panel can report what changed this session
	// rather than what the whole document holds.
	openWords int
}

func New() *Editor {
	return &Editor{anchor: noSel, pendingAt: noSel, goalCol: noGoal}
}

func (e *Editor) Text() string  { return string(e.buf) }
func (e *Editor) Runes() []rune { return e.buf }
func (e *Editor) Cursor() int   { return e.cursor }
func (e *Editor) Len() int      { return len(e.buf) }

// SetText replaces the document wholesale, as when a file is opened. The
// history belongs to the old document and is dropped with it.
func (e *Editor) SetText(s string) {
	e.buf = []rune(s)
	e.edits++
	e.cursor = len(e.buf)
	e.anchor = noSel
	e.Scroll = 0
	e.crlf = false
	e.goalCol = noGoal
	e.undo = nil
	e.redo = nil
	e.seq = 0
	e.saved = 0
	e.pendingAt = noSel
	e.pendingText = nil
	e.pendingDelete = false
	e.openWords = e.WordCount()
	e.loadedModTime = time.Time{}
}

// NewDocument resets to a blank, unnamed document.
func (e *Editor) NewDocument() {
	e.SetText("")
	e.cursor = 0
	e.Path = ""
	e.Modified = false
	e.offeredSwap, e.recoveredSwap = "", ""
	e.found = pendingSwap{}
	e.ReleaseLock()
	e.shared = false
}

// ─── Selection ───────────────────────────────────────────────────────────────

// Selection returns the ordered range and whether there is one at all.
func (e *Editor) Selection() (start, end int, ok bool) {
	if e.anchor == noSel {
		return 0, 0, false
	}
	if e.anchor <= e.cursor {
		return e.anchor, e.cursor, true
	}
	return e.cursor, e.anchor, true
}

func (e *Editor) ClearSelection() { e.anchor = noSel }

func (e *Editor) startSelection() {
	if e.anchor == noSel {
		e.anchor = e.cursor
	}
}

func (e *Editor) SelectAll() {
	e.CommitPending()
	e.anchor = 0
	e.cursor = len(e.buf)
}

// deleteSelection removes the selected text and returns it, leaving the cursor
// where the selection started.
func (e *Editor) deleteSelection() string {
	start, end, ok := e.Selection()
	if !ok {
		return ""
	}
	text := string(e.buf[start:end])
	e.buf = slices.Delete(e.buf, start, end)
	e.edits++
	e.cursor = start
	e.anchor = noSel
	e.Modified = true
	return text
}

// replaceSelection deletes the selection as its own undo step, so undoing an
// overtype brings the replaced text back.
func (e *Editor) replaceSelection() {
	if _, _, ok := e.Selection(); !ok {
		return
	}
	e.CommitPending()
	if deleted := e.deleteSelection(); deleted != "" {
		e.push(editOp{at: e.cursor, text: deleted})
	}
}

// ─── Clipboard ───────────────────────────────────────────────────────────────

// Copy returns the selected text, also keeping it for a later Paste. The
// caller is responsible for handing it to the system clipboard.
func (e *Editor) Copy() string {
	start, end, ok := e.Selection()
	if !ok {
		return ""
	}
	e.clipboard = string(e.buf[start:end])
	return e.clipboard
}

func (e *Editor) Cut() string {
	e.CommitPending()
	start, end, ok := e.Selection()
	if !ok {
		return ""
	}
	text := string(e.buf[start:end])
	e.clipboard = text
	e.push(editOp{at: start, text: text})
	e.buf = slices.Delete(e.buf, start, end)
	e.edits++
	e.cursor = start
	e.anchor = noSel
	e.Modified = true
	return text
}

// printable drops control characters other than newline and tab. They reach
// the terminal unchanged when the page is drawn, so a pasted escape sequence
// would run there instead of reading as text.
func printable(r rune) rune {
	if unicode.IsControl(r) && r != '\n' && r != '\t' {
		return -1
	}
	return r
}

// Paste inserts external text when there is any — a bracketed paste from the
// terminal — and otherwise falls back to what was last copied inside justwrite.
func (e *Editor) Paste(external string) {
	e.CommitPending()
	text := external
	if text == "" {
		text = e.clipboard
	}
	if text == "" {
		return
	}
	e.replaceSelection()
	text, _ = normalizeLineEndings(text) // a paste's CRLF is not the file's
	text = strings.Map(printable, text)
	e.insertAsOneOp(text)
}

// ─── Undo / redo ─────────────────────────────────────────────────────────────

// push adds a newly-made edit to the undo stack, tagged with a fresh
// sequence number, and retires whatever redo history came before it — a
// fresh edit is a new branch, not a continuation of one that was undone.
func (e *Editor) push(op editOp) {
	e.seq++
	op.seq = e.seq
	e.undo = append(e.undo, op)
	e.redo = nil
}

// Edits counts the changes made to the text: two equal readings mean nothing
// was typed, deleted, pasted, undone or redone in between. Unlike the undo
// history it moves on every keystroke of a burst still being typed.
func (e *Editor) Edits() int { return e.edits }

// currentSeq identifies the document's current state: the seq on top of the
// undo stack, or 0 — the same number a document starts at — once there is
// nothing left to undo.
func (e *Editor) currentSeq() int {
	if len(e.undo) == 0 {
		return 0
	}
	return e.undo[len(e.undo)-1].seq
}

// CommitPending flushes the current burst — typed or backspaced — into the
// undo stack. It must be called before anything that breaks the burst, or
// the burst would keep growing across unrelated edits.
func (e *Editor) CommitPending() {
	if e.pendingAt == noSel {
		return
	}
	if len(e.pendingText) > 0 {
		e.push(editOp{insert: !e.pendingDelete, at: e.pendingAt, text: string(e.pendingText)})
	}
	e.pendingAt = noSel
	e.pendingText = nil
	e.pendingDelete = false
}

func (e *Editor) Undo() {
	e.CommitPending()
	if len(e.undo) == 0 {
		return
	}
	op := e.undo[len(e.undo)-1]
	e.undo = e.undo[:len(e.undo)-1]
	e.apply(op, true)
	e.redo = append(e.redo, op)
}

func (e *Editor) Redo() {
	e.CommitPending()
	if len(e.redo) == 0 {
		return
	}
	op := e.redo[len(e.redo)-1]
	e.redo = e.redo[:len(e.redo)-1]
	e.undo = append(e.undo, op)
	e.apply(op, false)
}

// apply runs op, or its opposite when reverse is set. Undo and redo only ever
// move an existing op between the two stacks, so e.undo already reflects the
// resulting position by the time this runs — comparing it against saved is
// what tells a genuine return to the saved state apart from an edit that
// merely landed on the same undo depth.
func (e *Editor) apply(op editOp, reverse bool) {
	rs := []rune(op.text)
	if op.insert == reverse {
		// Take the text back out.
		end := min(op.at+len(rs), len(e.buf))
		e.buf = slices.Delete(e.buf, min(op.at, end), end)
		e.edits++
		e.cursor = op.at
	} else {
		e.buf = slices.Insert(e.buf, min(op.at, len(e.buf)), rs...)
		e.edits++
		e.cursor = op.at + len(rs)
	}
	e.anchor = noSel
	e.Modified = e.currentSeq() != e.saved
}

// ─── Editing ─────────────────────────────────────────────────────────────────

func (e *Editor) InsertRune(r rune) {
	e.replaceSelection()

	// A newline is always its own undo step, and a space closes the word
	// before it, so undo walks back word by word instead of letter by letter.
	if r == '\n' {
		e.CommitPending()
		e.insertAsOneOp("\n")
		return
	}
	if r == ' ' {
		e.CommitPending()
	}

	at := e.cursor
	e.buf = slices.Insert(e.buf, at, r)
	e.edits++
	e.cursor++
	e.Modified = true
	e.redo = nil

	if !e.pendingDelete && e.pendingAt != noSel && e.pendingAt+len(e.pendingText) == at {
		e.pendingText = append(e.pendingText, r)
		return
	}
	e.CommitPending()
	e.pendingAt, e.pendingText, e.pendingDelete = at, []rune{r}, false
}

// InsertString inserts text as a single undo step — a tab, or a paste.
func (e *Editor) InsertString(s string) {
	e.CommitPending()
	e.replaceSelection()
	e.insertAsOneOp(s)
}

func (e *Editor) insertAsOneOp(s string) {
	rs := []rune(s)
	if len(rs) == 0 {
		return
	}
	at := e.cursor
	e.buf = slices.Insert(e.buf, at, rs...)
	e.edits++
	e.cursor += len(rs)
	e.Modified = true
	e.push(editOp{insert: true, at: at, text: s})
}

// Backspace collapses a run of contiguous backspaces into one undo step, the
// same as typing does — deleting five characters after typing "hola mundo"
// used to take seven undos to reach an empty document instead of two.
func (e *Editor) Backspace() {
	if _, _, ok := e.Selection(); ok {
		e.replaceSelection()
		return
	}
	if e.cursor == 0 {
		return
	}
	end := e.cursor
	start, _ := e.cluster(end - 1)
	gone := slices.Clone(e.buf[start:end])
	e.buf = slices.Delete(e.buf, start, end)
	e.edits++
	e.cursor = start
	e.Modified = true
	e.redo = nil

	if e.pendingDelete && e.pendingAt == end {
		e.pendingText = append(gone, e.pendingText...)
		e.pendingAt = start
		return
	}
	e.CommitPending()
	e.pendingAt, e.pendingText, e.pendingDelete = start, gone, true
}

func (e *Editor) DeleteForward() {
	e.CommitPending()
	if _, _, ok := e.Selection(); ok {
		e.replaceSelection()
		return
	}
	if e.cursor >= len(e.buf) {
		return
	}
	_, end := e.cluster(e.cursor)
	text := string(e.buf[e.cursor:end])
	e.buf = slices.Delete(e.buf, e.cursor, end)
	e.edits++
	e.Modified = true
	e.push(editOp{at: e.cursor, text: text})
}

// ─── Navigation ──────────────────────────────────────────────────────────────

// beforeMove ends the typing burst and either extends or drops the
// selection. A non-vertical move also drops the remembered goal column, so
// the next up/down/page starts fresh from wherever the cursor actually is
// instead of somewhere a move before it was heading.
func (e *Editor) beforeMove(extend, vertical bool) {
	e.CommitPending()
	if !vertical {
		e.goalCol = noGoal
	}
	if extend {
		e.startSelection()
	} else {
		e.ClearSelection()
	}
}

// verticalCol is the column a vertical move should land on: the remembered
// goal from an earlier vertical move in the same run, or the cursor's
// current column in cells when this is the first of the run — which becomes the goal
// for whatever comes after it.
//
// Anything else that moves the cursor or edits the buffer ends the run too,
// whether or not it remembers to say so: see goalAt.
func (e *Editor) verticalCol(cur int, vlines []VisualLine) int {
	if e.goalCol == noGoal || e.cursor != e.goalAt || len(e.buf) != e.goalLen {
		e.goalCol = 0
		for _, w := range RowWidths(e.buf[vlines[cur].Start:e.cursor]) {
			e.goalCol += w
		}
	}
	return e.goalCol
}

// landVertically puts the cursor at pos, the end of a vertical move, and notes
// where, so the next one can tell it is still part of the same run.
func (e *Editor) landVertically(pos int) {
	e.cursor = pos
	e.goalAt, e.goalLen = pos, len(e.buf)
}

func (e *Editor) MoveLeft(extend bool) {
	e.beforeMove(extend, false)
	if e.cursor > 0 {
		e.cursor, _ = e.cluster(e.cursor - 1)
	}
}

func (e *Editor) MoveRight(extend bool) {
	e.beforeMove(extend, false)
	if e.cursor < len(e.buf) {
		_, e.cursor = e.cluster(e.cursor)
	}
}

func (e *Editor) MoveUp(vlines []VisualLine, extend bool) {
	e.beforeMove(extend, true)
	cur := e.CursorVisualLine(vlines)
	if cur == 0 || len(vlines) == 0 {
		return
	}
	e.landVertically(e.columnIn(vlines[cur-1], e.verticalCol(cur, vlines)))
}

func (e *Editor) MoveDown(vlines []VisualLine, extend bool) {
	e.beforeMove(extend, true)
	cur := e.CursorVisualLine(vlines)
	if cur+1 >= len(vlines) {
		return
	}
	e.landVertically(e.columnIn(vlines[cur+1], e.verticalCol(cur, vlines)))
}

func (e *Editor) Home(vlines []VisualLine, extend bool) {
	e.beforeMove(extend, false)
	if len(vlines) == 0 {
		return
	}
	e.cursor = vlines[e.CursorVisualLine(vlines)].Start
}

func (e *Editor) End(vlines []VisualLine, extend bool) {
	e.beforeMove(extend, false)
	if len(vlines) == 0 {
		return
	}
	e.cursor = vlines[e.CursorVisualLine(vlines)].End
}

// DocumentHome moves to the very start of the document — ctrl+home. Home only
// reaches the start of the current visual line.
func (e *Editor) DocumentHome(extend bool) {
	e.beforeMove(extend, false)
	e.cursor = 0
}

// DocumentEnd moves to the very end of the document — ctrl+end.
func (e *Editor) DocumentEnd(extend bool) {
	e.beforeMove(extend, false)
	e.cursor = len(e.buf)
}

func (e *Editor) PageUp(vlines []VisualLine, page int, extend bool) {
	e.beforeMove(extend, true)
	if len(vlines) == 0 {
		return
	}
	cur := e.CursorVisualLine(vlines)
	col := e.verticalCol(cur, vlines)
	e.landVertically(e.columnIn(vlines[max(cur-page, 0)], col))
}

func (e *Editor) PageDown(vlines []VisualLine, page int, extend bool) {
	e.beforeMove(extend, true)
	if len(vlines) == 0 {
		return
	}
	cur := e.CursorVisualLine(vlines)
	col := e.verticalCol(cur, vlines)
	e.landVertically(e.columnIn(vlines[min(cur+page, len(vlines)-1)], col))
}

// columnIn is the position on vl nearest the wanted cell column without going
// past it: the column itself when the row reaches it, the end of a shorter
// row otherwise. A wide character or a tab straddling the column is left
// before, and a cluster is never entered.
func (e *Editor) columnIn(vl VisualLine, col int) int {
	widths := RowWidths(e.buf[vl.Start:vl.End])
	pos, cells := vl.Start, 0
	for pos < vl.End {
		next := pos + 1
		for next < vl.End && widths[next-vl.Start] == 0 {
			next++
		}
		if cells += widths[pos-vl.Start]; cells > col {
			break
		}
		pos = next
	}
	return pos
}

// cluster is the grapheme cluster holding the rune at i, as the rune indexes
// [start, end) it spans. A cluster never crosses a newline, so only the line
// is segmented.
func (e *Editor) cluster(i int) (start, end int) {
	ls, le := i, i
	for ls > 0 && e.buf[ls-1] != '\n' {
		ls--
	}
	for le < len(e.buf) && e.buf[le] != '\n' {
		le++
	}
	if le == i { // the newline itself
		return i, i + 1
	}
	rest := string(e.buf[ls:le])
	for pos := ls; rest != ""; {
		var c string
		c, rest, _, _ = uniseg.FirstGraphemeClusterInString(rest, -1)
		next := pos + utf8.RuneCountInString(c)
		if i < next {
			return pos, next
		}
		pos = next
	}
	return i, i + 1
}

// snap moves pos back to the start of the cluster it falls inside, for the
// word movements, whose whitespace test knows nothing of clusters.
func (e *Editor) snap(pos int) int {
	if pos <= 0 || pos >= len(e.buf) {
		return pos
	}
	start, _ := e.cluster(pos)
	return start
}

// wordBoundaryLeft is where a word starts, scanning left from pos: past any
// whitespace immediately before it, then past the word itself.
func (e *Editor) wordBoundaryLeft(pos int) int {
	for pos > 0 && unicode.IsSpace(e.buf[pos-1]) {
		pos--
	}
	for pos > 0 && !unicode.IsSpace(e.buf[pos-1]) {
		pos--
	}
	return e.snap(pos)
}

func (e *Editor) WordLeft(extend bool) {
	e.beforeMove(extend, false)
	e.cursor = e.wordBoundaryLeft(e.cursor)
}

func (e *Editor) WordRight(extend bool) {
	e.beforeMove(extend, false)
	pos := e.cursor
	for pos < len(e.buf) && unicode.IsSpace(e.buf[pos]) {
		pos++
	}
	for pos < len(e.buf) && !unicode.IsSpace(e.buf[pos]) {
		pos++
	}
	e.cursor = e.snap(pos)
}

// DeleteWordLeft removes the word before the cursor as a single undo step —
// ctrl+w, the readline binding for the same thing. ctrl+backspace was meant
// to be the other way in, but without the Kitty keyboard protocol a terminal
// sends the identical byte for it and for a plain backspace, so there is
// nothing to bind it to. A live selection is deleted instead of consulting
// the word boundary, matching Backspace and DeleteForward.
func (e *Editor) DeleteWordLeft() {
	e.CommitPending()
	if _, _, ok := e.Selection(); ok {
		e.replaceSelection()
		return
	}
	start := e.wordBoundaryLeft(e.cursor)
	if start == e.cursor {
		return
	}
	text := string(e.buf[start:e.cursor])
	e.buf = slices.Delete(e.buf, start, e.cursor)
	e.edits++
	e.cursor = start
	e.Modified = true
	e.push(editOp{at: start, text: text})
}

// ─── Find ────────────────────────────────────────────────────────────────────

// Find selects the next case-insensitive occurrence of query — the previous
// one, when backward is set — wrapping around the document when the search
// runs off one end. Reports whether anything matched; the cursor and
// selection are left alone when nothing does.
//
// A match already selected from an earlier Find is excluded from the same
// search: forward looks from the cursor, which a match leaves at its own
// end, and backward looks from the anchor, which sits at its own start —
// so repeating the search steps to the next one instead of finding itself.
func (e *Editor) Find(query string, backward bool) bool {
	needle := []rune(strings.ToLower(query))
	if len(needle) == 0 {
		return false
	}
	e.CommitPending()
	e.goalCol = noGoal

	hay := []rune(strings.ToLower(string(e.buf)))
	from := e.cursor
	if backward {
		if _, _, ok := e.Selection(); ok {
			from = e.anchor
		}
	}

	pos, found := 0, false
	if backward {
		if pos, found = lastRuneIndex(hay, needle, from); !found {
			pos, found = lastRuneIndex(hay, needle, len(hay))
		}
	} else {
		if pos, found = firstRuneIndex(hay, needle, from); !found {
			pos, found = firstRuneIndex(hay, needle, 0)
		}
	}
	if !found {
		return false
	}
	e.anchor = pos
	e.cursor = pos + len(needle)
	return true
}

// SetCursor moves the cursor to pos directly, clamped to the buffer and
// clearing any selection — putting the cursor back where ctrl+f found it
// when the search is cancelled, not wherever the last match left it.
func (e *Editor) SetCursor(pos int) {
	e.cursor = max(0, min(pos, len(e.buf)))
	e.anchor = noSel
	e.goalCol = noGoal
}

// firstRuneIndex is the index of the first occurrence of needle in hay at or
// after from, or false. A document is small enough that this being a linear
// scan rather than a real string-search algorithm is not worth the code.
func firstRuneIndex(hay, needle []rune, from int) (int, bool) {
	for i := max(from, 0); i+len(needle) <= len(hay); i++ {
		if slices.Equal(hay[i:i+len(needle)], needle) {
			return i, true
		}
	}
	return 0, false
}

// lastRuneIndex is the index of the last occurrence of needle in hay ending
// at or before from, or false.
func lastRuneIndex(hay, needle []rune, from int) (int, bool) {
	for i := min(from, len(hay)) - len(needle); i >= 0; i-- {
		if slices.Equal(hay[i:i+len(needle)], needle) {
			return i, true
		}
	}
	return 0, false
}

// ─── Stats ───────────────────────────────────────────────────────────────────

// WordCount keeps whitespace-delimited fields intact unless they contain
// CJK text. Count each CJK character and each non-CJK run with a
// letter or number. Attached punctuation adds nothing.
func (e *Editor) WordCount() int {
	words, start := 0, 0
	for i, r := range e.buf {
		if unicode.IsSpace(r) {
			words += fieldWords(e.buf[start:i])
			start = i + 1
		}
	}
	return words + fieldWords(e.buf[start:])
}

func fieldWords(field []rune) int {
	if len(field) == 0 {
		return 0
	}
	n, inWord := 0, false
	for i := 0; i < len(field); i++ {
		r := field[i]
		switch {
		case isHanOrKana(r):
			n++
			inWord = false
		case r >= 0x1100 && unicode.Is(unicode.Hangul, r) && !unicode.IsMark(r):
			start := i
			for i+1 < len(field) && unicode.Is(unicode.Hangul, field[i+1]) {
				i++
			}
			n += hangulWords(field[start : i+1])
			inWord = false
		case r == '\uff9e' || r == '\uff9f': // Half-width kana voicing marks.
			continue
		case !inWord && (unicode.IsLetter(r) || unicode.IsNumber(r)):
			n++
			inWord = true
		}
	}
	return max(n, 1) // A field of just punctuation still counts.
}

func isHanOrKana(r rune) bool {
	// Fast paths for Latin text and the common Han and kana blocks.
	switch {
	case r < 0x2e80:
		return false
	case 0x4e00 <= r && r <= 0x9fff, 'ぁ' <= r && r <= 'ゖ', 'ァ' <= r && r <= 'ヺ':
		return true
	}
	// Both widths of the kana long vowel mark have the Common script.
	return r == 'ー' || r == 'ｰ' ||
		(unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) && !unicode.IsMark(r) && !unicode.IsPunct(r))
}

func hangulWords(run []rune) int {
	for _, r := range run {
		if r < '가' || r > '힣' {
			// Several jamo can form a single syllable.
			return uniseg.GraphemeClusterCount(string(run))
		}
	}
	return len(run)
}

// SessionWords is how many words have been added since the document was
// opened — negative if the session was mostly deleting rather than writing.
func (e *Editor) SessionWords() int { return e.WordCount() - e.openWords }

func (e *Editor) CharCount() int {
	n := 0
	for _, r := range e.buf {
		if r != '\n' {
			n++
		}
	}
	return n
}

func (e *Editor) PageCount(textHeight, textWidth int) int {
	if textHeight <= 0 || textWidth <= 0 {
		return 1
	}
	total := max(len(e.VisualLines(textWidth)), 1)
	return (total + textHeight - 1) / textHeight
}

// ReadingTime reports minutes at 200 wpm, and whether it rounds to under one.
func (e *Editor) ReadingTime() (minutes int, underOne bool) {
	words := e.WordCount()
	if words == 0 {
		return 0, true
	}
	return (words + 199) / 200, false
}
