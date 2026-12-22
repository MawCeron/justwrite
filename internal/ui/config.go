package ui

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/MawCeron/justwrite/internal/editor"
	tea "github.com/charmbracelet/bubbletea"
)

// config is the handful of settings the user can change from inside the app
// — never a file they are expected to open and edit themselves.
type config struct {
	SessionGoal int    // words for this sitting; 0 means none set
	DocGoal     int    // total words the document is aiming for; 0 means none set
	Theme       string // "screen", "paper", or "mono"; empty means screen
}

// userConfigDir is os.UserConfigDir, indirected so tests can point it at a
// throwaway directory instead of reading and overwriting whatever the
// machine running them actually has configured.
var userConfigDir = os.UserConfigDir

// appFile is where one of justwrite's files lives on disk, beside the others.
func appFile(name string) (string, error) {
	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "justwrite", name), nil
}

// orderedWriter runs a file's writes off the UI thread, one at a time, and
// drops one that was asked for before the last it wrote: two writes in flight
// must never leave the older one on disk.
type orderedWriter struct {
	mu          sync.Mutex
	asked, done int
}

// cmd is save as a command. Errors are dropped, as they were when the write
// ran inline: losing a cursor position or a theme is not worth a message.
func (w *orderedWriter) cmd(save func() error) tea.Cmd {
	w.mu.Lock()
	w.asked++
	n := w.asked
	w.mu.Unlock()
	return func() tea.Msg {
		w.mu.Lock()
		defer w.mu.Unlock()
		if n < w.done {
			return nil
		}
		w.done = n
		save()
		return nil
	}
}

// configWrites and stateWrites order the writes of each file.
var configWrites, stateWrites orderedWriter

// saveCmd is save, off the UI thread, from this copy of the settings.
func (c config) saveCmd() tea.Cmd { return configWrites.cmd(c.save) }

// loadConfig reads the settings file. A missing file is not an error — it
// just means nothing has been changed from the defaults yet.
func loadConfig() config {
	var c config
	path, err := appFile("config")
	if err != nil {
		return c
	}
	f, err := os.Open(path)
	if err != nil {
		return c
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)

		switch strings.TrimSpace(key) {
		case "session_goal":
			if n, err := strconv.Atoi(value); err == nil {
				c.SessionGoal = n
			}
		case "doc_goal":
			if n, err := strconv.Atoi(value); err == nil {
				c.DocGoal = n
			}
		case "theme":
			c.Theme = value
		}
	}
	return c
}

// save persists every setting at once, so it is still there the next time
// justwrite opens. Written whole rather than patching one line in place —
// two settings today, and reading them both back in on the next start is
// cheaper than a parser that remembers where every other line was. A goal
// left at 0 (never set, or cleared) is simply omitted.
func (c config) save() error {
	path, err := appFile("config")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	if c.SessionGoal > 0 {
		fmt.Fprintf(&b, "session_goal = %d\n", c.SessionGoal)
	}
	if c.DocGoal > 0 {
		fmt.Fprintf(&b, "doc_goal = %d\n", c.DocGoal)
	}
	if c.Theme != "" {
		fmt.Fprintf(&b, "theme = %s\n", c.Theme)
	}
	return editor.WritePrivate(path, b.String())
}
