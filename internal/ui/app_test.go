package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MawCeron/justwrite/internal/editor"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func init() {
	// isQuit below executes a command's returned tea.Cmd synchronously to
	// look inside it; a real blink-tick or autosave-tick cmd riding along
	// would otherwise make every such test wait out a real cycle for
	// nothing.
	cursorBlinkSpeed = time.Nanosecond
	autosaveInterval = time.Nanosecond
	statusLinger = time.Nanosecond
}

func testApp(t *testing.T) App {
	t.Helper()
	dir := t.TempDir()
	userConfigDir = func() (string, error) { return dir, nil }
	a, err := NewApp("")
	if err != nil {
		t.Fatal(err)
	}
	a.w, a.h = 80, 24
	return a
}

func press(a App, msg tea.KeyMsg) (App, tea.Cmd) {
	m, cmd := a.Update(msg)
	return m.(App), cmd
}

// The cursor starts visible and toggles with each matching tick.
func TestCursorBlinkToggles(t *testing.T) {
	a := testApp(t)
	if !a.cursorBlink {
		t.Fatal("cursorBlink = false, want true on a fresh App")
	}

	m, _ := a.Update(blinkCursor(a.blinkSeq))
	a = m.(App)
	if a.cursorBlink {
		t.Error("cursorBlink = true after one tick, want false")
	}

	m, _ = a.Update(blinkCursor(a.blinkSeq))
	a = m.(App)
	if !a.cursorBlink {
		t.Error("cursorBlink = false after two ticks, want true")
	}
}

// Typing keeps the cursor solid and starts a fresh cycle, so a keystroke
// never lands while the cursor happens to be in its invisible phase.
func TestTypingResetsTheBlink(t *testing.T) {
	a := testApp(t)
	m, _ := a.Update(blinkCursor(a.blinkSeq))
	a = m.(App)
	if a.cursorBlink {
		t.Fatal("test setup: expected the cursor to be off before typing")
	}

	a = typeRunes(a, "x")

	if !a.cursorBlink {
		t.Error("cursorBlink = false right after typing, want true")
	}
}

// A tick from before the last reset must not toggle a cycle it does not
// belong to.
func TestStaleBlinkTickIsIgnored(t *testing.T) {
	a := testApp(t)
	staleSeq := a.blinkSeq

	a = typeRunes(a, "x") // resets the cycle, advancing blinkSeq

	m, _ := a.Update(blinkCursor(staleSeq))
	a = m.(App)

	if !a.cursorBlink {
		t.Error("a stale tick toggled the cursor off")
	}
}

func typeRunes(a App, s string) App {
	for _, r := range s {
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return a
}

// A quit usually travels batched with the window-title command, so look inside.
func isQuit(cmd tea.Cmd) bool { return runCmd(cmd) }

// runCmd runs cmd the way the program would, into every command a batch or a
// sequence holds, so the writes they carry land before the test reads them.
// It reports whether any of them quits.
func runCmd(cmd tea.Cmd) (quit bool) {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		for _, c := range msg {
			quit = runCmd(c) || quit
		}
	default:
		// tea.Sequence's message is an unexported []tea.Cmd.
		if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice {
			for i := range v.Len() {
				if c, ok := v.Index(i).Interface().(tea.Cmd); ok {
					quit = runCmd(c) || quit
				}
			}
		}
	}
	return quit
}

func TestQuitAsksOnlyWhenThereIsSomethingToLose(t *testing.T) {
	t.Run("a clean document quits", func(t *testing.T) {
		_, cmd := press(testApp(t), tea.KeyMsg{Type: tea.KeyCtrlQ})

		if !isQuit(cmd) {
			t.Error("ctrl+q on a clean document did not quit")
		}
	})

	t.Run("an edited document asks first", func(t *testing.T) {
		a := typeRunes(testApp(t), "hola")

		a, cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlQ})

		if a.mode != ModeConfirm {
			t.Errorf("mode = %v, want ModeConfirm", a.mode)
		}
		if isQuit(cmd) {
			t.Error("ctrl+q quit without waiting for the answer")
		}
	})
}

// Opening a file replaces the buffer. Every way of losing unsaved work has to
// ask first, and this is one of them.
func TestOpenAsksBeforeDiscardingChanges(t *testing.T) {
	a := typeRunes(testApp(t), "un borrador")

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlO})

	if a.mode != ModeConfirm {
		t.Fatalf("mode = %v, want ModeConfirm", a.mode)
	}
	if got := a.ed.Text(); got != "un borrador" {
		t.Errorf("the draft was touched: %q", got)
	}
}

func TestAnsweringNoKeepsTheDraft(t *testing.T) {
	a := typeRunes(testApp(t), "hola")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlO})

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})

	if a.mode != ModeWrite {
		t.Errorf("mode = %v, want ModeWrite", a.mode)
	}
	if got := a.ed.Text(); got != "hola" {
		t.Errorf("document = %q, want it untouched", got)
	}
}

func TestAnsweringYesRunsTheAction(t *testing.T) {
	a := typeRunes(testApp(t), "hola")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlN})

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})

	if got := a.ed.Text(); got != "" {
		t.Errorf("document = %q, want a blank one", got)
	}
}

func TestHelpAndAbout(t *testing.T) {
	a, _ := press(testApp(t), tea.KeyMsg{Type: tea.KeyF1})
	if a.mode != ModeHelp {
		t.Fatalf("f1 gave mode %v, want ModeHelp", a.mode)
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	if a.mode != ModeAbout {
		t.Errorf("? in help gave mode %v, want ModeAbout", a.mode)
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEsc})
	if a.mode != ModeWrite {
		t.Errorf("esc gave mode %v, want ModeWrite", a.mode)
	}
}

// Left and right in the help panel cycle the theme, wrapping in both
// directions, and persist the choice.
func TestThemeCyclesFromTheHelpPanel(t *testing.T) {
	a := testApp(t)
	if a.cfg.Theme != "" {
		t.Fatalf("cfg.Theme = %q, want unset on a fresh App", a.cfg.Theme)
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyF1})

	a, cmd := press(a, tea.KeyMsg{Type: tea.KeyRight})
	runCmd(cmd)
	if a.cfg.Theme != "paper" {
		t.Fatalf("cfg.Theme = %q after one right, want paper", a.cfg.Theme)
	}
	if c := loadConfig(); c.Theme != "paper" {
		t.Errorf("loadConfig().Theme = %q, want the cycle to have persisted", c.Theme)
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyLeft})
	if a.cfg.Theme != "screen" {
		t.Fatalf("cfg.Theme = %q after right then left, want screen", a.cfg.Theme)
	}

	// Wraps at both ends.
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyLeft})
	if a.cfg.Theme != "mono" {
		t.Errorf("cfg.Theme = %q after wrapping left from screen, want mono", a.cfg.Theme)
	}
}

