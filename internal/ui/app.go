package ui

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/MawCeron/justwrite/internal/editor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"
)

type Mode int

const (
	ModeWrite Mode = iota
	ModeOpen
	ModeSaveAs
	ModeStats
	ModeHelp
	ModeAbout
	ModeConfirm
	ModeConflict // the file changed on disk since it was opened; ctrl+s stopped
	ModeFind
)

// confirmation is a question whose yes answer throws something away. no is
// optional — most confirmations just cancel back to ModeWrite on a decline,
// but recovering a swap has its own cleanup to do when the answer is no.
// discard, when set, is a third answer on d, and makes the panel name the
// three as recover, later and discard.
type confirmation struct {
	message string
	yes     func(*App) tea.Cmd
	no      func(*App) tea.Cmd
	discard func(*App) tea.Cmd
}

// recoveryConfirm builds the "recover autosaved changes?" prompt for a
// document whose swap turned out to be newer than what was just loaded —
// the same y/n panel any other confirmation uses, not a mode of its own.
//
// pending is where the swap comes from: ed.PendingSwap searches the disk,
// ed.OfferFound answers from what ReadDoc already found.
func recoveryConfirm(ed *editor.Editor, pending func() (string, bool)) (confirmation, bool) {
	content, ok := pending()
	if !ok {
		return confirmation{}, false
	}
	c := confirmation{
		message: "recover autosaved changes?",
		yes: func(a *App) tea.Cmd {
			a.ed.RecoverSwap(content)
			return nil
		},
		no: func(a *App) tea.Cmd {
			a.ed.SetSwapAside() // not now: offered again next time
			return nil
		},
		discard: func(a *App) tea.Cmd {
			a.ed.DiscardSwap() // the only answer that deletes it
			return nil
		},
	}
	if ed.Path == "" {
		// From a session that ended before the document had a name: recover
		// it and ask for one straight away.
		c.message = "recover an unsaved, unnamed document?"
		c.yes = func(a *App) tea.Cmd {
			a.ed.RecoverSwap(content)
			return a.saveAsDialog()
		}
	}
	return c, true
}

// clearStatus retires a transient message, identified by the sequence number it
// was posted with so a stale timer cannot wipe a newer message.
type clearStatus int

var statusLinger = 2 * time.Second // a var so tests never wait one out

// blinkCursor toggles the page's own cursor, identified by the sequence
// number its cycle started with so an old cycle a keystroke has since reset
// cannot keep ticking alongside the new one.
type blinkCursor int

// cursorBlinkSpeed is a var, not a const, so tests can shrink it to nothing
// rather than pay for a real blink cycle every time a helper inspects a
// batched command.
var cursorBlinkSpeed = 530 * time.Millisecond

// autosaveTick asks the current document to write its swap file, if it has
// unsaved changes. Unlike blinkCursor and clearStatus it carries no sequence
// number: there is nothing to restart on a keystroke, so a plain recurring
// tick for the App's whole lifetime is all this needs.
type autosaveTick struct{}

// autosaveInterval is a var for the same reason cursorBlinkSpeed is: so
// tests never actually wait one out.
var autosaveInterval = time.Second

// autosaveIdle and autosaveMax are counted in autosave ticks. The swap is
// written once typing has paused for autosaveIdle, or after autosaveMax when
// it never pauses, and never when the text has not changed since the last
// write: a whole-document write with fsync is too heavy to repeat every few
// seconds on an SD card.
const (
	autosaveIdle = 2
	autosaveMax  = 30
)

type App struct {
	ed   *editor.Editor
	mode Mode
	w, h int

	status    string
	statusErr bool
	statusSeq int

	confirm confirmation

	exp    explorer
	name   textinput.Model
	onName bool // save-as: the filename field has the focus, not the listing

	helpScroll int // how many shortcut cards have scrolled off the top

	cfg         config
	goalInput   textinput.Model
	editingGoal goalField // stats: which goal field has the focus, if any

	st state // where the cursor was left in every document justwrite has seen

	findInput   textinput.Model
	onFindQuery bool // find: typing a query, rather than stepping through matches
	findOrigin  int  // cursor position from before the search, restored on esc

	cursorBlink bool // whether the page's own cursor is in its visible phase
	blinkSeq    int

	title string // last title handed to the terminal

	warnedShared string // the Shared document the bar last warned about
	opening      string // the path openFile is reading, until adopt takes it in
	saving       int    // the token of the save running, 0 for none; see startSave
	saveToken    int    // the last token handed out

	// Autosave bookkeeping, in ticks; see autosave.
	tickEdits, swapEdits      int // ed.Edits() at the last tick, and at the last swap written
	idleTicks, ticksSinceSwap int
}

