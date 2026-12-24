package editor

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSaveWritesTheDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	e := New()
	e.SetText("hola")
	e.Path = path
	e.Modified = true

	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if b, err := os.ReadFile(path); err != nil || string(b) != "hola" {
		t.Errorf("file is %q (%v), want %q", b, err, "hola")
	}
	if e.Modified {
		t.Error("the document is still marked modified after a good save")
	}
	// The write goes through a temporary file; leaving it behind would litter
	// the writing directory with stray files on every ctrl+s.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("directory has %d entries after save, want 1 (the temp file was left behind)", len(entries))
	}
}

// apply() used to mark the document modified unconditionally, so undoing
// back to exactly what is on disk still showed the * and still asked
// "discard changes?" on quit.
func TestUndoBackToSavedStateClearsModified(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	e := New()
	e.SetText("hola")
	e.Path = path
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	e.InsertRune('!')
	if !e.Modified {
		t.Fatal("typing did not mark the document modified")
	}

	e.Undo()

	if e.Modified {
		t.Error("undoing back to the saved text left the modified marker on")
	}
	if got := e.Text(); got != "hola" {
		t.Errorf("Text() = %q, want %q", got, "hola")
	}
}

// A diverged history can return to the same undo depth as the save without
// returning to the same content: undo twice, then start a different edit —
// undoing that lands one op deep either way. Comparing which edit is on top,
// not how many are, is what keeps that from reading as "not modified."
func TestDivergedHistoryAtTheSameDepthIsStillModified(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	e := New()
	e.InsertString("a")
	e.Path = path
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	e.InsertString("b") // depth 2: "ab"
	e.Undo()            // depth 1: "a" — back to the saved text
	if e.Modified {
		t.Fatal("undoing back to the saved text should have cleared Modified")
	}

	e.Undo()            // depth 0: ""
	e.InsertString("c") // a new branch, also depth 1, but "c" was never saved
	e.InsertString("d") // depth 2: "cd"
	e.Undo()            // depth 1 again: "c"

	if got := e.Text(); got != "c" {
		t.Fatalf("Text() = %q, want %q (test setup check)", got, "c")
	}
	if !e.Modified {
		t.Error("same undo depth as the save on a different branch, but text is \"c\" not \"a\" — should still be modified")
	}
}

// Save() draws its temporary name from os.CreateTemp, so a file that happens
// to already be named <doc>.tmp must not be mistaken for it and destroyed.
func TestSaveDoesNotClobberAPreexistingTmpFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	foreign := path + ".tmp"
	if err := os.WriteFile(foreign, []byte("no me toques"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	e.SetText("hola")
	e.Path = path
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if b, err := os.ReadFile(foreign); err != nil || string(b) != "no me toques" {
		t.Errorf("the pre-existing .tmp file is %q (%v), want it untouched", b, err)
	}
}

// A document opened at a stricter mode than 0644 — a private journal at 0600,
// say — must not come back looser just because it went through Save().
func TestSavePreservesFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows file modes don't distinguish 0600 from 0644")
	}

	path := filepath.Join(t.TempDir(), "privado.md")
	if err := os.WriteFile(path, []byte("secreto"), 0o600); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	e.InsertString(" nuevo")
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want 0600", got)
	}
}