// The session and document word goals are the settings justwrite has, and
// they are changed from inside the stats panel rather than by hand-editing a
// file.
func TestSetSessionGoalFromStatsPanel(t *testing.T) {
	withTempConfigDir(t)
	a, _ := press(testApp(t), tea.KeyMsg{Type: tea.KeyCtrlT})
	if a.mode != ModeStats {
		t.Fatalf("ctrl+t gave mode %v, want ModeStats", a.mode)
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	if a.editingGoal != sessionGoalField {
		t.Fatal("g did not start editing the session goal")
	}

	a = typeRunes(a, "500")
	a, cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
	runCmd(cmd)

	if a.editingGoal != noGoalField {
		t.Error("enter did not stop editing")
	}
	if a.cfg.SessionGoal != 500 {
		t.Errorf("cfg.SessionGoal = %d, want 500", a.cfg.SessionGoal)
	}
	if c := loadConfig(); c.SessionGoal != 500 {
		t.Errorf("persisted SessionGoal = %d, want 500 — the point is it survives a restart", c.SessionGoal)
	}
}

// The document goal is a separate setting from the session goal — a book's
// total length target rather than a single sitting's.
func TestSetDocGoalFromStatsPanel(t *testing.T) {
	withTempConfigDir(t)
	a, _ := press(testApp(t), tea.KeyMsg{Type: tea.KeyCtrlT})

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if a.editingGoal != docGoalField {
		t.Fatal("d did not start editing the document goal")
	}

	a = typeRunes(a, "50000")
	a, cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
	runCmd(cmd)

	if a.cfg.DocGoal != 50000 {
		t.Errorf("cfg.DocGoal = %d, want 50000", a.cfg.DocGoal)
	}
	if a.cfg.SessionGoal != 0 {
		t.Errorf("cfg.SessionGoal = %d, want 0 — setting the doc goal must not touch it", a.cfg.SessionGoal)
	}
	if c := loadConfig(); c.DocGoal != 50000 {
		t.Errorf("persisted DocGoal = %d, want 50000", c.DocGoal)
	}
}

func TestEscCancelsGoalEditingWithoutChanging(t *testing.T) {
	withTempConfigDir(t)
	a := testApp(t)
	a.cfg.SessionGoal = 200

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlT})
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	a = typeRunes(a, "999")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEsc})

	if a.editingGoal != noGoalField {
		t.Error("esc did not stop editing")
	}
	if a.cfg.SessionGoal != 200 {
		t.Errorf("cfg.SessionGoal = %d, want unchanged 200", a.cfg.SessionGoal)
	}
}

// An empty field clears the goal rather than being rejected as invalid — not
// wanting a target anymore is a valid choice.
func TestClearingTheGoalInputSetsNoGoal(t *testing.T) {
	withTempConfigDir(t)
	a := testApp(t)
	a.cfg.SessionGoal = 500

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlT})
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'g'}})
	for range 3 { // clear the prefilled "500"
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyBackspace})
	}
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEnter})

	if a.cfg.SessionGoal != 0 {
		t.Errorf("cfg.SessionGoal = %d, want 0 (cleared)", a.cfg.SessionGoal)
	}
}

// The shortcut list no longer fits in one screenful, so it scrolls — but
// never past either end.
func TestHelpScrolls(t *testing.T) {
	a, _ := press(testApp(t), tea.KeyMsg{Type: tea.KeyF1})

	wantMax := helpMaxScroll(a.helpVisibleBands())

	for range helpBandCount() + 5 {
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyDown})
	}
	if a.helpScroll != wantMax {
		t.Errorf("helpScroll = %d after scrolling well past the end, want %d (clamped)", a.helpScroll, wantMax)
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyPgUp})
	if a.helpScroll != 0 {
		t.Errorf("helpScroll = %d after paging up from the end, want 0", a.helpScroll)
	}

	for range helpBandCount() + 5 {
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyUp})
	}
	if a.helpScroll != 0 {
		t.Errorf("helpScroll = %d after scrolling well past the start, want 0 (clamped)", a.helpScroll)
	}
}

// ? is a character before it is a shortcut: this is an editor.
func TestQuestionMarkTypesWhileWriting(t *testing.T) {
	a := typeRunes(testApp(t), "¿qué?")

	if a.mode != ModeWrite {
		t.Errorf("mode = %v, want to still be writing", a.mode)
	}
	if got := a.ed.Text(); got != "¿qué?" {
		t.Errorf("document = %q", got)
	}
}

// A save that fails without saying so is a draft lost quietly.
func TestAFailedSaveShowsUpOnTheBar(t *testing.T) {
	a := testApp(t)
	// A parent directory that does not exist fails the write itself, rather
	// than tripping the external-change guard the way a path that already
	// exists on disk (e.g. a bare directory) would.
	a.ed.Path = filepath.Join(t.TempDir(), "no-such-dir", "nota.md")
	a = typeRunes(a, "hola")

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	if !a.statusErr || a.status == "" {
		t.Fatalf("statusErr=%v status=%q, want the reason on the bar", a.statusErr, a.status)
	}
	if !a.ed.Modified {
		t.Error("the document was marked saved even though the save failed")
	}
}

func TestSavingAKnownFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	a := testApp(t)
	a.ed.Path = path
	a = typeRunes(a, "hola")

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	if a.statusErr {
		t.Fatalf("save reported an error: %q", a.status)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "hola" {
		t.Errorf("file = %q (%v)", b, err)
	}
	if a.status != "saved" {
		t.Errorf("status = %q, want %q", a.status, "saved")
	}
}

// touchExternally opens path via a in place of the app's own document, then
// simulates something else changing it afterward — another editor, a sync
// client — so the next ctrl+s should hit the conflict panel instead of
// writing through it.
func touchExternally(t *testing.T, a App, path, diskContent string) App {
	t.Helper()
	if err := a.ed.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.WriteFile(path, []byte(diskContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCtrlSOpensTheConflictPanel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	if a.mode != ModeConflict {
		t.Fatalf("mode = %v, want ModeConflict", a.mode)
	}
	if b, _ := os.ReadFile(path); string(b) != "changed elsewhere" {
		t.Errorf("file = %q, want the external change left alone", b)
	}
}

func TestConflictReloadTakesTheDiskVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}))

	if a.mode != ModeWrite {
		t.Errorf("mode = %v, want ModeWrite", a.mode)
	}
	if got := a.ed.Text(); got != "changed elsewhere" {
		t.Errorf("Text() = %q, want the reloaded content", got)
	}
}

func TestConflictOverwriteKeepsLocalEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}}))

	if a.mode != ModeWrite {
		t.Errorf("mode = %v, want ModeWrite", a.mode)
	}
	if b, _ := os.ReadFile(path); string(b) != "original editado" {
		t.Errorf("file = %q, want the local edits written through", b)
	}
}

// Choosing save-as from the conflict panel and accepting the prefilled name
// is a save onto the same file, so it must hit the conflict again instead of
// writing over the external change.
func TestConflictSaveAsOntoTheSameFileKeepsTheExternalChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})
	if a.mode != ModeSaveAs {
		t.Fatalf("mode = %v, want ModeSaveAs", a.mode)
	}
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyEnter}))

	if a.mode != ModeConflict {
		t.Errorf("mode = %v, want ModeConflict", a.mode)
	}
	if b, _ := os.ReadFile(path); string(b) != "changed elsewhere" {
		t.Errorf("file = %q, want the external change left alone", b)
	}
}

