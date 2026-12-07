//go:build unix

package editor

import (
	"errors"
	"syscall"
)

// processAlive reports whether a process with this pid exists. EPERM means it
// does but belongs to someone else, which still makes it alive.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