// Save must not clobber a file that changed on disk after it was opened —
// another editor, a sync client, another justwrite instance.
func TestSaveRefusesAfterAnExternalChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	e.InsertString(" editado")

	// Something else touched the file after it was opened here. Chtimes
	// rather than a second WriteFile: a filesystem's mtime resolution can be
	// coarser than how fast two writes in a test run apart.
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}

	if err := e.Save(); !errors.Is(err, ErrExternalChange) {
		t.Fatalf("Save() = %v, want ErrExternalChange", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "original" {
		t.Errorf("the file on disk changed to %q, want it left alone", b)
	}
}

// The ordinary path — open a file, edit it, save it, nothing else touches it
// — must not be affected by the guard against everything else.
// touch -r, a sync client or a coarse filesystem can keep the mtime while the
// content changes; same size too, here. Save still sees the change.
func TestSaveSeesAChangeThatKeptTheMtimeAndSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	if err := e.Load(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("ORIGINAL"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	e.InsertString(" editado")

	if err := e.Save(); !errors.Is(err, ErrExternalChange) {
		t.Fatalf("Save = %v, want ErrExternalChange", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "ORIGINAL" {
		t.Errorf("file = %q, want the external change left alone", b)
	}
}

// The last check runs after the temp file is written, right before the
// rename; when it fails nothing at the path changes and no temp is left.
func TestAtomicWriteStopsWhenTheLastCheckFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	if err := os.WriteFile(path, []byte("de otro"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := atomicWrite(path, "mío", 0o644, true, func() error { return ErrExternalChange })
	if !errors.Is(err, ErrExternalChange) {
		t.Fatalf("atomicWrite = %v, want ErrExternalChange", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "de otro" {
		t.Errorf("file = %q, want it untouched", b)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("%d entries in the directory, want only the file", len(entries))
	}
}

func TestSaveSucceedsWithoutAnExternalChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	e.InsertString(" editado")

	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "original editado" {
		t.Errorf("file = %q, want %q", b, "original editado")
	}
}

// ForceSave is the "overwrite anyway" choice: it writes through the conflict
// Save just refused.
func TestForceSaveOverwritesDespiteAnExternalChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	e.InsertString(" editado")

	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}

	if err := e.ForceSave(); err != nil {
		t.Fatalf("ForceSave: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "original editado" {
		t.Errorf("file = %q, want %q", b, "original editado")
	}

	// The just-written state becomes the new baseline — saving again right
	// after must not immediately refuse itself.
	if err := e.Save(); err != nil {
		t.Errorf("Save() after ForceSave = %v, want nil", err)
	}
}

// Reloading after a conflict picks up the change and clears it — Save
// works normally again once the document matches what is on disk.
func TestReloadClearsTheConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}

	future := time.Now().Add(time.Hour)
	if err := os.WriteFile(path, []byte("changed elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}

	if err := e.Load(path); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := e.Text(); got != "changed elsewhere" {
		t.Fatalf("Text() = %q, want the reloaded content", got)
	}
	if err := e.Save(); err != nil {
		t.Errorf("Save() after reload = %v, want nil", err)
	}
}

// The save is atomic, so a write that cannot complete leaves the previous
// draft intact rather than a truncated file.
func TestAFailedSaveLeavesTheOriginalAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	if err := os.WriteFile(path, []byte("el borrador bueno"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	e.SetText("texto nuevo")
	e.Path = path
	e.Modified = true

	// Renaming onto a directory fails on every platform.
	blocked := filepath.Join(dir, "sub")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	e.Path = blocked

	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	// ForceSave, not Save: this is exercising the write failing, which has
	// nothing to do with ErrExternalChange — Save would also (correctly)
	// refuse here, but for the unrelated reason that blocked was never
	// loaded, muddying what this test is actually checking.
	if err := e.ForceSave(); err == nil {
		t.Fatal("saving onto a directory should fail")
	}
	if e.Modified != true {
		t.Error("a failed save cleared the modified flag, so the user would think it saved")
	}
	if b, _ := os.ReadFile(path); string(b) != "el borrador bueno" {
		t.Errorf("the original file changed: %q", b)
	}
	after, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Errorf("directory has %d entries after a failed save, want %d (the temp file was left behind)", len(after), len(before))
	}
}

// SaveAs onto the file that is already open is a save, with Save's check for
// an external change; only a different file skips it.
func TestSaveAsOntoTheOpenFileChecksForAnExternalChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.WriteFile(path, []byte("changed elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	e.InsertString(" editado")

	// Another spelling of the same path is still the same file.
	other := filepath.Join(filepath.Dir(path), ".", "nota.md")
	if err := e.SaveAs(other); !errors.Is(err, ErrExternalChange) {
		t.Fatalf("SaveAs onto the open file = %v, want ErrExternalChange", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "changed elsewhere" {
		t.Errorf("file = %q, want the external change left alone", b)
	}
}

func TestSaveAsKeepsTheOldNameWhenItFails(t *testing.T) {
	e := New()
	e.SetText("texto")
	e.Path = "original.md"

	err := e.SaveAs(filepath.Join(t.TempDir(), "no-existe", "x.md"))

	if err == nil {
		t.Fatal("saving into a missing directory should fail")
	}
	if e.Path != "original.md" {
		t.Errorf("Path = %q, want the previous name back", e.Path)
	}
}

// Naming a file that does not exist yet is how you start a document: the name
// has to stick, or ctrl+s would ask for it again.
func TestLoadingAMissingFileKeepsTheName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "todavia-no.md")
	e := New()

	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}

	if e.Path != path {
		t.Errorf("Path = %q, want %q", e.Path, path)
	}
	if e.Text() != "" || e.Modified {
		t.Errorf("document is %q (modified=%v), want empty and clean", e.Text(), e.Modified)
	}
}

// Load keeps the document's bytes as LF internally, so wrapping, the cursor
// and the stats panel never see a \r sitting in the buffer as a stray glyph.
func TestLoadNormalizesCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.md")
	if err := os.WriteFile(path, []byte("uno\r\ndos\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := e.Text(); got != "uno\ndos\n" {
		t.Errorf("Text() = %q, want %q", got, "uno\ndos\n")
	}

	// The stats panel counted a \r as a character on every line before this
	// fix; with the buffer normalized there is nothing left to over-count.
	lf := New()
	lf.SetText("uno\ndos\n")
	if got, want := e.CharCount(), lf.CharCount(); got != want {
		t.Errorf("CharCount() = %d, want %d (same as the LF-only equivalent)", got, want)
	}
}

// A file that came in as CRLF must go back out as CRLF, unmodified, or a
// Windows collaborator sees every line flagged as changed by their VCS.
func TestSaveRoundTripsCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.md")
	original := []byte("uno\r\ndos\r\n")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Errorf("file is %q, want it unchanged at %q", got, original)
	}
}

// The reverse must hold too: an LF file stays LF, never picking up a \r it
// never had.
func TestSaveRoundTripsLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unix.md")
	original := []byte("uno\ndos\n")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(original) {
		t.Errorf("file is %q, want it unchanged at %q", got, original)
	}
}

// A document that never went through Load — started fresh with ctrl+n — has
// no CRLF history to preserve, so it saves as LF.
func TestNewDocumentSavesWithLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nuevo.md")
	e := New()
	e.SetText("uno\ndos\n")
	e.Path = path

	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte("\r")) {
		t.Errorf("file is %q, want no CR", got)
	}
}