func TestConflictSaveAsOpensTheDialog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'s'}})

	if a.mode != ModeSaveAs {
		t.Errorf("mode = %v, want ModeSaveAs", a.mode)
	}
}

func TestConflictEscCancelsWithoutWritingAnything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEsc})

	if a.mode != ModeWrite {
		t.Errorf("mode = %v, want ModeWrite", a.mode)
	}
	if got := a.ed.Text(); got != "original editado" {
		t.Errorf("Text() = %q, want the local edits kept in memory", got)
	}
	if b, _ := os.ReadFile(path); string(b) != "changed elsewhere" {
		t.Errorf("file = %q, want untouched", b)
	}
}

// A document with no name asks for one instead of failing quietly.
func TestSavingAnUnnamedDocumentOpensTheDialog(t *testing.T) {
	a := typeRunes(testApp(t), "hola")

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlS})

	if a.mode != ModeSaveAs {
		t.Errorf("mode = %v, want ModeSaveAs", a.mode)
	}
	if !a.onName {
		t.Error("focus should start in the filename field, which is what you pressed save to fill in")
	}
}

// browse scrolled by the full panel height, but save-as only draws
// height-2 rows for the listing — the other two hold the filename field —
// so holding the cursor down could push it below what filePanel renders.
func TestSaveAsScrollStaysInsideWhatItDraws(t *testing.T) {
	dir := t.TempDir()
	for i := range 40 {
		name := filepath.Join(dir, fmt.Sprintf("archivo%02d.md", i))
		if err := os.WriteFile(name, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	a := testApp(t)
	a.mode = ModeSaveAs
	refreshNow(&a.exp, dir, "")

	for range 50 {
		a.browse(tea.KeyMsg{Type: tea.KeyDown})
	}

	rows := a.listRows()
	if a.exp.cursor < a.exp.offset || a.exp.cursor >= a.exp.offset+rows {
		t.Errorf("cursor %d outside the visible window [%d, %d)", a.exp.cursor, a.exp.offset, a.exp.offset+rows)
	}
}

// commitName compared an absolute path built from a.exp.dir against
// a.ed.Path exactly as the user typed it — relative if justwrite was
// launched as `justwrite nota.md`. Saving over the file already open under
// that name must not ask to overwrite itself.
func TestSaveAsOverTheOpenFileAsksNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nota.md"), []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	a, err := NewApp("nota.md")
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	refreshNow(&a.exp, a.startDir(), "")
	a.name.SetValue("nota.md")

	a.commitName()

	if a.mode == ModeConfirm {
		t.Error("asked to overwrite the file that is already open")
	}
}

// Home, End and PageUp all index into the rows of the page, so a terminal too
// narrow to hold any text still has to produce one. If that guard ever goes,
// this test panics rather than fails.
func TestANarrowTerminalDoesNotPanic(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {5, 3}, {12, 10}, {29, 9}, {30, 10}, {80, 24}} {
		a := testApp(t)
		a.w, a.h = size[0], size[1]
		a = typeRunes(a, "hola mundo, un texto que no cabe")

		for _, k := range []tea.KeyType{
			tea.KeyHome, tea.KeyEnd, tea.KeyPgUp, tea.KeyPgDown,
			tea.KeyUp, tea.KeyDown, tea.KeyLeft, tea.KeyRight,
		} {
			a, _ = press(a, tea.KeyMsg{Type: k})
		}
		_ = a.View()
	}
}

// A document is modified when its text changes, and at no other time. Keys
// that write nothing must not put a * on the bar — on Windows a bare Shift or
// Ctrl arrives as a key event carrying a NUL rune, and an alt chord is a
// command, not a character.
func TestKeysThatWriteNothingDoNotModifyTheDocument(t *testing.T) {
	for _, c := range []struct {
		name string
		msg  tea.KeyMsg
	}{
		{"a bare modifier", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{0}}},
		{"an alt chord", tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}, Alt: true}},
		{"an unbound function key", tea.KeyMsg{Type: tea.KeyF5}},
		{"an unbound ctrl chord", tea.KeyMsg{Type: tea.KeyCtrlW}},
		{"help", tea.KeyMsg{Type: tea.KeyF1}},
		{"a cursor move", tea.KeyMsg{Type: tea.KeyRight}},
		{"select all on an empty document", tea.KeyMsg{Type: tea.KeyCtrlA}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := press(testApp(t), c.msg)

			if a.ed.Modified {
				t.Errorf("the document is marked modified after %q", c.msg.String())
			}
			if got := a.ed.Text(); got != "" {
				t.Errorf("the document gained %q", got)
			}
		})
	}
}

func TestTypingIsNotSwallowedByPanels(t *testing.T) {
	a, _ := press(testApp(t), tea.KeyMsg{Type: tea.KeyCtrlT})

	a = typeRunes(a, "hola")

	if got := a.ed.Text(); got != "" {
		t.Errorf("keys reached the document through the stats panel: %q", got)
	}
}

func longDocument() string {
	lines := make([]string, 100)
	for i := range lines {
		lines[i] = fmt.Sprintf("line%02d", i)
	}
	return strings.Join(lines, "\n")
}

// A match far below the current viewport has to actually scroll into view,
// not just move the cursor somewhere the page never draws.
func TestFindScrollsTheMatchIntoView(t *testing.T) {
	a := testApp(t)
	a.ed.SetText(longDocument())

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlF})
	if a.mode != ModeFind {
		t.Fatalf("ctrl+f gave mode %v, want ModeFind", a.mode)
	}
	a = typeRunes(a, "line90")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEnter})

	vlines := a.ed.VisualLines(a.textWidth())
	cursorRow := a.ed.CursorVisualLine(vlines)
	height := a.textHeight()
	if cursorRow < a.ed.Scroll || cursorRow >= a.ed.Scroll+height {
		t.Errorf("cursor row %d outside the visible window [%d, %d)", cursorRow, a.ed.Scroll, a.ed.Scroll+height)
	}
}

// The first enter commits the query and steps to a match; typing does not
// reach the document, and "n"/"N" become navigation from then on.
func TestFindTwoPhaseFlow(t *testing.T) {
	a := testApp(t)
	a.ed.SetText("uno dos uno dos")
	a.ed.SetCursor(0)

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlF})
	a = typeRunes(a, "uno")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEnter})

	if start, end, ok := a.ed.Selection(); !ok || start != 0 || end != 3 {
		t.Fatalf("selection (%d,%d,%v), want (0,3,true) — the first uno", start, end, ok)
	}

	// Past the first enter, "n" steps to the next match instead of typing
	// the letter into the query.
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if start, end, ok := a.ed.Selection(); !ok || start != 8 || end != 11 {
		t.Fatalf("selection (%d,%d,%v), want (8,11,true) — the second uno", start, end, ok)
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}})
	if start, end, ok := a.ed.Selection(); !ok || start != 0 || end != 3 {
		t.Fatalf("selection (%d,%d,%v), want (0,3,true) — back to the first uno", start, end, ok)
	}
}

