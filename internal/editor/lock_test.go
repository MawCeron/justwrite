package editor

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// holdLock makes the lock for path look held by pid, as another justwrite
// would leave it.
func holdLock(t *testing.T, dir, path string, pid int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockFor(dir, path), []byte(strconv.Itoa(pid)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A second justwrite on a document another one has open is Shared, and
// leaves the first one's swap alone: not offered, not written, not removed.
func TestASecondInstanceLeavesTheFirstsSwapAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	if err := os.WriteFile(path, []byte("en disco"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := New()
	first.Path = path
	first.SetText("del primero")
	if err := first.WriteSwap(); err != nil {
		t.Fatal(err)
	}
	locks := filepath.Join(dir, "locks")
	holdLock(t, locks, path, os.Getppid()) // the test runner: alive, and not us

	second := New()
	second.LockDir = locks
	if err := second.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !second.Shared() {
		t.Fatal("Shared() = false with the document locked by a running process")
	}
	if _, ok := second.PendingSwap(); ok {
		t.Error("the second instance offered the first one's swap")
	}
	second.InsertString(" y del segundo")
	if err := second.WriteSwap(); err != nil {
		t.Fatalf("WriteSwap: %v", err)
	}
	if err := second.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	second.RemoveSwap()

	b, err := os.ReadFile(swapFor(path))
	if body, ok := decodeSwap(b); err != nil || !ok || body != "del primero" {
		t.Errorf("the first instance's swap = %q, %v; want it untouched", b, err)
	}
}

// A lock left by a process that is gone, after a crash, is taken over.
func TestAStaleLockIsTakenOver(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nota.md")
	locks := filepath.Join(dir, "locks")
	holdLock(t, locks, path, deadPID)

	e := New()
	e.LockDir = locks
	if err := e.Load(path); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if e.Shared() {
		t.Error("Shared() = true for a lock whose process is gone")
	}
	if b, _ := os.ReadFile(lockFor(locks, path)); string(b) != strconv.Itoa(os.Getpid()) {
		t.Errorf("lock holds %q, want this process's pid", b)
	}
}

// The lock follows the document: let go of on quit and on moving to another
// one, taken for the new one.
func TestTheLockFollowsTheDocument(t *testing.T) {
	dir := t.TempDir()
	locks := filepath.Join(dir, "locks")
	one, two := filepath.Join(dir, "uno.md"), filepath.Join(dir, "dos.md")
	held := func(p string) bool {
		_, err := os.Stat(lockFor(locks, p))
		return err == nil
	}

	e := New()
	e.LockDir = locks
	if err := e.Load(one); err != nil {
		t.Fatal(err)
	}
	if !held(one) {
		t.Fatal("Load did not lock the document")
	}
	if err := e.Load(two); err != nil {
		t.Fatal(err)
	}
	if held(one) || !held(two) {
		t.Errorf("after opening another: held(uno) = %v, held(dos) = %v; want false, true", held(one), held(two))
	}
	e.NewDocument()
	if held(two) {
		t.Error("a new document kept the last one's lock")
	}
	if err := e.Load(one); err != nil {
		t.Fatal(err)
	}
	e.ReleaseLock()
	if held(one) {
		t.Error("ReleaseLock left the lock behind")
	}
}