func NewApp(path string) (App, error) {
	ed := editor.New()
	if dir, err := appFile("unnamed"); err == nil {
		ed.UnnamedSwapDir = dir
	}
	if dir, err := appFile("locks"); err == nil {
		ed.LockDir = dir
	}
	st := loadState()
	mode := ModeWrite
	var conf confirmation
	if path != "" {
		if err := ed.Load(path); err != nil {
			return App{}, err
		}
		if cur, ok := st.cursorFor(path); ok {
			ed.SetCursor(cur)
		}
		if c, ok := recoveryConfirm(ed, ed.PendingSwap); ok {
			conf = c
			mode = ModeConfirm
		}
	} else if c, ok := recoveryConfirm(ed, ed.PendingSwap); ok { // an unnamed one, from a crash
		conf = c
		mode = ModeConfirm
	}

	cfg := loadConfig()
	applyTheme(cfg.Theme)

	name := textinput.New()
	name.Prompt = ""
	name.Placeholder = "filename.md"
	name.TextStyle = overlayStyle
	name.PlaceholderStyle = overlayDimStyle
	name.Cursor.Style = fieldCursorStyle

	goalInput := textinput.New()
	goalInput.Prompt = ""
	goalInput.Placeholder = "500"
	goalInput.CharLimit = 6
	goalInput.TextStyle = overlayStyle
	goalInput.PlaceholderStyle = overlayDimStyle
	goalInput.Cursor.Style = fieldCursorStyle

	findInput := textinput.New()
	findInput.Prompt = ""
	findInput.Placeholder = "search"
	findInput.TextStyle = overlayStyle
	findInput.PlaceholderStyle = overlayDimStyle
	findInput.Cursor.Style = fieldCursorStyle

	// A sane size until the terminal reports its own.
	return App{
		ed: ed, name: name, goalInput: goalInput, findInput: findInput, cfg: cfg, st: st,
		w: 80, h: 24,
		mode: mode, confirm: conf,
		cursorBlink: true, // visible from the first frame, not mid-blink
	}, nil
}

func (a App) Init() tea.Cmd {
	return tea.Batch(
		tea.Tick(cursorBlinkSpeed, func(time.Time) tea.Msg { return blinkCursor(0) }),
		tea.Tick(autosaveInterval, func(time.Time) tea.Msg { return autosaveTick{} }),
	)
}

// Update dispatches the message and then, if the document's identity changed,
// tells the terminal about it — rather than repainting the title every frame.
func (a App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := a.update(msg)
	next.followCursor()
	// However the document came to be open, say once that another justwrite
	// has it too: this one keeps no autosave of it meanwhile.
	if next.ed.Shared() && next.warnedShared != next.ed.Path {
		next.warnedShared = next.ed.Path
		next.failed(errors.New("also open in another justwrite: no autosave here"))
	}
	if t := next.windowTitle(); t != next.title {
		next.title = t
		cmd = tea.Batch(cmd, tea.SetWindowTitle(t))
	}
	return next, cmd
}

// followCursor scrolls the page to keep the cursor in view. It runs once per
// Update, where the window size and whatever moved the cursor are both known,
// so rendering only reads the scroll offset and never writes it.
func (a App) followCursor() {
	if a.w < minWidth || a.h < minHeight {
		return
	}
	a.ed.AdjustScroll(a.ed.VisualLines(a.textWidth()), a.textHeight())
}