// tab goes back to the query field to search for something else, without
// having to close and reopen find.
func TestFindTabReturnsToTheQueryField(t *testing.T) {
	a := testApp(t)
	a.ed.SetText("uno dos tres")
	a.ed.SetCursor(0)

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlF})
	a = typeRunes(a, "uno")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEnter})
	if a.onFindQuery {
		t.Fatal("still on the query field right after enter")
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyTab})
	if !a.onFindQuery {
		t.Fatal("tab did not return focus to the query field")
	}

	// The old query is replaced by a new one, typed from scratch.
	for range 3 {
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyBackspace})
	}
	a = typeRunes(a, "tres")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEnter})

	if start, end, ok := a.ed.Selection(); !ok || start != 8 || end != 12 {
		t.Fatalf("selection (%d,%d,%v), want (8,12,true) — tres", start, end, ok)
	}
}

// esc restores the cursor to wherever it was before the search started,
// undoing the navigation rather than leaving it on the last match.
func TestEscRestoresTheCursorAfterFind(t *testing.T) {
	a := testApp(t)
	a.ed.SetText("uno dos uno dos")
	a.ed.SetCursor(5)

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlF})
	a = typeRunes(a, "uno")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEnter})
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEsc})

	if a.mode != ModeWrite {
		t.Errorf("mode = %v, want ModeWrite", a.mode)
	}
	if a.ed.Cursor() != 5 {
		t.Errorf("Cursor() = %d, want 5 (restored)", a.ed.Cursor())
	}
	if _, _, ok := a.ed.Selection(); ok {
		t.Error("esc left a selection behind")
	}
}

// A document nobody has opened before still lands at the end, same as
// always — state only changes anything once there is something recorded.
func TestOpeningAnUnseenDocumentPutsTheCursorAtTheEnd(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	path := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(path, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if got, want := a.ed.Cursor(), len([]rune("hola")); got != want {
		t.Errorf("Cursor() = %d, want %d (end of buffer)", got, want)
	}
}

// Reopening a document — by relaunching justwrite with its path, the way
// NewApp is always reached — picks up the cursor where a prior save left
// it, rather than jumping to the end.
func TestReopeningADocumentRestoresTheCursor(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	path := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(path, []byte("hola mundo"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	a.ed.SetCursor(4)
	runCmd(a.recordState())

	reopened, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp (reopen): %v", err)
	}
	if got := reopened.ed.Cursor(); got != 4 {
		t.Errorf("Cursor() = %d, want 4 (restored)", got)
	}
}

// The file may have shrunk since state was recorded for it — SetCursor's own
// clamp has to be trusted, not indexed into blindly.
func TestReopeningAShorterFileClampsTheCursor(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	path := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(path, []byte("this is a long line of text"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	a.ed.SetCursor(20)
	a.recordState()

	if err := os.WriteFile(path, []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp (reopen): %v", err)
	}
	if got, max := reopened.ed.Cursor(), len(reopened.ed.Runes()); got > max {
		t.Errorf("Cursor() = %d, past the end of a %d-rune buffer", got, max)
	}
}

// Switching documents through the open dialog remembers where the one being
// left was, and restores the one being opened if justwrite has seen it
// before — the same behaviour NewApp gives the path on the command line.
func TestSwitchingDocumentsRestoresAndRecordsCursor(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	dir := t.TempDir()
	first := filepath.Join(dir, "first.md")
	second := filepath.Join(dir, "second.md")
	if err := os.WriteFile(first, []byte("hola mundo"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("adios"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := NewApp(first)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	a.ed.SetCursor(4)

	a.mode = ModeOpen
	refreshNow(&a.exp, dir, "second.md")
	a = deliver(a.enterSelection(false))

	if got := a.ed.Path; got != second {
		t.Fatalf("Path = %q, want %q", got, second)
	}
	if got := a.st.Documents; len(got) != 1 {
		t.Fatalf("recorded %d documents, want 1 (first.md, left behind)", len(got))
	}
	if cur, ok := a.st.cursorFor(first); !ok || cur != 4 {
		t.Errorf("cursorFor(first) = %d, %v, want 4, true", cur, ok)
	}

	// Switch back: second.md was never recorded (still open), first.md was.
	a.mode = ModeOpen
	refreshNow(&a.exp, dir, "first.md")
	a = deliver(a.enterSelection(false))

	if got := a.ed.Cursor(); got != 4 {
		t.Errorf("Cursor() = %d, want 4 (restored on returning to first.md)", got)
	}
}

// ctrl+r in the open dialog swaps the listing for recent files, and again
// to go back — selecting one opens it the same as picking it from a
// directory would.
func TestCtrlRTogglesRecentFilesInTheOpenDialog(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	dir := t.TempDir()
	older := filepath.Join(dir, "older.md")
	newer := filepath.Join(dir, "newer.md")
	if err := os.WriteFile(older, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newer, []byte("adios"), 0o644); err != nil {
		t.Fatal(err)
	}

	a, err := NewApp("")
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	a.st.Documents = map[string]docState{
		older: {Cursor: 0, Opened: time.Now().Add(-time.Hour)},
		newer: {Cursor: 3, Opened: time.Now()},
	}

	a.mode = ModeOpen
	refreshNow(&a.exp, dir, "")
	a, cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlR})
	a = deliver(a, cmd)

	if !a.exp.recent {
		t.Fatal("ctrl+r did not switch to the recent list")
	}
	if it, ok := a.exp.selected(); !ok || it.path != newer {
		t.Fatalf("first entry = %+v, want newer.md (most recently opened)", it)
	}

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyEnter}))

	if a.ed.Path != newer {
		t.Fatalf("Path = %q, want %q", a.ed.Path, newer)
	}
	if a.ed.Cursor() != 3 {
		t.Errorf("Cursor() = %d, want 3 (restored, same as any other reopen)", a.ed.Cursor())
	}

	// A second ctrl+r goes back to browsing the directory.
	a.mode = ModeOpen
	refreshNow(&a.exp, dir, "")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlR})
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlR})

	if a.exp.recent {
		t.Error("a second ctrl+r should have returned to the directory listing")
	}
}

// Esc steps back through the filter, then recent, then the dialog itself —
// one thing at a time, never more than what was just done.
func TestEscBacksOutOfRecentBeforeClosingTheDialog(t *testing.T) {
	a := testApp(t)
	a.mode = ModeOpen
	refreshNow(&a.exp, t.TempDir(), "")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlR})

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEsc})
	if a.mode != ModeOpen {
		t.Fatalf("mode = %v after one esc, want still ModeOpen", a.mode)
	}
	if a.exp.recent {
		t.Error("esc did not back out of the recent list")
	}

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEsc})
	if a.mode != ModeWrite {
		t.Errorf("mode = %v after a second esc, want ModeWrite", a.mode)
	}
}