// A file that mixes \r\n and bare \n has no single correct answer, so the
// policy is: any \r\n found at all means the whole document saves as CRLF.
func TestMixedLineEndingsPickCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mixto.md")
	if err := os.WriteFile(path, []byte("uno\r\ndos\nzz\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "uno\r\ndos\r\nzz\r\n"; string(got) != want {
		t.Errorf("file is %q, want %q", got, want)
	}
}

func TestLoadReportsRealErrors(t *testing.T) {
	e := New()

	if err := e.Load(t.TempDir()); err == nil {
		t.Error("opening a directory should be an error, not an empty document")
	}
}

// A file over the cap is refused from its size alone, before anything is
// read: the file here is sparse, so reading it would allocate the whole cap.
func TestLoadRefusesAnOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "enorme.txt")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxFileSize + 1); err != nil {
		t.Fatal(err)
	}
	f.Close()

	e := New()
	if err := e.Load(path); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Load = %v, want ErrTooLarge", err)
	}
}

// NUL bytes mean a binary or UTF-16 text, both valid UTF-8 as far as
// utf8.Valid can tell, and both mangled by the next save.
func TestLoadRefusesNULBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "utf16.txt")
	if err := os.WriteFile(path, []byte("h\x00o\x00l\x00a\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	if err := e.Load(path); !errors.Is(err, ErrBinary) {
		t.Errorf("Load = %v, want ErrBinary", err)
	}
}