func (a App) update(msg tea.Msg) (App, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = msg.Width, msg.Height

	case clearStatus:
		// Errors stay put until something goes right; a save that failed is
		// not something to notice or miss within two seconds.
		if int(msg) == a.statusSeq && !a.statusErr {
			a.status = ""
		}

	case blinkCursor:
		if int(msg) == a.blinkSeq {
			a.cursorBlink = !a.cursorBlink
			return a, tea.Tick(cursorBlinkSpeed, func(time.Time) tea.Msg { return msg })
		}

	case listed:
		return a, a.exp.list(msg)

	case opened:
		return a, a.adopt(msg)

	case saved:
		return a, a.finishSave(msg)

	case recentListed:
		if a.exp.recent && a.exp.loading { // not left for a directory meanwhile
			a.exp.refreshRecent(msg)
		}

	case sniffed:
		a.exp.markBinary(msg)

	case autosaveTick:
		cmd := a.autosave()
		return a, tea.Batch(cmd, tea.Tick(autosaveInterval, func(time.Time) tea.Msg { return msg }))

	case tea.KeyMsg:
		if a.mode == ModeWrite {
			next, cmd := a.keyWrite(msg)
			return next, tea.Batch(cmd, next.resetBlink())
		}
		switch a.mode {
		case ModeOpen:
			return a.keyOpen(msg)
		case ModeSaveAs:
			return a.keySaveAs(msg)
		case ModeConfirm:
			return a.keyConfirm(msg)
		case ModeHelp:
			return a.keyHelp(msg)
		case ModeStats:
			return a.keyStats(msg)
		case ModeAbout:
			return a.keyClosePanel(msg)
		case ModeConflict:
			return a.keyConflict(msg)
		case ModeFind:
			return a.keyFind(msg)
		}

	default:
		// Anything else still has to reach whichever text field is
		// currently focused — a paste event delivered outside a key
		// message, say — or that field stops responding to it.
		var cmd tea.Cmd
		switch {
		case a.mode == ModeSaveAs && a.onName:
			a.name, cmd = a.name.Update(msg)
		case a.mode == ModeStats && a.editingGoal != noGoalField:
			a.goalInput, cmd = a.goalInput.Update(msg)
		case a.mode == ModeFind && a.onFindQuery:
			a.findInput, cmd = a.findInput.Update(msg)
		}
		return a, cmd
	}
	return a, nil
}

func (a App) windowTitle() string {
	name := "untitled"
	if a.ed.Path != "" {
		name = filepath.Base(a.ed.Path)
	}
	if a.ed.Modified {
		name += "*"
	}
	return clean(name) + " — " + appName // the terminal obeys what is in a title too
}

// ─── Writing ─────────────────────────────────────────────────────────────────

func (a App) keyWrite(msg tea.KeyMsg) (App, tea.Cmd) {
	vlines := a.ed.VisualLines(a.textWidth())
	page := a.textHeight()

	switch msg.String() {
	// ── File ──
	case "ctrl+q":
		if a.saving != 0 {
			// The write may yet land or not: the autosave stays, for
			// recovery next time if it does not.
			a.confirm = confirmation{message: "still saving: quit anyway?", yes: func(a *App) tea.Cmd {
				record := a.recordState()
				a.ed.ReleaseLock()
				return tea.Sequence(record, tea.Quit)
			}}
			a.mode = ModeConfirm
			return a, nil
		}
		return a.confirmed("quit without saving?", func(a *App) tea.Cmd {
			record := a.recordState()
			a.ed.RemoveSwap() // a controlled exit, clean or not, needs no recovery next time
			a.ed.ReleaseLock()
			return tea.Sequence(record, tea.Quit) // the state is on disk before the program ends
		})
	case "ctrl+n":
		return a.confirmed("discard changes?", func(a *App) tea.Cmd {
			record := a.recordState()
			a.ed.RemoveSwap() // discarded on purpose, nothing to recover
			a.ed.NewDocument()
			a.saving = 0 // a save still running is of the document just let go
			return record
		})
	case "ctrl+o":
		// Opening replaces the buffer, which is one more way to lose a draft.
		return a.confirmed("discard changes?", (*App).openDialog)
	case "ctrl+s":
		return a, a.saveNow()

	// ── Edit ──
	case "ctrl+z":
		a.ed.Undo()
	case "ctrl+y":
		a.ed.Redo()
	case "ctrl+a":
		a.ed.SelectAll()
	case "ctrl+c":
		if s := a.ed.Copy(); s != "" {
			return a, toClipboard(s)
		}
	case "ctrl+x":
		if s := a.ed.Cut(); s != "" {
			return a, toClipboard(s)
		}
	case "ctrl+v":
		a.ed.Paste("")

	// ── Panels ──
	case "ctrl+f":
		return a, a.openFind()
	case "ctrl+t":
		a.mode = ModeStats
	case "f1":
		a.mode = ModeHelp
		a.helpScroll = 0

	// ── Navigation ──
	case "ctrl+left":
		a.ed.WordLeft(false)
	case "ctrl+right":
		a.ed.WordRight(false)
	case "ctrl+shift+left":
		a.ed.WordLeft(true)
	case "ctrl+shift+right":
		a.ed.WordRight(true)
	case "left":
		a.ed.MoveLeft(false)
	case "shift+left":
		a.ed.MoveLeft(true)
	case "right":
		a.ed.MoveRight(false)
	case "shift+right":
		a.ed.MoveRight(true)
	case "up":
		a.ed.MoveUp(vlines, false)
	case "shift+up":
		a.ed.MoveUp(vlines, true)
	case "down":
		a.ed.MoveDown(vlines, false)
	case "shift+down":
		a.ed.MoveDown(vlines, true)
	case "home":
		a.ed.Home(vlines, false)
	case "shift+home":
		a.ed.Home(vlines, true)
	case "end":
		a.ed.End(vlines, false)
	case "shift+end":
		a.ed.End(vlines, true)
	case "ctrl+home":
		a.ed.DocumentHome(false)
	case "ctrl+shift+home":
		a.ed.DocumentHome(true)
	case "ctrl+end":
		a.ed.DocumentEnd(false)
	case "ctrl+shift+end":
		a.ed.DocumentEnd(true)
	case "pgup":
		a.ed.PageUp(vlines, page, false)
	case "shift+pgup":
		a.ed.PageUp(vlines, page, true)
	case "pgdown":
		a.ed.PageDown(vlines, page, false)
	case "shift+pgdown":
		a.ed.PageDown(vlines, page, true)

	// ── Input ──
	case "enter":
		a.ed.InsertRune('\n')
	case "backspace":
		a.ed.Backspace()
	case "ctrl+w":
		a.ed.DeleteWordLeft()
	case "delete":
		a.ed.DeleteForward()
	case "tab":
		a.ed.InsertString(strings.Repeat(" ", editor.TabStop))
	default:
		a.typeInto(msg)
	}
	return a, nil
}

