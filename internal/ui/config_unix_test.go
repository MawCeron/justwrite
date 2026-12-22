//go:build unix

package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Config and state hold goals and every path opened: private to the user, and
// written so a failed write leaves the last good file in place.
func TestConfigAndStateArePrivateAndAtomic(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory anyway")
	}
	cfgDir := t.TempDir()
	userConfigDir = func() (string, error) { return cfgDir, nil }

	if err := (config{Theme: "mono"}).save(); err != nil {
		t.Fatalf("config.save: %v", err)
	}
	st := state{Documents: map[string]docState{"/x.md": {Opened: time.Now()}}}
	if err := st.save(); err != nil {
		t.Fatalf("state.save: %v", err)
	}
	dir := filepath.Join(cfgDir, "justwrite")
	for _, name := range []string{"config", "state"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s is %03o, want 0600", name, got)
		}
	}
	before, _ := os.ReadFile(filepath.Join(dir, "config"))

	// No room for the temp file: the write fails before it touches config.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := (config{Theme: "otro"}).save(); err == nil {
		t.Fatal("config.save succeeded in a read-only directory")
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "config")); string(after) != string(before) {
		t.Errorf("config = %q after a failed save, want %q", after, before)
	}
}
