package editor

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Shared reports whether another running justwrite has this document open.
// Autosave is off here while it does, so neither writes, offers or deletes
// the other's swap.
func (e *Editor) Shared() bool { return e.shared }

// lockFor is the lock file for the document at path: one per real path, in
// dir, so a link or another spelling of the path finds the same one.
func lockFor(dir, path string) string {
	if dir == "" || path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	sum := sha256.Sum256([]byte(path))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".lock")
}

// lock takes the lock for Path after letting go of the last document's. A
// lock whose process is still running belongs to another justwrite: this one
// is then Shared, and does not take it. One whose process is gone is stale,
// from a crash, and is taken over.
// ponytail: two instances starting within the same instant can both take it.
func (e *Editor) lock() {
	e.ReleaseLock()
	e.shared = false
	lf := lockFor(e.LockDir, e.Path)
	if lf == "" {
		return
	}
	if b, err := os.ReadFile(lf); err == nil {
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err == nil && pid != os.Getpid() && processAlive(pid) {
			e.shared = true
			return
		}
	}
	if os.MkdirAll(e.LockDir, 0o700) == nil && WritePrivate(lf, strconv.Itoa(os.Getpid())) == nil {
		e.heldLock = lf
	}
}

// ReleaseLock lets go of the document's lock, if this justwrite holds it: on
// quit, and whenever the editor moves to another document.
func (e *Editor) ReleaseLock() {
	if e.heldLock == "" {
		return
	}
	if b, err := os.ReadFile(e.heldLock); err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(os.Getpid()) {
		os.Remove(e.heldLock)
	}
	e.heldLock = ""
}