// Autosave writes the swap file once the document has unsaved changes, and
// leaves nothing behind for one that does not.
func TestAutosaveTickWritesSwapWhenModified(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	path := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(path, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	swap := filepath.Join(filepath.Dir(path), ".draft.md.jw.swp")

	a = autosaveNow(a)
	if _, err := os.Stat(swap); !os.IsNotExist(err) {
		t.Error("an unmodified document should not have written a swap")
	}

	a = typeRunes(a, " mundo")
	a = autosaveNow(a)

	b, err := os.ReadFile(swap)
	if err != nil {
		t.Fatalf("swap file: %v", err)
	}
	if !strings.HasPrefix(string(b), "justwrite-swap ") || !strings.HasSuffix(string(b), "\nhola mundo") {
		t.Errorf("swap = %q, want %q behind justwrite's header", b, "hola mundo")
	}
}

// Opening a document whose swap is newer than it offers to recover the
// swap's content instead of silently preferring one or the other.
func TestOpeningADocumentWithANewerSwapOffersRecovery(t *testing.T) {
	setup := func(t *testing.T) (path, swap string) {
		t.Helper()
		cfgDir := t.TempDir()
		userConfigDir = func() (string, error) { return cfgDir, nil }

		dir := t.TempDir()
		path = filepath.Join(dir, "draft.md")
		if err := os.WriteFile(path, []byte("en disco"), 0o644); err != nil {
			t.Fatal(err)
		}
		swap = filepath.Join(dir, ".draft.md.jw.swp")
		writer := editor.New()
		writer.Path = path
		writer.SetText("autosalvado")
		if err := writer.WriteSwap(); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(time.Second)
		if err := os.Chtimes(swap, future, future); err != nil {
			t.Fatal(err)
		}
		return path, swap
	}

	t.Run("y recovers it", func(t *testing.T) {
		path, _ := setup(t)
		a, err := NewApp(path)
		if err != nil {
			t.Fatalf("NewApp: %v", err)
		}
		if a.mode != ModeConfirm {
			t.Fatalf("mode = %v, want ModeConfirm", a.mode)
		}

		a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})

		if a.ed.Text() != "autosalvado" {
			t.Errorf("Text() = %q, want the recovered content", a.ed.Text())
		}
		if !a.ed.Modified {
			t.Error("recovered content must be marked modified")
		}
	})

	for _, key := range []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune{'n'}},
		{Type: tea.KeyEsc},
	} {
		t.Run(key.String()+" leaves it for the next start", func(t *testing.T) {
			path, _ := setup(t)
			a, err := NewApp(path)
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}

			a, _ = press(a, key)
			if a.ed.Text() != "en disco" {
				t.Errorf("Text() = %q, want the disk content untouched", a.ed.Text())
			}
			// What gets typed now autosaves without touching the swap left
			// for later.
			a = typeRunes(a, " y más")
			a = autosaveNow(a)

			next, err := NewApp(path)
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			if next.mode != ModeConfirm {
				t.Fatalf("mode on the next start = %v, want ModeConfirm", next.mode)
			}
			// The newest swap comes first: this session's. Recover it and
			// save, and the one left for later is next.
			next, _ = press(next, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			if next.ed.Text() != "en disco y más" {
				t.Fatalf("first offered %q, want this session's edits", next.ed.Text())
			}
			next = deliver(press(next, tea.KeyMsg{Type: tea.KeyCtrlS}))
			next, err = NewApp(path)
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			next, _ = press(next, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			if next.ed.Text() != "autosalvado" {
				t.Errorf("recovered %q, want the swap left for later", next.ed.Text())
			}
		})
	}
}

// d is the one answer that deletes the swap, and the panel says so.
func TestDiscardingRecoveryDeletesTheSwap(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }
	path := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(path, []byte("en disco"), 0o644); err != nil {
		t.Fatal(err)
	}
	writer := editor.New()
	writer.Path = path
	writer.SetText("autosalvado")
	if err := writer.WriteSwap(); err != nil {
		t.Fatal(err)
	}

	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	a.w, a.h = 80, 24
	if view := ansi.Strip(a.View()); !strings.Contains(view, "d discard") {
		t.Errorf("the recovery panel does not offer discard:\n%s", view)
	}
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})

	if a.mode != ModeWrite || a.ed.Text() != "en disco" {
		t.Errorf("mode = %v, Text() = %q; want ModeWrite and the disk content", a.mode, a.ed.Text())
	}
	if next, _ := NewApp(path); next.mode == ModeConfirm {
		t.Error("a discarded swap was offered again")
	}
}

// d means nothing on an ordinary yes/no question.
func TestDOnAYesNoQuestionDoesNothing(t *testing.T) {
	a := testApp(t)
	a = typeRunes(a, "texto")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlN})
	if a.mode != ModeConfirm {
		t.Fatalf("mode = %v, want ModeConfirm", a.mode)
	}
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	if a.mode != ModeConfirm || a.ed.Text() != "texto" {
		t.Errorf("mode = %v, Text() = %q; want the question still open", a.mode, a.ed.Text())
	}
}

// An unnamed document autosaves too, into justwrite's config directory.
func TestAutosaveCoversAnUnnamedDocument(t *testing.T) {
	a := testApp(t)
	a = typeRunes(a, "sin nombre")
	a = autosaveNow(a)

	dir, err := appFile("unnamed")
	if err != nil {
		t.Fatal(err)
	}
	swaps, _ := filepath.Glob(filepath.Join(dir, "*.jw.swp"))
	if len(swaps) != 1 {
		t.Fatalf("unnamed swaps = %v, want one", swaps)
	}
	if b, _ := os.ReadFile(swaps[0]); !strings.HasSuffix(string(b), "\nsin nombre") {
		t.Errorf("unnamed swap = %q, want the typed text", b)
	}
}