// toClipboard hands the text to the terminal emulator with an OSC 52 escape.
// The emulator is the one that owns the clipboard, so this works over ssh and
// inside tmux — where a system-clipboard library needs a display server the
// writerdeck does not have.
//
// It writes to stdout beside the renderer, which cannot tear a frame: the
// renderer emits each frame as one Write and termenv emits the escape as
// another, and the os.File behind both serialises whole writes. OSC 52 moves
// no cursor and prints nothing, so the diff renderer's idea of the screen
// stays right and nothing needs repainting.
func toClipboard(s string) tea.Cmd {
	return func() tea.Msg {
		termenv.Copy(s)
		return nil
	}
}

// typeInto puts ordinary keystrokes into the document. This is the only way
// text gets in from the keyboard, so it is the one place that decides what
// counts as typing — and nothing that is not typing may mark the document
// modified.
//
// A bracketed paste arrives the same way, but lands as one undo step rather
// than a hundred.
func (a *App) typeInto(msg tea.KeyMsg) {
	if msg.Paste {
		a.ed.Paste(string(msg.Runes))
		return
	}
	for _, r := range typedRunes(msg) {
		a.ed.InsertRune(r)
	}
}

// typedRunes returns the characters a key event actually types, and nothing
// for a key event that is a command instead. Both the document and the file
// filter go through here, so "what counts as typing" is decided once.
func typedRunes(msg tea.KeyMsg) string {
	if msg.Type == tea.KeySpace {
		return " "
	}
	// An alt chord is a command we have no binding for, not a character.
	if msg.Type != tea.KeyRunes || msg.Alt {
		return ""
	}

	out := make([]rune, 0, len(msg.Runes))
	for _, r := range msg.Runes {
		// Windows reports a bare Shift, Ctrl or Caps Lock as a key event
		// carrying a NUL. Newline and tab have keys of their own, so nothing
		// printable is lost by refusing control runes here.
		if !unicode.IsControl(r) {
			out = append(out, r)
		}
	}
	return string(out)
}

// confirmed runs action, asking first when there is unsaved work to lose.
func (a App) confirmed(message string, action func(*App) tea.Cmd) (App, tea.Cmd) {
	if !a.ed.Modified {
		return a, action(&a)
	}
	a.confirm = confirmation{message: message, yes: action}
	a.mode = ModeConfirm
	return a, nil
}

// ─── Saving ──────────────────────────────────────────────────────────────────