func TestIsBinary(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		name    string
		content []byte
		want    bool
	}{
		{"plain text", []byte("hola"), false},
		{"utf-8 with accents is text", []byte("el niño escribió"), false},
		{"empty file", []byte{}, false},
		{"a NUL byte means binary", []byte("\x89PNG\x00\x1a"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(dir, c.name)
			if err := os.WriteFile(path, c.content, 0o644); err != nil {
				t.Fatal(err)
			}

			if got := IsBinary(path); got != c.want {
				t.Errorf("IsBinary = %v, want %v", got, c.want)
			}
		})
	}
}

func TestWriteSwapCreatesADotfileBesideTheDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	e := New()
	e.Path = path
	e.SetText("borrador")

	if err := e.WriteSwap(); err != nil {
		t.Fatalf("WriteSwap: %v", err)
	}

	swap := filepath.Join(filepath.Dir(path), ".nota.md.jw.swp")
	b, err := os.ReadFile(swap)
	if err != nil {
		t.Fatalf("swap file: %v", err)
	}
	if body, ok := decodeSwap(b); !ok || body != "borrador" {
		t.Errorf("swap = %q, want %q behind a valid header", b, "borrador")
	}

	// The write goes through a temp file, same as a real save; nothing else
	// should be left behind in the directory.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("directory has %d entries after WriteSwap, want 1", len(entries))
	}
}

func TestWriteSwapIsANoOpWithoutAPath(t *testing.T) {
	e := New()
	e.SetText("sin nombre todavia")
	if err := e.WriteSwap(); err != nil {
		t.Errorf("WriteSwap on an unnamed document: %v", err)
	}
}

// Vim keeps its own swap at .name.swp beside the file. justwrite must neither
// offer it as recovered text nor delete it on save or on its way out.
func TestVimsSwapIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	if err := os.WriteFile(path, []byte("uno"), 0o644); err != nil {
		t.Fatal(err)
	}
	vim := filepath.Join(dir, ".nota.md.swp")
	if err := os.WriteFile(vim, []byte("b0VIM 9.1"), 0o600); err != nil {
		t.Fatal(err)
	}
	touchLater(t, vim) // newer than the document, as a live Vim swap is

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := e.PendingSwap(); ok {
		t.Error("PendingSwap offered Vim's swap")
	}
	e.InsertString(" dos")
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	e.RemoveSwap()
	if _, err := os.Stat(vim); err != nil {
		t.Errorf("Vim's swap is gone: %v", err)
	}
}