// Text typed into an unnamed document survives a crash: the next start offers
// it, and recovering it asks for a name.
func TestAnUnnamedDocumentIsRecoveredAfterACrash(t *testing.T) {
	a := testApp(t)
	a = typeRunes(a, "sin nombre")
	a = autosaveNow(a)

	// While this session runs its swap is its own, not a crash to recover.
	if next, _ := NewApp(""); next.mode == ModeConfirm {
		t.Fatal("a running session's swap was offered")
	}

	// The process dies without saving: its swap now names a pid that is gone.
	dir, _ := appFile("unnamed")
	swaps, _ := filepath.Glob(filepath.Join(dir, "*.jw.swp"))
	if len(swaps) != 1 {
		t.Fatalf("unnamed swaps = %v, want one", swaps)
	}
	_, rest, _ := strings.Cut(filepath.Base(swaps[0]), "-")
	if err := os.Rename(swaps[0], filepath.Join(dir, fmt.Sprintf("%d-%s", 1<<30, rest))); err != nil {
		t.Fatal(err)
	}

	next, err := NewApp("")
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	if next.mode != ModeConfirm {
		t.Fatalf("mode = %v, want the recovery prompt", next.mode)
	}
	next, _ = press(next, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if next.ed.Text() != "sin nombre" || !next.ed.Modified {
		t.Errorf("Text() = %q, Modified = %v; want the recovered text, unsaved", next.ed.Text(), next.ed.Modified)
	}
	if next.mode != ModeSaveAs {
		t.Errorf("mode = %v, want save-as to name it", next.mode)
	}
}

// A save has nothing left to recover from, so it clears the swap it leaves
// behind while editing.
func TestSavingRemovesTheSwap(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	path := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(path, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	swap := filepath.Join(filepath.Dir(path), ".draft.md.jw.swp")

	a = typeRunes(a, " mundo")
	if err := a.ed.WriteSwap(); err != nil {
		t.Fatal(err)
	}

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	if _, err := os.Stat(swap); !os.IsNotExist(err) {
		t.Error("a clean save should have removed the swap")
	}
}

// Only a real crash should leave a swap behind — any controlled exit,
// declined or not, has already run the cleanup a crash never gets to.
func TestQuittingRemovesTheSwap(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	path := filepath.Join(t.TempDir(), "draft.md")
	if err := os.WriteFile(path, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	swap := filepath.Join(filepath.Dir(path), ".draft.md.jw.swp")

	a = typeRunes(a, " mundo")
	if err := a.ed.WriteSwap(); err != nil {
		t.Fatal(err)
	}

	a, cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlQ})
	if a.mode != ModeConfirm {
		t.Fatalf("mode = %v, want ModeConfirm (there are unsaved changes)", a.mode)
	}
	a, cmd = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if !isQuit(cmd) {
		t.Fatal("y did not quit")
	}

	if _, err := os.Stat(swap); !os.IsNotExist(err) {
		t.Error("quitting should have removed the swap")
	}
}

// A row of wide characters used to be laid out by rune count, so 60 CJK
// characters on a 72-cell page rendered 120 cells wide and the terminal
// re-wrapped it. Every rendered row has to fit the page, in cells.
func TestPageRowsFitTheTextWidthInCells(t *testing.T) {
	for name, text := range map[string]string{
		"cjk":       strings.Repeat("你好世界", 30),
		"emoji":     strings.Repeat("😀", 100),
		"combining": strings.Repeat("é", 200),
	} {
		t.Run(name, func(t *testing.T) {
			a := testApp(t)
			a.ed.SetText(text)

			limit := (a.w-a.textWidth())/2 + a.textWidth() + 1 // +1: the cursor cell past the end
			for i, row := range a.page() {
				if w := ansi.StringWidth(row); w > limit {
					t.Errorf("row %d is %d cells wide, limit %d", i, w, limit)
				}
			}
		})
	}
}

// Rendering reads the scroll offset and never writes it: the offset follows
// the cursor in Update, so drawing the same state twice cannot move the page.
func TestViewDoesNotScroll(t *testing.T) {
	a := testApp(t)
	a.ed.SetText(longDocument())
	a.ed.SetCursor(len(a.ed.Runes()))

	if a.ed.Scroll != 0 {
		t.Fatalf("scroll %d before any Update, want 0", a.ed.Scroll)
	}
	a.View()
	if a.ed.Scroll != 0 {
		t.Errorf("View moved the scroll to %d", a.ed.Scroll)
	}

	next, _ := a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	a = next.(App)
	if a.ed.Scroll == 0 {
		t.Error("Update left the cursor at the end of a long document off screen")
	}
}

// The document keeps its tab bytes; the page draws them as spaces to the next
// tab stop, so a tab neither disappears nor spills past the text width.
func TestPageExpandsTabs(t *testing.T) {
	a := testApp(t)
	a.ed.SetText("a\tb\tc")
	a.ed.SetCursor(0)

	row := strings.TrimLeft(ansi.Strip(a.page()[0]), " ")
	if want := "a   b   c"; !strings.HasPrefix(row, want) {
		t.Errorf("row %q, want it to start with %q", row, want)
	}
	if got := string(a.ed.Runes()); got != "a\tb\tc" {
		t.Errorf("rendering changed the document to %q", got)
	}
}

// Opening the dialog lists the directory once its read reports back through
// Update, and hides the binary files once the sniff does.
func TestOpenDialogHidesBinariesOnceSniffed(t *testing.T) {
	a := testApp(t)
	a.ed.Path = filepath.Join(sampleDir(t), "alpha.md")

	cmd := a.openDialog()
	next, cmd := a.Update(cmd())
	a = next.(App)
	if !strings.Contains(strings.Join(names(&a.exp), " "), "imagen.png") {
		t.Fatalf("the listing should be up before the sniff runs: %v", names(&a.exp))
	}

	a = deliver(a, cmd)

	if got := strings.Join(names(&a.exp), " "); strings.Contains(got, "imagen.png") {
		t.Errorf("imagen.png still listed after the sniff: %s", got)
	}
}

// Reloading throws the local edits away, and their autosaved copy with them:
// left on disk it would be offered for recovery after the next crash.
func TestConflictReloadRemovesTheSwap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")
	if err := a.ed.WriteSwap(); err != nil {
		t.Fatal(err)
	}
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))

	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}))

	swap := filepath.Join(filepath.Dir(path), ".nota.md.jw.swp")
	if _, err := os.Stat(swap); err == nil {
		t.Error("the discarded edits' swap is still on disk")
	}
}

// UTF-16 text is refused on every way into the editor: the command line, the
// open dialog and the recent list. ASCII-only UTF-16LE without a BOM is full
// of NULs; with one, its first bytes are not UTF-8.
func TestUTF16IsRefusedOnEveryOpenPath(t *testing.T) {
	for name, content := range map[string]string{
		"no BOM": "h\x00o\x00l\x00a\x00",
		"BOM":    "\xff\xfeh\x00o\x00l\x00a\x00",
	} {
		t.Run(name, func(t *testing.T) {
			cfgDir := t.TempDir()
			userConfigDir = func() (string, error) { return cfgDir, nil }
			dir := t.TempDir()
			path := filepath.Join(dir, "utf16.txt")
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			if _, err := NewApp(path); err == nil {
				t.Error("command line: NewApp opened UTF-16 text")
			}

			refused := func(t *testing.T, a App, where string) {
				t.Helper()
				if !a.statusErr || a.ed.Path == path || a.ed.Text() != "lo de antes" {
					t.Errorf("%s: statusErr = %v, Path = %q, Text() = %q; want an error and the old document",
						where, a.statusErr, a.ed.Path, a.ed.Text())
				}
			}

			a := testApp(t)
			a.ed.SetText("lo de antes")
			a.mode = ModeOpen
			refreshNow(&a.exp, dir, "utf16.txt")
			a = deliver(press(a, tea.KeyMsg{Type: tea.KeyEnter}))
			refused(t, a, "open dialog")

			a = testApp(t)
			a.ed.SetText("lo de antes")
			a.st.Documents = map[string]docState{path: {Opened: time.Now()}}
			a.mode = ModeOpen
			a.exp.refreshRecent(recentEntries(a.st))
			a = deliver(press(a, tea.KeyMsg{Type: tea.KeyEnter}))
			refused(t, a, "recent list")
		})
	}
}

