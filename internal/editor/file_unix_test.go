//go:build unix

package editor

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// New documents get what any other program would create under the user's
// umask; swaps hold unsaved drafts and are private whatever the umask says.
func TestNewFilesAndSwapsHonourTheUmask(t *testing.T) {
	for _, c := range []struct {
		umask    int
		doc      os.FileMode
		swapMode os.FileMode
	}{
		{0o077, 0o600, 0o600},
		{0o022, 0o644, 0o600},
	} {
		old := syscall.Umask(c.umask)
		path := filepath.Join(t.TempDir(), "nuevo.md")
		e := New()
		e.SetText("borrador")
		e.Path = path
		if err := e.WriteSwap(); err != nil {
			t.Fatalf("WriteSwap: %v", err)
		}
		swap, err := os.Stat(e.swapPath())
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Save(); err != nil {
			t.Fatalf("Save: %v", err)
		}
		doc, err := os.Stat(path)
		syscall.Umask(old)
		if err != nil {
			t.Fatal(err)
		}
		if got := doc.Mode().Perm(); got != c.doc {
			t.Errorf("umask %03o: new document is %03o, want %03o", c.umask, got, c.doc)
		}
		if got := swap.Mode().Perm(); got != c.swapMode {
			t.Errorf("umask %03o: swap is %03o, want %03o", c.umask, got, c.swapMode)
		}
	}
}

// within fails the test if f has not returned in a second: a read that
// blocks on a FIFO would otherwise hang the whole suite.
func within(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked")
	}
}

func TestLoadRefusesAFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tuberia")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	e := New()
	within(t, func() {
		if err := e.Load(path); !errors.Is(err, ErrNotRegular) {
			t.Errorf("Load = %v, want ErrNotRegular", err)
		}
	})
}

// A swap that is a FIFO must not hang startup on its way to being offered.
func TestPendingSwapIgnoresAFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nota.md")
	e := New()
	e.Path = path
	if err := syscall.Mkfifo(e.swapPath(), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	within(t, func() {
		if _, ok := e.PendingSwap(); ok {
			t.Error("PendingSwap offered a FIFO")
		}
	})
}