// Only a swap with justwrite's header and a matching checksum is offered: not
// one in an older or foreign format, nor one whose body was cut short.
func TestPendingSwapRefusesAnythingItDidNotWrite(t *testing.T) {
	good := encodeSwap("autosalvado")
	for name, content := range map[string]string{
		"no header":  "autosalvado",
		"bad sum":    swapMagic + strings.Repeat("0", 64) + "\nautosalvado",
		"truncated":  good[:len(good)-3],
		"no newline": swapMagic,
	} {
		t.Run(name, func(t *testing.T) {
			e := New()
			e.Path = filepath.Join(t.TempDir(), "nota.md")
			if err := os.WriteFile(e.swapPath(), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got, ok := e.PendingSwap(); ok {
				t.Errorf("PendingSwap offered %q", got)
			}
		})
	}
}

// A file at the swap's name that justwrite did not write survives every path
// that removes a swap: a save, RemoveSwap, and the stale-swap cleanup.
func TestAForeignFileAtTheSwapsNameIsNeverDeleted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	if err := os.WriteFile(path, []byte("uno"), 0o644); err != nil {
		t.Fatal(err)
	}
	foreign := swapFor(path)
	if err := os.WriteFile(foreign, []byte("no es mio"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour) // older than the document: "stale"
	if err := os.Chtimes(foreign, old, old); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	e.PendingSwap()
	e.InsertString(" dos")
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	e.RemoveSwap()

	if b, err := os.ReadFile(foreign); err != nil || string(b) != "no es mio" {
		t.Errorf("foreign file = %q, %v; want it untouched", b, err)
	}
}

// A swap set aside is out of autosave's way, is still offered later, and once
// recovered goes away with the next save.
func TestASwapSetAsideSurvivesUntilItIsRecoveredAndSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("en disco"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	e.Path = path
	e.SetText("para después")
	if err := e.WriteSwap(); err != nil {
		t.Fatal(err)
	}

	e = New()
	if err := e.Load(path); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.PendingSwap(); !ok {
		t.Fatal("the swap was not offered")
	}
	if err := e.SetSwapAside(); err != nil {
		t.Fatalf("SetSwapAside: %v", err)
	}
	e.InsertString(" otra cosa")
	if err := e.WriteSwap(); err != nil { // the live swap, for this session
		t.Fatal(err)
	}
	if err := e.RemoveSwap(); err != nil { // as a clean quit does
		t.Fatal(err)
	}

	e = New()
	if err := e.Load(path); err != nil {
		t.Fatal(err)
	}
	content, ok := e.PendingSwap()
	if !ok || content != "para después" {
		t.Fatalf("PendingSwap = %q, %v, want the swap set aside", content, ok)
	}
	e.RecoverSwap(content)
	if err := e.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if swaps := asideSwaps(path); len(swaps) != 0 {
		t.Errorf("after a save, swaps set aside = %v, want none", swaps)
	}
}

// An unnamed document autosaves into UnnamedSwapDir, and naming it moves the
// text to the named file and leaves nothing behind there.
func TestAnUnnamedDocumentAutosavesUntilItIsNamed(t *testing.T) {
	swaps := filepath.Join(t.TempDir(), "unnamed")
	e := New()
	e.UnnamedSwapDir = swaps
	e.SetText("sin nombre todavía")
	if err := e.WriteSwap(); err != nil {
		t.Fatalf("WriteSwap: %v", err)
	}
	b, err := os.ReadFile(e.swapPath())
	if err != nil {
		t.Fatalf("the unnamed swap: %v", err)
	}
	if body, ok := decodeSwap(b); !ok || body != "sin nombre todavía" {
		t.Errorf("unnamed swap = %q, want the text behind a valid header", b)
	}
	if filepath.Dir(e.swapPath()) != swaps {
		t.Errorf("swap at %s, want it in %s", e.swapPath(), swaps)
	}

	if err := e.SaveAs(filepath.Join(t.TempDir(), "nombrado.md")); err != nil {
		t.Fatalf("SaveAs: %v", err)
	}
	if left, _ := os.ReadDir(swaps); len(left) != 0 {
		t.Errorf("%d files left in the unnamed swap directory after naming", len(left))
	}
}

// deadPID is above every platform's pid limit, so no process ever has it.
const deadPID = 1 << 30

// An unnamed swap is offered only once the session that wrote it is gone: a
// running justwrite's, this one's included, is left alone.
func TestOnlyACrashedSessionsUnnamedSwapIsOffered(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(encodeSwap(text)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(strconv.Itoa(os.Getpid())+"-2.jw.swp", "de una sesión viva")
	write(strconv.Itoa(deadPID)+"-1.jw.swp", "la más vieja")
	write(strconv.Itoa(deadPID)+"-3.jw.swp", "de una sesión caída")

	e := New()
	e.UnnamedSwapDir = dir
	content, ok := e.PendingSwap()
	if !ok || content != "de una sesión caída" {
		t.Errorf("PendingSwap = %q, %v, want the newest crashed session's", content, ok)
	}
}

func TestRemoveSwapDeletesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	e := New()
	e.Path = path
	e.SetText("borrador")
	if err := e.WriteSwap(); err != nil {
		t.Fatal(err)
	}

	if err := e.RemoveSwap(); err != nil {
		t.Fatalf("RemoveSwap: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), ".nota.md.jw.swp")); !errors.Is(err, os.ErrNotExist) {
		t.Error("the swap file is still there")
	}

	// Neither a missing swap nor an unnamed document is an error.
	if err := e.RemoveSwap(); err != nil {
		t.Errorf("RemoveSwap with nothing to remove: %v", err)
	}
	if err := New().RemoveSwap(); err != nil {
		t.Errorf("RemoveSwap on an unnamed document: %v", err)
	}
}

// PendingSwap is what Load's caller checks afterward to decide whether to
// offer recovery: a swap newer than the document is worth having, one that
// is not is stale leftovers from before the last real save.
func TestPendingSwap(t *testing.T) {
	t.Run("newer swap is offered", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nota.md")
		if err := os.WriteFile(path, []byte("guardado"), 0o644); err != nil {
			t.Fatal(err)
		}
		touchLater(t, path)

		e := New()
		if err := e.Load(path); err != nil {
			t.Fatal(err)
		}
		e.SetText("autosalvado, más nuevo")
		if err := e.WriteSwap(); err != nil {
			t.Fatal(err)
		}
		touchLater(t, filepath.Join(filepath.Dir(path), ".nota.md.jw.swp"))

		content, ok := e.PendingSwap()
		if !ok || content != "autosalvado, más nuevo" {
			t.Errorf("PendingSwap = %q, %v, want the swap content and true", content, ok)
		}
	})

	t.Run("a swap older than the document is still offered", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nota.md")
		if err := os.WriteFile(path, []byte("guardado"), 0o644); err != nil {
			t.Fatal(err)
		}
		e := New()
		e.Path = path
		e.SetText("cambios locales")
		if err := e.WriteSwap(); err != nil {
			t.Fatal(err)
		}
		touchLater(t, path) // another program wrote the document afterwards

		content, ok := e.PendingSwap()
		if !ok || content != "cambios locales" {
			t.Errorf("PendingSwap = %q, %v, want the swap content and true", content, ok)
		}
	})

	t.Run("a swap that matches the document is removed", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nota.md")
		if err := os.WriteFile(path, []byte("uno\r\ndos"), 0o644); err != nil {
			t.Fatal(err)
		}
		e := New()
		if err := e.Load(path); err != nil {
			t.Fatal(err)
		}
		if err := e.WriteSwap(); err != nil {
			t.Fatal(err)
		}

		if _, ok := e.PendingSwap(); ok {
			t.Error("a swap identical to the document was offered")
		}
		if _, err := os.Stat(e.swapPath()); !errors.Is(err, os.ErrNotExist) {
			t.Error("a swap with nothing to recover was not removed")
		}
	})

	t.Run("a swap for a document that no longer exists is still pending", func(t *testing.T) {
		e := New()
		e.Path = filepath.Join(t.TempDir(), "borrado.md")
		e.SetText("todo lo que queda")
		if err := e.WriteSwap(); err != nil {
			t.Fatal(err)
		}

		content, ok := e.PendingSwap()
		if !ok || content != "todo lo que queda" {
			t.Errorf("PendingSwap = %q, %v, want the swap content and true", content, ok)
		}
	})

	t.Run("no swap at all", func(t *testing.T) {
		e := New()
		e.Path = filepath.Join(t.TempDir(), "nota.md")
		if _, ok := e.PendingSwap(); ok {
			t.Error("PendingSwap found something out of nothing")
		}
	})
}