// New document, opening another file and quitting all discard the same way:
// once the user confirms, the autosave of the edits goes too.
func TestEveryConfirmedDiscardRemovesTheSwap(t *testing.T) {
	for name, discard := range map[string]func(t *testing.T, a App, other string) App{
		"ctrl+n": func(t *testing.T, a App, _ string) App {
			a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlN})
			a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			return a
		},
		"ctrl+q": func(t *testing.T, a App, _ string) App {
			a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlQ})
			a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			return a
		},
		"open": func(t *testing.T, a App, other string) App {
			a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlO})
			a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
			refreshNow(&a.exp, filepath.Dir(other), filepath.Base(other))
			a = deliver(press(a, tea.KeyMsg{Type: tea.KeyEnter}))
			if a.ed.Path != other {
				t.Fatalf("Path = %q, want %q opened", a.ed.Path, other)
			}
			return a
		},
	} {
		t.Run(name, func(t *testing.T) {
			cfgDir := t.TempDir()
			userConfigDir = func() (string, error) { return cfgDir, nil }
			dir := t.TempDir()
			path, other := filepath.Join(dir, "draft.md"), filepath.Join(dir, "otro.md")
			for _, p := range []string{path, other} {
				if err := os.WriteFile(p, []byte("hola"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			a, err := NewApp(path)
			if err != nil {
				t.Fatalf("NewApp: %v", err)
			}
			a = typeRunes(a, " mundo")
			a = autosaveNow(a)
			swap := filepath.Join(dir, ".draft.md.jw.swp")
			if _, err := os.Stat(swap); err != nil {
				t.Fatalf("no swap to discard: %v", err)
			}

			discard(t, a, other)

			if _, err := os.Stat(swap); !os.IsNotExist(err) {
				t.Errorf("the swap is still there after a confirmed discard")
			}
		})
	}
}

// Opening a file that turns out to be unreadable replaces nothing, so the
// current document keeps its edits and its swap.
func TestAFailedOpenKeepsTheSwap(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }
	dir := t.TempDir()
	path, bad := filepath.Join(dir, "draft.md"), filepath.Join(dir, "binario.txt")
	if err := os.WriteFile(path, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("a\x00b"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := NewApp(path)
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	a = typeRunes(a, " mundo")
	a = autosaveNow(a)

	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlO})
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	refreshNow(&a.exp, dir, "binario.txt")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyEnter})

	if a.ed.Path != path || a.ed.Text() != "hola mundo" {
		t.Errorf("Path = %q, Text() = %q; want the document untouched", a.ed.Path, a.ed.Text())
	}
	if _, err := os.Stat(filepath.Join(dir, ".draft.md.jw.swp")); err != nil {
		t.Errorf("the swap is gone after a failed open: %v", err)
	}
}

// autosaveNow ticks autosave until the text counts as idle, which is when a
// changed document gets its swap written.
func autosaveNow(a App) App {
	for range autosaveIdle + 1 {
		m, _ := a.Update(autosaveTick{})
		a = m.(App)
	}
	return a
}

// Typing without a pause for a minute writes the swap at most every
// autosaveMax ticks, not on every tick.
func TestAutosaveWritesRarelyWhileTyping(t *testing.T) {
	a := testApp(t)
	writes, last := 0, a.swapEdits
	for range 60 { // a minute of one-second ticks, a keystroke in each
		a = typeRunes(a, "x")
		m, _ := a.Update(autosaveTick{})
		a = m.(App)
		if a.swapEdits != last {
			writes, last = writes+1, a.swapEdits
		}
	}
	if writes < 1 || writes > 60/autosaveMax {
		t.Errorf("%d swap writes in a minute of typing, want 1 to %d", writes, 60/autosaveMax)
	}
}

// Once typing stops the swap catches up within autosaveIdle ticks, once: a
// text that does not change is not written again.
func TestAutosaveWritesOnceTypingPauses(t *testing.T) {
	a := testApp(t)
	a = typeRunes(a, "hola")
	writes, last := 0, a.swapEdits
	for range 20 {
		m, _ := a.Update(autosaveTick{})
		a = m.(App)
		if a.swapEdits != last {
			writes, last = writes+1, a.swapEdits
		}
	}
	if writes != 1 {
		t.Errorf("%d swap writes over 20 idle ticks, want exactly 1", writes)
	}
}

// An autosave that fails says so on the bar instead of failing every tick in
// silence.
func TestAutosaveFailureIsShown(t *testing.T) {
	a := testApp(t)
	blocker := filepath.Join(t.TempDir(), "un-archivo")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a.ed.UnnamedSwapDir = filepath.Join(blocker, "unnamed") // a directory under a file
	a = typeRunes(a, "hola")
	a = autosaveNow(a)

	if !a.statusErr || !strings.Contains(a.status, "autosave") {
		t.Errorf("status = %q, statusErr = %v; want the autosave error shown", a.status, a.statusErr)
	}
}

// Opening a document another justwrite has open warns on the bar, and the
// first one's swap survives this one's quit.
func TestASecondInstanceIsWarned(t *testing.T) {
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }
	dir := t.TempDir()
	path := filepath.Join(dir, "draft.md")
	if err := os.WriteFile(path, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The first justwrite: it has the lock and an autosave of its edits.
	first, err := NewApp(path)
	if err != nil {
		t.Fatal(err)
	}
	first = typeRunes(first, ", del primero")
	first = autosaveNow(first)
	// Hand its lock to another running process, as if it lived elsewhere.
	locks, _ := filepath.Glob(filepath.Join(first.ed.LockDir, "*.lock"))
	if len(locks) != 1 {
		t.Fatalf("locks = %v, want the first instance's", locks)
	}
	if err := os.WriteFile(locks[0], []byte(strconv.Itoa(os.Getppid())), 0o600); err != nil {
		t.Fatal(err)
	}

	second, err := NewApp(path)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := second.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	second = m.(App)
	if !second.statusErr || !strings.Contains(second.status, "another justwrite") {
		t.Errorf("status = %q, want the warning", second.status)
	}
	second, _ = press(second, tea.KeyMsg{Type: tea.KeyCtrlQ})

	if _, err := os.Stat(filepath.Join(dir, ".draft.md.jw.swp")); err != nil {
		t.Errorf("the first instance's swap is gone: %v", err)
	}
}