// autosave runs on every autosaveTick and writes the swap when autosaveIdle
// and autosaveMax say so. A failure goes on the bar: an autosave that stopped
// working silently is a crash away from lost work.
func (a *App) autosave() tea.Cmd {
	edits := a.ed.Edits()
	if edits != a.tickEdits {
		a.tickEdits, a.idleTicks = edits, 0
	} else {
		a.idleTicks++
	}
	a.ticksSinceSwap++
	if !a.ed.Modified || edits == a.swapEdits {
		return nil
	}
	if a.idleTicks < autosaveIdle && a.ticksSinceSwap < autosaveMax {
		return nil
	}
	if err := a.ed.WriteSwap(); err != nil { // an unnamed document's goes to the config directory
		return a.failed(fmt.Errorf("autosave: %w", err))
	}
	a.swapEdits, a.ticksSinceSwap = edits, 0
	return nil
}

func (a *App) saveNow() tea.Cmd {
	if a.ed.Path == "" {
		return a.saveAsDialog()
	}
	return a.startSave(a.ed.Path, false)
}

// saved carries a save WriteSave did off the UI thread back to the update
// loop.
type saved struct {
	s     editor.Saving
	token int
}

// writeSave is what startSave writes with, swapped by tests.
var writeSave = editor.WriteSave

// startSave writes the document as path off the UI thread, so a slow or dead
// disk freezes nothing; finishSave takes the result in. One save runs at a
// time.
func (a *App) startSave(path string, force bool) tea.Cmd {
	if a.saving != 0 {
		return a.posted("still saving")
	}
	a.saveToken++
	a.saving = a.saveToken
	s, token := a.ed.PrepareSave(path, force), a.saving
	return func() tea.Msg { return saved{writeSave(s), token} }
}

// finishSave takes in a save, unless the document it was of has been let go
// of since: discarded, replaced by another, or the editor is quitting.
func (a *App) finishSave(m saved) tea.Cmd {
	if m.token != a.saving {
		return nil
	}
	a.saving = 0
	stale, err := a.ed.FinishSave(m.s)
	if err != nil {
		if errors.Is(err, editor.ErrExternalChange) {
			// Save-as onto the open file is a save, and it hit the same
			// conflict ctrl+s would: ask again rather than write through.
			a.mode = ModeConflict
			return nil
		}
		return a.failed(err)
	}
	if a.mode == ModeSaveAs {
		a.mode = ModeWrite
	}
	removeStale := func() tea.Msg { editor.RemoveSwaps(stale); return nil }
	return tea.Batch(removeStale, a.recordState(), a.posted("saved"))
}

// recordState remembers where the cursor is in the current document, so
// reopening it later picks up here instead of at the end. An unnamed
// document has no path to key that by, so there is nothing to record.
//
// The file is written off the UI thread, from a copy: a slow or hung disk
// must not freeze the editor over a cursor position.
func (a *App) recordState() tea.Cmd {
	if a.ed.Path == "" {
		return nil
	}
	a.st.record(a.ed.Path, a.ed.Cursor())
	return stateWrites.cmd(state{Documents: maps.Clone(a.st.Documents)}.save)
}

// saveTo saves under the name the dialog settled on. The dialog stays up
// until the write lands, so a failed one can be retried under another name.
func (a *App) saveTo(path string) tea.Cmd { return a.startSave(path, false) }

// failed puts the reason on the bar. A save that goes wrong silently is a
// draft lost without anybody noticing.
func (a *App) failed(err error) tea.Cmd {
	a.status, a.statusErr = err.Error(), true
	a.statusSeq++
	return nil
}

func (a *App) posted(text string) tea.Cmd {
	a.status, a.statusErr = text, false
	a.statusSeq++
	seq := a.statusSeq
	return tea.Tick(statusLinger, func(time.Time) tea.Msg { return clearStatus(seq) })
}

// resetBlink holds the cursor solid through anything that changed where it
// is or what is around it, and starts a fresh blink cycle from there — so
// the blink is never mid-cycle at the exact moment you look for the cursor
// after typing or moving it.
func (a *App) resetBlink() tea.Cmd {
	a.cursorBlink = true
	a.blinkSeq++
	seq := a.blinkSeq
	return tea.Tick(cursorBlinkSpeed, func(time.Time) tea.Msg { return blinkCursor(seq) })
}

// ─── Dialogs ─────────────────────────────────────────────────────────────────