// touchLater sets path's mtime one second in the future, so a following
// comparison is unambiguous on filesystems with coarse mtime resolution.
func touchLater(t *testing.T, path string) {
	t.Helper()
	future := time.Now().Add(time.Second)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverSwapReplacesTheBufferAsModified(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("en disco"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	if err := e.Load(path); err != nil {
		t.Fatal(err)
	}

	e.RecoverSwap("recuperado")

	if e.Text() != "recuperado" {
		t.Errorf("Text() = %q, want %q", e.Text(), "recuperado")
	}
	if !e.Modified {
		t.Error("a recovered buffer must be marked modified")
	}
	// SetText clears loadedModTime; a save right after recovering must not
	// mistake the untouched file on disk for an external change.
	if err := e.Save(); err != nil {
		t.Errorf("Save right after recovering: %v", err)
	}
}

// Recovered text differs from the disk however many edits are undone: undoing
// back to the empty history is the recovered buffer, not the saved file.
// Letting that read as unmodified skipped the quit prompt and then deleted the
// swap, the only remaining copy.
func TestUndoingBackToTheRecoveredTextStaysModified(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("en disco"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	if err := e.Load(path); err != nil {
		t.Fatal(err)
	}
	e.RecoverSwap("recuperado")

	e.InsertRune('x')
	e.Undo()

	if e.Text() != "recuperado" {
		t.Fatalf("Text() = %q after the undo", e.Text())
	}
	if !e.Modified {
		t.Error("the recovered text is not on disk, but the document reads as saved")
	}
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	if e.Modified {
		t.Error("a real save must still clear the marker")
	}
}

// A byte that is not UTF-8 cannot survive being a rune: it comes back as
// U+FFFD, and saving would overwrite the original with the replacement. So
// the file is refused, and left exactly as it was.
func TestLoadRefusesAFileThatIsNotUTF8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "viejo.txt")
	if err := os.WriteFile(path, []byte("caf\xe9"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := New()
	e.SetText("otro documento")
	err := e.Load(path)

	if !errors.Is(err, ErrNotUTF8) {
		t.Fatalf("Load = %v, want ErrNotUTF8", err)
	}
	if e.Text() != "otro documento" || e.Path != "" {
		t.Errorf("a refused load changed the document: %q at %q", e.Text(), e.Path)
	}
	if b, _ := os.ReadFile(path); string(b) != "caf\xe9" {
		t.Errorf("the file on disk is now %q", b)
	}
}

// Saving under a new name moves the document there. The autosaved copy of the
// old name would otherwise sit beside the old file, newer than it, and offer to
// recover text that has already been saved somewhere else.
func TestSaveAsRemovesTheOldNamesSwap(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "viejo.md")
	if err := os.WriteFile(old, []byte("uno"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	if err := e.Load(old); err != nil {
		t.Fatal(err)
	}
	e.InsertRune('x')
	if err := e.WriteSwap(); err != nil {
		t.Fatal(err)
	}

	if err := e.SaveAs(filepath.Join(dir, "nuevo.md")); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(dir, ".viejo.md.jw.swp")); err == nil {
		t.Error("the old name's swap survived Save As")
	}
}

// A Save As that fails leaves the document where it was, and so its swap.
func TestFailedSaveAsKeepsTheOldSwap(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "viejo.md")
	e := New()
	if err := e.Load(old); err != nil {
		t.Fatal(err)
	}
	e.InsertRune('x')
	if err := e.WriteSwap(); err != nil {
		t.Fatal(err)
	}

	if err := e.SaveAs(filepath.Join(dir, "no", "existe", "nuevo.md")); err == nil {
		t.Fatal("expected the save into a missing directory to fail")
	}

	if _, err := os.Stat(filepath.Join(dir, ".viejo.md.jw.swp")); err != nil {
		t.Errorf("the swap of the document still in place is gone: %v", err)
	}
}

// A document opened through a symlink is still saved to what the link points
// at; rename would otherwise replace the link itself with a regular file.
func TestSaveWritesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.md")
	link := filepath.Join(dir, "enlace.md")
	if err := os.WriteFile(target, []byte("uno"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	e := New()
	if err := e.Load(link); err != nil {
		t.Fatal(err)
	}
	e.InsertRune('x')
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced: %v, %v", info, err)
	}
	if b, _ := os.ReadFile(target); string(b) != "unox" {
		t.Errorf("target holds %q, want unox", b)
	}
}

// A swap that is a symlink is replaced rather than followed: whoever can write
// the document's directory could otherwise point it at another file and have
// autosave overwrite that file with the draft. Autosave itself keeps working.
func TestWriteSwapReplacesASymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	victim := filepath.Join(dir, "victima.txt")
	if err := os.WriteFile(victim, []byte("intacto"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	e.Path = path
	e.SetText("borrador")
	if err := os.Symlink(victim, e.swapPath()); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	if err := e.WriteSwap(); err != nil {
		t.Fatalf("WriteSwap = %v, want the draft saved", err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "intacto" {
		t.Errorf("the symlink's target holds %q, want it untouched", b)
	}
	info, err := os.Lstat(e.swapPath())
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the swap is not a regular file: %v, %v", info, err)
	}
	if b, _ := os.ReadFile(e.swapPath()); string(b) != encodeSwap("borrador") {
		t.Errorf("the swap holds %q, want the draft", b)
	}
}

// writeAtomic never writes through a link at its path: the rename replaces it.
func TestSwapWriteReplacesALinkInsteadOfFollowingIt(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victima.txt")
	sp := filepath.Join(dir, ".nota.md.jw.swp")
	if err := os.WriteFile(victim, []byte("intacto"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, sp); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}

	if err := writeAtomic(sp, encodeSwap("borrador"), 0o600, true, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "intacto" {
		t.Errorf("the link's target holds %q, want it untouched", b)
	}
	info, err := os.Lstat(sp)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("the swap is not a regular file: %v, %v", info, err)
	}
	if b, _ := os.ReadFile(sp); string(b) != encodeSwap("borrador") {
		t.Errorf("the swap holds %q", b)
	}
}

// The swap is normalised to LF on its way back in, so the recovered buffer has
// to keep the line endings the document was loaded with, or the next save
// rewrites every line of a CRLF file.
func TestRecoverSwapKeepsCRLF(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	if err := os.WriteFile(path, []byte("uno\r\ndos"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := New()
	if err := e.Load(path); err != nil {
		t.Fatal(err)
	}
	e.InsertRune('x')
	if err := e.WriteSwap(); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(swapFor(path), later, later) // newer than the document, so it is pending

	fresh := New()
	if err := fresh.Load(path); err != nil {
		t.Fatal(err)
	}
	content, ok := fresh.PendingSwap()
	if !ok {
		t.Fatal("no pending swap")
	}
	fresh.RecoverSwap(content)
	if err := fresh.Save(); err != nil {
		t.Fatal(err)
	}

	if b, _ := os.ReadFile(path); string(b) != "uno\r\ndosx" {
		t.Errorf("file = %q, want CRLF kept", b)
	}
}

// A link whose target does not exist yet, a note linked into a sync folder
// before its first save, is still a link: the save creates the target.
func TestSaveCreatesTheTargetOfADanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.md")
	link := filepath.Join(dir, "enlace.md")
	if err := os.Symlink("real.md", link); err != nil { // relative, like most links
		t.Skipf("no symlinks here: %v", err)
	}

	e := New()
	if err := e.Load(link); err != nil {
		t.Fatal(err)
	}
	e.InsertRune('x')
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced: %v, %v", info, err)
	}
	if b, _ := os.ReadFile(target); string(b) != "x" {
		t.Errorf("target holds %q, want x", b)
	}
}

// Every way of saving leaves no stale swap behind.
func TestEverySaveRemovesTheSwap(t *testing.T) {
	saves := map[string]func(e *Editor, dir string) error{
		"Save":      func(e *Editor, _ string) error { return e.Save() },
		"ForceSave": func(e *Editor, _ string) error { return e.ForceSave() },
		"SaveAs":    func(e *Editor, dir string) error { return e.SaveAs(filepath.Join(dir, "otra.md")) },
	}
	for name, save := range saves {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			e := New()
			e.Path = filepath.Join(dir, "nota.md")
			e.SetText("borrador")
			if err := e.WriteSwap(); err != nil {
				t.Fatal(err)
			}
			if err := save(e, dir); err != nil {
				t.Fatal(err)
			}
			if swaps, _ := filepath.Glob(filepath.Join(dir, ".*.swp")); len(swaps) != 0 {
				t.Errorf("swap files left after %s: %v", name, swaps)
			}
		})
	}
}
