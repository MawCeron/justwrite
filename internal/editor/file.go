package editor

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrNoPath means the document has never been named, so the caller should ask
// for a filename instead of saving.
var ErrNoPath = errors.New("the document has no filename yet")

// ErrExternalChange means the file moved on disk since it was loaded — a
// sync, another process, another justwrite — so Save refused to write
// through it. The caller decides: reload and lose local edits, overwrite
// anyway with ForceSave, or save under a different name.
var ErrExternalChange = errors.New("the file on disk has changed since it was opened")

// ErrNotUTF8 means the file holds bytes that are not UTF-8 — Latin-1 or
// Windows-1252 text, say. The buffer is runes, so opening it would turn each
// such byte into U+FFFD and the next save would write that over the original.
var ErrNotUTF8 = errors.New("the file is not valid UTF-8, so opening it would corrupt it on save")

// ErrNotRegular means path is a pipe, a device, a socket or a folder. Reading
// a FIFO blocks until something writes to it, and /dev/zero never ends.
var ErrNotRegular = errors.New("not a regular file")

// ErrBinary means the file holds NUL bytes: a binary, or UTF-16 text, neither
// of which the editor can open without mangling it on save.
var ErrBinary = errors.New("the file holds NUL bytes, so it is not plain text")

// maxFileSize is the most Load or the swap read will take in. The buffer holds
// runes, so this costs up to four times as much in memory.
// ponytail: fixed cap, make it configurable if someone edits bigger texts.
const maxFileSize = 16 << 20

// ErrTooLarge means the file is over maxFileSize.
var ErrTooLarge = errors.New("the file is larger than " + strconv.Itoa(maxFileSize>>20) + " MiB")