// A directory whose read never returns leaves the dialog working: Update
// returns at once, ../ is there to back out through, and the footer says
// the read is still going.
func TestAHungDirectoryKeepsTheDialogResponsive(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	readDir = func(string) ([]os.DirEntry, error) { <-release; return nil, nil }
	defer func() { readDir = os.ReadDir }()

	a := testApp(t)
	a.ed.Path = filepath.Join(t.TempDir(), "nota.md")
	done := make(chan App)
	go func() {
		a, _ := press(a, tea.KeyMsg{Type: tea.KeyCtrlO}) // returns the read, not run
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyDown})
		done <- a
	}()
	select {
	case a = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Update blocked on the directory read")
	}
	if a.mode != ModeOpen || a.exp.footer() != "reading…" {
		t.Errorf("mode %v, footer %q; want the open dialog, reading", a.mode, a.exp.footer())
	}
	if it, ok := a.exp.selected(); !ok || !it.isUp {
		t.Errorf("selected %+v, want ../ to back out through", it)
	}
}

// deliver runs cmd the way the program would and hands Update what the
// disk reads in it report, batches unpacked, then what those return in turn.
// Other messages are dropped: a status-clearing tick would erase what the
// test is about to look at.
func deliver(a App, cmd tea.Cmd) App {
	if cmd == nil {
		return a
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			a = deliver(a, c)
		}
	case listed, recentListed, sniffed, opened, saved:
		m, next := a.Update(msg)
		a = deliver(m.(App), next)
	}
	return a
}

// The recent list checks each file off the UI thread too: ctrl+r returns at
// once, and the list fills in when the check reports back.
func TestTheRecentListIsCheckedOffTheUIThread(t *testing.T) {
	dir := t.TempDir()
	doc := filepath.Join(dir, "nota.md")
	if err := os.WriteFile(doc, []byte("hola"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := testApp(t)
	a.st.record(doc, 0)
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlO})
	a = deliver(a, refreshNow(&a.exp, dir, ""))

	a, cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlR})
	if !a.exp.recent || len(a.exp.shown) != 0 || a.exp.footer() != "reading…" {
		t.Fatalf("before the check: recent %v, shown %v, footer %q", a.exp.recent, names(&a.exp), a.exp.footer())
	}
	a = deliver(a, cmd)
	if got := names(&a.exp); len(got) != 1 || got[0] != doc {
		t.Errorf("recent list = %v, want [%s]", got, doc)
	}
}

// A file whose read never returns leaves the editor working, and esc calls
// the open off: when the read does return, nothing changes.
func TestAHungFileKeepsTheEditorResponsive(t *testing.T) {
	release := make(chan struct{})
	readDoc = func(p string) editor.Opened { <-release; return editor.ReadDoc(p) }
	defer func() { readDoc = editor.ReadDoc }()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lento.md"), []byte("tarde"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := testApp(t)
	a.ed.SetText("lo de antes")
	a.ed.Modified = false
	a.mode = ModeOpen
	refreshNow(&a.exp, dir, "lento.md")

	done := make(chan App)
	var read tea.Cmd
	go func() {
		a, cmd := press(a, tea.KeyMsg{Type: tea.KeyEnter})
		read = cmd
		a, _ = press(a, tea.KeyMsg{Type: tea.KeyEsc})
		done <- a
	}()
	select {
	case a = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Update blocked on the file read")
	}
	close(release)
	a = deliver(a, read)
	if a.mode != ModeWrite || a.ed.Text() != "lo de antes" {
		t.Errorf("mode %v, text %q; want the old document, the open called off", a.mode, a.ed.Text())
	}
}

// Text typed while a reload is in flight is not thrown away under the user.
func TestTypingDuringAReloadKeepsTheText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := touchExternally(t, testApp(t), path, "changed elsewhere")
	a = typeRunes(a, " editado")
	a = deliver(press(a, tea.KeyMsg{Type: tea.KeyCtrlS}))
	a, reload := press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	a = typeRunes(a, " y más")
	a = deliver(a, reload)

	if got := a.ed.Text(); got != "original editado y más" || !a.statusErr {
		t.Errorf("Text() = %q, statusErr = %v; want the typing kept and the reload refused", got, a.statusErr)
	}
}

// hangSaves makes every save wait for release, like a disk that stopped
// answering, and returns release.
func hangSaves(t *testing.T) chan struct{} {
	release := make(chan struct{})
	writeSave = func(s editor.Saving) editor.Saving { <-release; return editor.WriteSave(s) }
	t.Cleanup(func() { writeSave = editor.WriteSave })
	return release
}

// A save that never returns leaves the editor working. What is typed while it
// runs stays unsaved, with its autosave, once the save lands.
func TestTypingDuringASaveStaysUnsaved(t *testing.T) {
	release := hangSaves(t)
	path := filepath.Join(t.TempDir(), "nota.md")
	a := testApp(t)
	a.ed.Path = path
	a = typeRunes(a, "hola")

	done := make(chan App)
	var save tea.Cmd
	go func() {
		a, cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlS})
		save = cmd
		done <- typeRunes(a, " mundo")
	}()
	select {
	case a = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Update blocked on the save")
	}
	a, again := press(a, tea.KeyMsg{Type: tea.KeyCtrlS})
	runCmd(again)
	if a.status != "still saving" {
		t.Errorf("a second ctrl+s: status %q, want still saving", a.status)
	}
	a = autosaveNow(a)

	close(release)
	a = deliver(a, save)
	if b, _ := os.ReadFile(path); string(b) != "hola" {
		t.Errorf("file = %q, want the text as it was at ctrl+s", b)
	}
	if !a.ed.Modified || a.status != "saved" {
		t.Errorf("Modified %v, status %q; want saved, with the later typing still unsaved", a.ed.Modified, a.status)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), ".nota.md.jw.swp")); err != nil {
		t.Errorf("the autosave of the later typing is gone: %v", err)
	}
}

// A save that lands after its document was discarded leaves the new one
// alone.
func TestASaveOfADiscardedDocumentIsNotTakenIn(t *testing.T) {
	release := hangSaves(t)
	a := testApp(t)
	a.ed.Path = filepath.Join(t.TempDir(), "nota.md")
	a = typeRunes(a, "hola")
	a, save := press(a, tea.KeyMsg{Type: tea.KeyCtrlS})
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlN})
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})

	close(release)
	a = deliver(a, save)
	if a.ed.Path != "" || a.ed.Modified || a.status == "saved" {
		t.Errorf("Path %q, Modified %v, status %q; want the new empty document untouched", a.ed.Path, a.ed.Modified, a.status)
	}
}

// Quitting while a save runs asks first, whether or not anything is unsaved.
func TestQuittingDuringASaveAsks(t *testing.T) {
	release := hangSaves(t)
	defer close(release)
	a := testApp(t)
	a.ed.Path = filepath.Join(t.TempDir(), "nota.md")
	a, _ = press(a, tea.KeyMsg{Type: tea.KeyCtrlS}) // unmodified, still written
	a, cmd := press(a, tea.KeyMsg{Type: tea.KeyCtrlQ})

	if isQuit(cmd) || a.mode != ModeConfirm || !strings.Contains(a.confirm.message, "still saving") {
		t.Fatalf("mode %v, message %q; want the question first", a.mode, a.confirm.message)
	}
	_, cmd = press(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if !isQuit(cmd) {
		t.Error("y did not quit")
	}
}