// startDir is where a file dialog opens: beside the current document, or the
// working directory for one that has no home yet.
func (a App) startDir() string {
	if a.ed.Path != "" {
		if dir := filepath.Dir(a.ed.Path); dir != "" {
			return dir
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

func (a *App) openDialog() tea.Cmd {
	cmd := a.exp.refresh(a.startDir(), "")
	a.mode = ModeOpen
	return cmd
}

func (a *App) saveAsDialog() tea.Cmd {
	sniff := a.exp.refresh(a.startDir(), "")
	suggested := ""
	// A name holding control characters is left out rather than cleaned: the
	// field shows its value raw, and a cleaned one would save somewhere else.
	if base := filepath.Base(a.ed.Path); a.ed.Path != "" && clean(base) == base {
		suggested = base
	}
	a.name.SetValue(suggested)
	a.name.CursorEnd()
	a.onName = true // you pressed save to name the thing, so start in the field
	a.mode = ModeSaveAs
	return tea.Batch(a.name.Focus(), sniff)
}

// openFind starts a search, remembering where the cursor was so esc can put
// it back — the search itself may jump it all over the document.
func (a *App) openFind() tea.Cmd {
	a.findOrigin = a.ed.Cursor()
	a.findInput.SetValue("")
	a.findInput.CursorEnd()
	a.onFindQuery = true
	a.mode = ModeFind
	return a.findInput.Focus()
}

func (a App) keyOpen(msg tea.KeyMsg) (App, tea.Cmd) {
	var cmd tea.Cmd
	switch msg.String() {
	case "esc":
		// Esc backs out one step at a time: the filter, then recent, then
		// the dialog.
		switch {
		case a.exp.filter != "":
			a.exp.setFilter("")
		case a.exp.recent:
			cmd = a.exp.refresh(a.exp.dir, "")
		default:
			a.mode = ModeWrite
			a.opening = "" // a file still being read is not wanted any more
		}
	case "enter":
		return a.enterSelection(false)
	case "ctrl+r":
		if a.exp.recent {
			cmd = a.exp.refresh(a.exp.dir, "")
		} else {
			cmd = a.exp.loadRecent(state{Documents: maps.Clone(a.st.Documents)})
		}
	default:
		a.browse(msg)
	}
	return a, cmd
}

func (a App) keySaveAs(msg tea.KeyMsg) (App, tea.Cmd) {
	switch msg.String() {
	case "esc":
		a.name.Blur()
		a.mode = ModeWrite
		return a, nil
	case "tab", "shift+tab":
		a.onName = !a.onName
		if a.onName {
			return a, a.name.Focus()
		}
		a.name.Blur()
		return a, nil
	}

	if !a.onName {
		if msg.String() == "enter" {
			return a.enterSelection(true)
		}
		a.browse(msg)
		return a, nil
	}

	if msg.String() == "enter" {
		return a, a.commitName()
	}
	var cmd tea.Cmd
	a.name, cmd = a.name.Update(msg)
	return a, cmd
}

// browse handles the keys the listing shares between both dialogs.
func (a *App) browse(msg tea.KeyMsg) {
	window := a.listRows()
	switch msg.String() {
	case "up":
		a.exp.move(-1, window)
	case "down":
		a.exp.move(1, window)
	case "pgup":
		a.exp.move(-window, window)
	case "pgdown":
		a.exp.move(window, window)
	case "ctrl+h":
		a.exp.toggleAll()
	case "backspace":
		if r := []rune(a.exp.filter); len(r) > 0 {
			a.exp.setFilter(string(r[:len(r)-1]))
		}
	default:
		if s := typedRunes(msg); s != "" && !msg.Paste {
			a.exp.setFilter(a.exp.filter + s)
		}
	}
}

// enterSelection descends into a directory, or acts on a file: opening it, or
// borrowing its name when the point is to save over it.
func (a App) enterSelection(naming bool) (App, tea.Cmd) {
	it, ok := a.exp.selected()
	if !ok {
		return a, nil
	}

	if it.isDir {
		focus := ""
		if it.isUp {
			focus = filepath.Base(a.exp.dir) // land on the directory just left
		}
		return a, a.exp.refresh(it.path, focus)
	}

	if naming {
		a.name.SetValue(it.name)
		a.name.CursorEnd()
		a.onName = true
		return a, a.name.Focus()
	}

	record := a.recordState() // remember where this one was left before replacing it
	return a, tea.Batch(record, a.openFile(it.path, false))
}

// opened carries a document read off the UI thread back to the update loop.
type opened struct {
	doc    editor.Opened
	reload bool // the conflict's "take the copy on disk", not an open
	edits  int  // ed.Edits() when it was asked for
}

// openFile reads path off the UI thread, so a file on a dead mount freezes
// nothing; the document changes when the result comes back, in adopt. Until
// then the screen stays as it was, and esc in the dialog calls it off.
func (a *App) openFile(path string, reload bool) tea.Cmd {
	a.opening = path
	edits := a.ed.Edits()
	return func() tea.Msg { return opened{readDoc(path), reload, edits} }
}

// readDoc is what openFile reads with, swapped by tests.
var readDoc = editor.ReadDoc

// adopt takes in a document openFile read, unless it was called off or
// another was asked for since. Text typed meanwhile, which only a reload
// leaves room for, is not thrown away under the user: the reload is dropped.
func (a *App) adopt(o opened) tea.Cmd {
	if o.doc.Path != a.opening {
		return nil
	}
	a.opening = ""
	if o.edits != a.ed.Edits() {
		return a.failed(errors.New("edited while reloading: not reloaded"))
	}
	old, err := a.ed.Adopt(o.doc)
	if err != nil {
		return a.failed(err)
	}
	a.saving = 0                                                        // a save still running is of the document just replaced
	removeOld := func() tea.Msg { editor.RemoveSwaps(old); return nil } // on the old document's disk
	if o.reload {
		return tea.Batch(removeOld, a.posted("reloaded"))
	}
	if cur, ok := a.st.cursorFor(o.doc.Path); ok {
		a.ed.SetCursor(cur)
	}
	a.mode = ModeWrite
	if conf, ok := recoveryConfirm(a.ed, a.ed.OfferFound); ok {
		a.confirm = conf
		a.mode = ModeConfirm
	}
	return removeOld
}

// commitName saves under the typed name, asking before it writes over
// something that is already there.
func (a *App) commitName() tea.Cmd {
	name := strings.TrimSpace(a.name.Value())
	if name == "" {
		return nil
	}
	path := filepath.Join(a.exp.dir, name)

	edPath := a.ed.Path
	if abs, err := filepath.Abs(edPath); err == nil {
		edPath = abs
	}

	if _, err := os.Stat(path); err == nil && path != edPath {
		a.name.Blur()
		a.confirm = confirmation{
			message: "overwrite " + filepath.Base(path) + "?",
			yes:     func(a *App) tea.Cmd { return a.saveTo(path) },
		}
		a.mode = ModeConfirm
		return nil
	}
	a.name.Blur()
	return a.saveTo(path)
}

// ─── Panels ──────────────────────────────────────────────────────────────────

func (a App) keyConfirm(msg tea.KeyMsg) (App, tea.Cmd) {
	switch msg.String() {
	case "y", "Y":
		action := a.confirm.yes
		a.confirm = confirmation{}
		a.mode = ModeWrite // the action may choose another mode for itself
		if action == nil {
			return a, nil
		}
		return a, action(&a)
	case "d", "D":
		action := a.confirm.discard
		if action == nil {
			return a, nil // not a question with a third answer
		}
		a.confirm = confirmation{}
		a.mode = ModeWrite
		return a, action(&a)
	case "n", "N", "esc":
		action := a.confirm.no
		a.confirm = confirmation{}
		a.mode = ModeWrite
		if action == nil {
			return a, nil
		}
		return a, action(&a)
	}
	return a, nil
}

// keyConflict handles the three ways out of ErrExternalChange: take the copy
// on disk, write over it anyway, or keep both by naming this one differently.
func (a App) keyConflict(msg tea.KeyMsg) (App, tea.Cmd) {
	switch msg.String() {
	case "r":
		a.mode = ModeWrite
		// The swap of the edits it throws away goes with the old document's.
		return a, a.openFile(a.ed.Path, true)
	case "o":
		a.mode = ModeWrite
		return a, a.startSave(a.ed.Path, true)
	case "s":
		a.mode = ModeWrite
		return a, a.saveAsDialog()
	case "esc":
		a.mode = ModeWrite
	}
	return a, nil
}

// keyFind handles ctrl+f: typing the query field until the first enter, then
// enter/n and N step through matches instead of typing into it — the same
// two-phase shape a shell's reverse search uses, so "n" and "N" are free for
// navigation once there is something to navigate.
func (a App) keyFind(msg tea.KeyMsg) (App, tea.Cmd) {
	switch msg.String() {
	case "esc":
		a.ed.SetCursor(a.findOrigin)
		a.findInput.Blur()
		a.onFindQuery = false
		a.mode = ModeWrite
		return a, nil
	case "tab":
		// Back to the field to change the query, without closing and
		// reopening find just to search for something else.
		a.onFindQuery = !a.onFindQuery
		if a.onFindQuery {
			a.findInput.CursorEnd()
			return a, a.findInput.Focus()
		}
		a.findInput.Blur()
		return a, nil
	}

	if a.onFindQuery {
		if msg.String() == "enter" {
			if !a.ed.Find(a.findInput.Value(), false) {
				return a, a.posted("no match")
			}
			a.onFindQuery = false
			a.findInput.Blur()
			return a, nil
		}
		var cmd tea.Cmd
		a.findInput, cmd = a.findInput.Update(msg)
		return a, cmd
	}

	switch msg.String() {
	case "enter", "n":
		if !a.ed.Find(a.findInput.Value(), false) {
			return a, a.posted("no match")
		}
	case "N":
		if !a.ed.Find(a.findInput.Value(), true) {
			return a, a.posted("no match")
		}
	}
	return a, nil
}

func (a App) keyHelp(msg tea.KeyMsg) (App, tea.Cmd) {
	visible := a.helpVisibleBands()
	switch msg.String() {
	case "?":
		// Only here: while writing, ? is a question mark like any other.
		a.mode = ModeAbout
	case "f1", "esc", "enter", "q":
		a.mode = ModeWrite
	case "up":
		a.helpScroll = max(a.helpScroll-1, 0)
	case "down":
		a.helpScroll = min(a.helpScroll+1, helpMaxScroll(visible))
	case "pgup":
		a.helpScroll = max(a.helpScroll-visible, 0)
	case "pgdown":
		a.helpScroll = min(a.helpScroll+visible, helpMaxScroll(visible))
	case "left":
		return a.cycleTheme(-1)
	case "right":
		return a.cycleTheme(1)
	}
	return a, nil
}

// cycleTheme steps to the next or previous theme, applies it immediately,
// and persists the choice — there is no separate confirm step, since a
// cycle has nothing left to type.
func (a App) cycleTheme(delta int) (App, tea.Cmd) {
	a.cfg.Theme = cycleTheme(a.cfg.Theme, delta)
	applyTheme(a.cfg.Theme)
	return a, tea.Batch(a.cfg.saveCmd(), a.posted("theme: "+a.cfg.Theme))
}

func (a App) keyClosePanel(msg tea.KeyMsg) (App, tea.Cmd) {
	switch msg.String() {
	case "esc", "enter", "q", "f1", "ctrl+t", "?":
		a.mode = ModeWrite
	}
	return a, nil
}

// goalField is which of the two goals the stats panel's input row is
// currently editing, if either.
type goalField int

const (
	noGoalField goalField = iota
	sessionGoalField
	docGoalField
)

// parseGoalInput reads the typed number: empty means "clear the goal", a
// valid non-negative integer becomes the new one, and anything else — bad
// input — leaves the previous value alone rather than zeroing it out.
func parseGoalInput(v string) (n int, ok bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 0
}

// keyStats handles the stats panel, including setting the session and
// document word goals — the settings justwrite has, changed from inside the
// app rather than by hand-editing a file.
func (a App) keyStats(msg tea.KeyMsg) (App, tea.Cmd) {
	if a.editingGoal != noGoalField {
		switch msg.String() {
		case "enter":
			if n, ok := parseGoalInput(a.goalInput.Value()); ok {
				switch a.editingGoal {
				case sessionGoalField:
					a.cfg.SessionGoal = n
				case docGoalField:
					a.cfg.DocGoal = n
				}
				a.goalInput.Blur()
				a.editingGoal = noGoalField
				return a, a.cfg.saveCmd()
			}
			a.goalInput.Blur()
			a.editingGoal = noGoalField
		case "esc":
			a.goalInput.Blur()
			a.editingGoal = noGoalField
		default:
			var cmd tea.Cmd
			a.goalInput, cmd = a.goalInput.Update(msg)
			return a, cmd
		}
		return a, nil
	}

	startEditing := func(field goalField, current int) (App, tea.Cmd) {
		a.goalInput.SetValue("")
		if current > 0 {
			a.goalInput.SetValue(strconv.Itoa(current))
		}
		a.goalInput.CursorEnd()
		a.editingGoal = field
		return a, a.goalInput.Focus()
	}

	switch msg.String() {
	case "g":
		return startEditing(sessionGoalField, a.cfg.SessionGoal)
	case "d":
		return startEditing(docGoalField, a.cfg.DocGoal)
	}
	return a.keyClosePanel(msg)
}