// readText reads path as text, refusing anything that is not a regular file
// of valid UTF-8 within maxFileSize. The type is checked before the open,
// since opening a FIFO is what blocks.
func readText(path string) ([]byte, error) {
	info, err := os.Stat(path) // follows symlinks, so a link to a file is fine
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	if info.Size() > maxFileSize {
		return nil, ErrTooLarge
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// The size can grow between the Stat and the read; the limit still holds.
	b, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	switch {
	case err != nil:
		return nil, err
	case len(b) > maxFileSize:
		return nil, ErrTooLarge
	case bytes.IndexByte(b, 0) >= 0:
		return nil, ErrBinary
	case !utf8.Valid(b):
		return nil, ErrNotUTF8
	}
	return b, nil
}

// Opened is a document as ReadDoc found it on disk, for Adopt to take in.
type Opened struct {
	Path    string
	err     error
	text    string
	crlf    bool
	modTime time.Time // zero: the file does not exist
	size    int64
	sum     [32]byte
	swap    pendingSwap
}

// pendingSwap is an autosave newer than its document, found while reading it.
type pendingSwap struct{ path, text string }

// ReadDoc does all the reading opening path needs: the file, what Save will
// compare against, and any autosave of it to offer. It touches only path's
// own directory and keeps no state, so it can run off the UI thread, where a
// dead mount stalls nothing but itself.
func ReadDoc(path string) Opened {
	o := Opened{Path: path}
	b, err := readText(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		o.err = err
		return o
	}
	if err == nil {
		o.text, o.crlf = normalizeLineEndings(string(b))
		o.sum = sha256.Sum256(b)
		if info, err := os.Stat(path); err == nil {
			o.modTime, o.size = info.ModTime(), info.Size()
		}
	}
	for _, sp := range append([]string{swapFor(path)}, asideSwaps(path)...) {
		if text, ok := pendingAt(sp, path); ok {
			o.swap.path, o.swap.text = sp, text
			break
		}
	}
	return o
}

// Adopt makes o the open document. It reads nothing of the document's, so it
// is safe on the UI thread: the only file it writes is the lock, in the
// config directory. The old document's autosaves go with it, as on ctrl+n and
// ctrl+q; it returns them for the caller to remove with RemoveSwaps, off the
// UI thread, since they sit on the old document's disk.
func (e *Editor) Adopt(o Opened) (oldSwaps []string, err error) {
	if o.err != nil {
		return nil, o.err
	}
	if !e.shared {
		oldSwaps = []string{e.recoveredSwap, e.swapPath()}
	}
	e.offeredSwap, e.recoveredSwap = "", ""
	e.SetText(o.text)
	e.crlf = o.crlf
	if o.modTime.IsZero() {
		e.cursor = 0
	}
	e.Path = o.Path
	e.Modified = false
	e.loadedModTime, e.loadedSize, e.loadedSum = o.modTime, o.size, o.sum
	e.found = o.swap
	e.lock()
	return oldSwaps, nil
}

// OfferFound is PendingSwap for a document Adopt just took in, from what
// ReadDoc found: no second trip to the disk. It answers once.
func (e *Editor) OfferFound() (content string, ok bool) {
	found := e.found
	e.found = pendingSwap{}
	if e.shared || found.path == "" {
		return "", false // the other justwrite's live swap is not a crash
	}
	e.offeredSwap = found.path
	return found.text, true
}

// RemoveSwaps deletes the given autosaves, each only if justwrite wrote it.
func RemoveSwaps(paths []string) {
	for _, sp := range paths {
		removeSwapAt(sp)
	}
}

// Load reads path into the document. A file that does not exist yet is not an
// error: the name is kept so ctrl+s saves straight to it, instead of dropping
// the name and asking again for something the user already typed. It is
// ReadDoc and Adopt in one go, for when blocking is fine: at startup, before
// there is an interface to freeze.
func (e *Editor) Load(path string) error {
	old, err := e.Adopt(ReadDoc(path))
	RemoveSwaps(old)
	return err
}

// changedOnDisk reports whether the file at path differs from what was last
// loaded or saved there: modTime, size and sum, with the zero time standing
// for "did not exist". A different mtime or size settles it; when both match,
// the content is compared, since either can be kept while it changes.
func changedOnDisk(path string, modTime time.Time, size int64, sum [32]byte) bool {
	info, err := os.Stat(path)
	if err != nil {
		return !modTime.IsZero()
	}
	if !info.ModTime().Equal(modTime) || info.Size() != size {
		return true
	}
	b, err := os.ReadFile(path)
	return err != nil || sha256.Sum256(b) != sum
}

// normalizeLineEndings converts CRLF (and a stray lone CR) to LF for the
// in-memory buffer, and reports whether the file used CRLF at all. A file
// that mixes endings is treated as CRLF — once any \r\n is present, saving
// should not guess a third convention.
func normalizeLineEndings(s string) (text string, crlf bool) {
	crlf = strings.Contains(s, "\r\n")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s, crlf
}

// Save writes the document through a temporary file in the same directory
// and renames it into place, refusing if the file changed on disk since it
// was opened — see ErrExternalChange. The rename is atomic, so an
// interrupted or failed write can never leave a half-written draft where the
// finished one was.
func (e *Editor) Save() error {
	if e.Path == "" {
		return ErrNoPath
	}
	return e.save(e.Path, false)
}

// ForceSave writes the document regardless of what changed on disk — the
// "overwrite anyway" choice after Save returns ErrExternalChange.
func (e *Editor) ForceSave() error {
	if e.Path == "" {
		return ErrNoPath
	}
	return e.save(e.Path, true)
}

// save is PrepareSave, WriteSave and FinishSave in one go, blocking.
func (e *Editor) save(path string, force bool) error {
	old, err := e.FinishSave(WriteSave(e.PrepareSave(path, force)))
	RemoveSwaps(old)
	return err
}

// Saving is one save, from PrepareSave through WriteSave to FinishSave. It
// holds its own copy of everything the write needs, so WriteSave can run off
// the UI thread while the user goes on typing.
type Saving struct {
	Path     string
	prevPath string // the document's name when the save began
	text     string
	check    bool // refuse with ErrExternalChange if the file changed on disk
	seq      int  // the undo position being saved
	edits    int  // Edits() when the save began
	err      error

	// What the file looked like when last loaded or saved, before the write,
	// and after it.
	modTime time.Time
	size    int64
	sum     [32]byte
}

// PrepareSave copies what saving the document as path needs. force skips the
// ErrExternalChange check, as the "overwrite anyway" choice does. Naming a
// different file skips it too: that was confirmed at the dialog (overwriting
// an existing file there asks first). Naming the file already open is just a
// save though, and keeps the check: accepting the prefilled name must not
// write over a change made on disk. Which of the two path is, WriteSave finds
// out, since telling takes a look at the disk.
func (e *Editor) PrepareSave(path string, force bool) Saving {
	// Whatever is still mid-burst has to become part of the undo history
	// before saved is recorded against it, or undoing those same keystrokes
	// later would look like a return to this save rather than a departure
	// from it.
	e.CommitPending()
	s := Saving{
		Path: path, prevPath: e.Path, text: e.crlfText(),
		check: !force && e.Path != "",
		seq:   e.currentSeq(), edits: e.edits,
		modTime: e.loadedModTime, size: e.loadedSize, sum: e.loadedSum,
	}
	if path == "" {
		s.err = ErrNoPath
	}
	return s
}

// WriteSave writes s to disk. It touches nothing but the disk, so it can run
// off the UI thread. The external-change check runs before writing and again
// just before the rename, so a change that lands while the temp file is being
// written is not lost either.
func WriteSave(s Saving) Saving {
	if s.err != nil {
		return s
	}
	var unchanged func() error
	if s.check && (s.Path == s.prevPath || sameFile(s.Path, s.prevPath)) {
		s.Path = s.prevPath // the open file under another spelling keeps its name
		unchanged = func() error {
			if changedOnDisk(s.Path, s.modTime, s.size, s.sum) {
				return ErrExternalChange
			}
			return nil
		}
		if s.err = unchanged(); s.err != nil {
			return s
		}
	}
	// An existing file keeps its exact mode. A new one is created 0666 and
	// left to the umask, the way any other program would create it.
	perm, exists := fileMode(s.Path)
	if s.err = atomicWrite(s.Path, s.text, perm, exists, unchanged); s.err != nil {
		return s
	}
	s.sum = sha256.Sum256([]byte(s.text))
	s.modTime, s.size = time.Time{}, 0
	if info, err := os.Stat(s.Path); err == nil {
		s.modTime, s.size = info.ModTime(), info.Size()
	}
	return s
}

// FinishSave takes in a save WriteSave did, with no disk access of its own
// but the lock. The name only sticks if the write succeeded, so a failed
// save leaves the document exactly as it was. Text typed while the write was
// running stays unsaved, and its autosave stays with it. The autosaves the
// save made stale it returns, for the caller to remove with RemoveSwaps off
// the UI thread.
func (e *Editor) FinishSave(s Saving) (staleSwaps []string, err error) {
	if s.err != nil {
		return nil, s.err
	}
	previousSwap := e.swapPath()
	e.Path = s.Path
	if s.Path != s.prevPath {
		e.lock()
	}
	e.saved = s.seq
	e.Modified = e.edits != s.edits
	e.loadedModTime, e.loadedSize, e.loadedSum = s.modTime, s.size, s.sum
	// The old name's autosaved copy, or the unnamed one's, is of text that now
	// lives under the new name; left behind, it would be offered for recovery.
	if previousSwap != e.swapPath() {
		staleSwaps = append(staleSwaps, previousSwap)
	}
	if e.recoveredSwap != "" {
		staleSwaps = append(staleSwaps, e.recoveredSwap)
		e.recoveredSwap = ""
	}
	if !e.Modified {
		staleSwaps = append(staleSwaps, e.swapPath()) // a real save needs no recovery next time
	}
	return staleSwaps, nil
}

// fileMode is path's current permission bits, or 0666 (for the umask to trim)
// when there is nothing at path yet.
func fileMode(path string) (perm os.FileMode, exists bool) {
	if info, err := os.Stat(path); err == nil {
		return info.Mode().Perm(), true
	}
	return 0o666, false
}

// crlfText is the buffer's text, restored to CRLF first if that is what the
// file used when it was loaded.
func (e *Editor) crlfText() string {
	text := e.Text()
	if e.crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return text
}

// atomicWrite writes text to path through a temp file in the same directory,
// synced before the rename that puts it in place — an interrupted or failed
// write can never leave a half-written file where the finished one was.
//
// The temp is created with perm, so the umask applies to it. exact sets perm
// as is afterwards instead, for a mode that has to survive the umask: an
// existing file's own, or a swap's 0600.
//
// ready, when set, runs last before the rename and stops the write if it
// returns an error, leaving whatever is at path untouched.
func atomicWrite(path, text string, perm os.FileMode, exact bool, ready func() error) error {
	// Rename replaces whatever is at path, so a symlink would be swapped for a
	// regular file; write through to what it points at instead.
	return writeAtomic(followLinks(path), text, perm, exact, ready)
}

// writeAtomic is atomicWrite without following symlinks: whatever is at path,
// a link included, is replaced by the rename.
func writeAtomic(path, text string, perm os.FileMode, exact bool, ready func() error) error {
	dir := filepath.Dir(path)
	tmp, err := createTemp(dir, filepath.Base(path), perm)
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if exact {
		if err := tmp.Chmod(perm); err != nil {
			tmp.Close()
			os.Remove(tmpPath)
			return err
		}
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if ready != nil {
		if err := ready(); err != nil {
			os.Remove(tmpPath)
			return err
		}
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	syncDir(dir)
	return nil
}

// WritePrivate writes text to path atomically and readable only by its owner:
// a cut in the power leaves the old file or the new one, never an empty one.
func WritePrivate(path, text string) error {
	return atomicWrite(path, text, 0o600, true, nil)
}

// createTemp is os.CreateTemp with a mode of the caller's choosing:
// os.CreateTemp always creates 0600, which a later Chmod could only replace
// with a mode the umask never saw.
func createTemp(dir, base string, perm os.FileMode) (*os.File, error) {
	for range 100 {
		name := filepath.Join(dir, base+"."+strconv.FormatUint(rand.Uint64(), 36)+".tmp")
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
	return nil, &fs.PathError{Op: "createtemp", Path: filepath.Join(dir, base+".*.tmp"), Err: fs.ErrExist}
}

// followLinks is the file path ends up at once any symlinks are followed,
// including one whose target does not exist yet: EvalSymlinks gives up on
// those, and a save would then replace the link instead of creating the file
// it points to.
func followLinks(path string) string {
	for range 40 { // the same limit the kernel uses before calling it a loop
		target, err := os.Readlink(path)
		if err != nil {
			return path // not a link, or nothing there
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		path = target
	}
	return path
}

// syncDir best-effort fsyncs dir so the rename above survives a power loss,
// not just a crashed process. Windows has no equivalent, so this is a no-op
// there.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer d.Close()
	d.Sync()
}

// SaveAs names the document and saves it; see PrepareSave for when it checks
// for a change on disk.
func (e *Editor) SaveAs(path string) error { return e.save(path, false) }

// sameFile reports whether a and b name the same file: the same inode when
// both exist (so a link or another spelling of the path counts), the same
// absolute path otherwise.
func sameFile(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(ia, ib)
	}
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	return errA == nil && errB == nil && absA == absB
}

// ─── Autosave ────────────────────────────────────────────────────────────────

// swapPath is where autosave keeps its copy: a dotfile beside the document,
// so it stays out of the open dialog's listing by default the same way any
// other hidden file does. Empty for an unnamed document — there is no
// "beside" for it to live.
//
// An unnamed document's swap is in UnnamedSwapDir instead, named for this
// process and editor so another justwrite running at the same time never
// takes it for its own or for a crashed session's.
func (e *Editor) swapPath() string {
	if e.shared {
		return "" // the other justwrite's, not this one's to touch
	}
	if e.Path != "" || e.UnnamedSwapDir == "" {
		return swapFor(e.Path)
	}
	if e.sessionSwap == "" {
		e.sessionSwap = strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + ".jw.swp"
	}
	return filepath.Join(e.UnnamedSwapDir, e.sessionSwap)
}

// swapFor is the swap file for the document at path. Not Vim's .name.swp:
// that one would be offered as recovered text and deleted on every save.
func swapFor(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".jw.swp")
}

// WriteSwap writes the buffer's current content to the swap file, the same
// atomic way a real save writes the document — a crash mid-write must never
// leave a half-written swap later offered as something to recover. A no-op
// for an unnamed document.
func (e *Editor) WriteSwap() error {
	sp := e.swapPath()
	if sp == "" {
		return nil
	}
	if e.Path == "" {
		if err := os.MkdirAll(e.UnnamedSwapDir, 0o700); err != nil {
			return err
		}
	}
	// Private whatever the umask or the document's own mode: it is an
	// unsaved draft, and it sits in a directory others may be able to read.
	// Not through atomicWrite, which follows links: one planted at the swap's
	// path is replaced by the rename, never written through.
	return writeAtomic(sp, encodeSwap(e.crlfText()), 0o600, true, nil)
}

// swapMagic opens every swap justwrite writes, with the format's version.
const swapMagic = "justwrite-swap 1 "

// encodeSwap is body behind a header line: swapMagic and the body's SHA-256.
// Reading checks both, so a file that only has the swap's name (another
// program's, a truncated copy) is never taken for an autosave.
func encodeSwap(body string) string {
	sum := sha256.Sum256([]byte(body))
	return swapMagic + hex.EncodeToString(sum[:]) + "\n" + body
}

// decodeSwap is encodeSwap's body, and false for anything it did not write.
func decodeSwap(b []byte) (string, bool) {
	rest, ok := bytes.CutPrefix(b, []byte(swapMagic))
	if !ok {
		return "", false
	}
	sum, body, ok := bytes.Cut(rest, []byte("\n"))
	if !ok {
		return "", false
	}
	want := sha256.Sum256(body)
	if string(sum) != hex.EncodeToString(want[:]) {
		return "", false
	}
	return string(body), true
}

// RemoveSwap deletes the swap file, once it is no longer needed: a clean
// save or a clean quit. A missing swap, or an unnamed document with no swap
// to have, is not an error.
func (e *Editor) RemoveSwap() error {
	if e.shared {
		return nil
	}
	if e.recoveredSwap != "" {
		removeSwapAt(e.recoveredSwap)
		e.recoveredSwap = ""
	}
	return removeSwapAt(e.swapPath())
}

// SetSwapAside keeps the offered swap for a later session instead of
// recovering it now. The live swap is renamed out of autosave's way, so the
// edits made from here on cannot write over it; one already set aside stays
// where it is.
func (e *Editor) SetSwapAside() error {
	sp := e.offeredSwap
	e.offeredSwap = ""
	if sp == "" || sp != e.swapPath() {
		return nil
	}
	return os.Rename(sp, sp+"."+strconv.FormatInt(time.Now().UnixNano(), 10))
}

// DiscardSwap deletes the offered swap: the explicit "discard" answer, and
// the only way a swap with something to recover is ever deleted.
func (e *Editor) DiscardSwap() error {
	sp := e.offeredSwap
	e.offeredSwap = ""
	return removeSwapAt(sp)
}

// orphanSwaps is every unnamed swap in dir whose process is no longer running,
// newest first: the sessions that crashed or were killed before naming their
// document. A running justwrite's own swap is never among them.
func orphanSwaps(dir string) []string {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type orphan struct {
		path  string
		stamp int64
	}
	var found []orphan
	for _, en := range entries {
		// <pid>-<UnixNano>.jw.swp, as swapPath names them.
		rest, ok := strings.CutSuffix(en.Name(), ".jw.swp")
		pidText, stampText, ok2 := strings.Cut(rest, "-")
		pid, err1 := strconv.Atoi(pidText)
		stamp, err2 := strconv.ParseInt(stampText, 10, 64)
		if !ok || !ok2 || err1 != nil || err2 != nil || pid == os.Getpid() || processAlive(pid) {
			continue
		}
		found = append(found, orphan{filepath.Join(dir, en.Name()), stamp})
	}
	slices.SortFunc(found, func(a, b orphan) int { return cmp.Compare(b.stamp, a.stamp) })
	out := make([]string, len(found))
	for i, o := range found {
		out[i] = o.path
	}
	return out
}

// asideSwaps is every swap SetSwapAside left for the document at path, newest
// first: the live swap's name plus a numeric stamp.
func asideSwaps(path string) []string {
	live := swapFor(path)
	dir, prefix := filepath.Dir(live), filepath.Base(live)+"."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, en := range entries {
		stamp, ok := strings.CutPrefix(en.Name(), prefix)
		if ok && stamp != "" && strings.Trim(stamp, "0123456789") == "" {
			out = append(out, filepath.Join(dir, en.Name()))
		}
	}
	// Stamps are UnixNano, all the same length for centuries, so the
	// names sort by age.
	slices.Sort(out)
	slices.Reverse(out)
	return out
}

// removeSwapAt deletes the swap at sp, but only one justwrite wrote: whatever
// else sits at that name is someone else's, and may be the only copy of it.
func removeSwapAt(sp string) error {
	if sp == "" || !isOwnSwap(sp) {
		return nil
	}
	if err := os.Remove(sp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// isOwnSwap reports whether sp is a regular file that starts with swapMagic.
// Lstat, so a FIFO is never opened and a link is never followed.
func isOwnSwap(sp string) bool {
	info, err := os.Lstat(sp)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(sp)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(swapMagic))
	_, err = io.ReadFull(f, head)
	return err == nil && string(head) == swapMagic
}

// PendingSwap reports the swap's content, if justwrite wrote one beside Path
// and it holds something the document does not. Contents are compared, not
// times: the document can be newer than its swap (another program wrote it,
// a clock skewed, a filesystem kept coarse times) and the swap still be the
// only copy of the local edits. A swap that matches the document has nothing
// left to recover and is removed.
//
// The live swap is looked at first, then any set aside, newest first; the
// first with something to recover is the one reported. An unnamed document
// looks instead at the unnamed swaps left by sessions that are gone.
func (e *Editor) PendingSwap() (content string, ok bool) {
	if e.shared {
		return "", false // the other justwrite's live swap is not a crash
	}
	candidates := orphanSwaps(e.UnnamedSwapDir)
	if e.Path != "" {
		candidates = append([]string{e.swapPath()}, asideSwaps(e.Path)...)
	}
	for _, sp := range candidates {
		if text, ok := e.swapPendingAt(sp); ok {
			e.offeredSwap = sp
			return text, true
		}
	}
	return "", false
}

// swapPendingAt is PendingSwap for the one swap at sp.
func (e *Editor) swapPendingAt(sp string) (string, bool) { return pendingAt(sp, e.Path) }

// pendingAt is the text of the swap at sp, if it holds one that differs from
// the document at docPath; one that matches it is stale, and removed.
func pendingAt(sp, docPath string) (string, bool) {
	b, err := readText(sp)
	if err != nil {
		return "", false
	}
	body, ok := decodeSwap(b)
	if !ok {
		return "", false
	}
	text, _ := normalizeLineEndings(body)
	if doc, err := readText(docPath); err == nil {
		if onDisk, _ := normalizeLineEndings(string(doc)); onDisk == text {
			removeSwapAt(sp)
			return "", false
		}
	}
	return text, true
}

// RecoverSwap replaces the buffer with content recovered from the swap file,
// as an unsaved change — the point of recovering it is that it differs from
// whatever is on disk. SetText clears loadedModTime along with everything
// else it resets; the file on disk has not changed, so it is restored right
// after rather than left to misreport an external change on the next save.
func (e *Editor) RecoverSwap(content string) {
	crlf := e.crlf // the document's own line endings; the swap was normalised
	modTime, size, sum := e.loadedModTime, e.loadedSize, e.loadedSum
	e.SetText(content)
	e.crlf = crlf
	e.Modified = true
	e.saved = unsaved // no undo depth is the recovered text's, only a real save
	e.loadedModTime, e.loadedSize, e.loadedSum = modTime, size, sum
	e.recoveredSwap, e.offeredSwap = e.offeredSwap, ""
}

// IsBinary reports whether a file looks like something other than text, using
// git's heuristic: a NUL byte within the first 8 KB. Without this, opening a
// PNG from the file dialog fills the page with garbage.
func IsBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var head [8000]byte
	n, err := io.ReadFull(f, head[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false
	}
	return bytes.IndexByte(head[:n], 0) >= 0
}
