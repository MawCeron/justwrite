//go:build windows

package editor

import (
	"errors"
	"syscall"
)

// processAlive reports whether a process with this pid is still running. One
// it may not look at is taken as running: a swap is never offered from under
// a live session.
func processAlive(pid int) bool {
	const stillActive = 259
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, syscall.ERROR_ACCESS_DENIED)
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}
