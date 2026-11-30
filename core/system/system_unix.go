//go:build !windows

package system

import (
	"fmt"
	"os"
	"syscall"
)

// sys is the System of this platform.
type sys struct{}

// ProcessAlive uses the classic Unix trick: signal 0 sends nothing but
// still runs kernel-side permission/existence checks, so its error tells
// you whether the process exists without actually touching it. EPERM means
// it exists but is owned by another user -- still alive, just unqueryable.
func (sys) ProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// MmapReadOnly maps the file with mmap(2), shared and read-only.
func (sys) MmapReadOnly(f *os.File, size int) ([]byte, error) {
	if size == 0 {
		return nil, nil // mmap(2) rejects length 0 with EINVAL; match Windows
	}
	data, err := syscall.Mmap(int(f.Fd()), 0, size, syscall.PROT_READ, syscall.MAP_SHARED)
	if err != nil {
		return nil, fmt.Errorf("mmap %s: %w", f.Name(), err)
	}
	return data, nil
}

// Munmap releases the mapping with munmap(2).
func (sys) Munmap(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if err := syscall.Munmap(data); err != nil {
		return fmt.Errorf("munmap: %w", err)
	}
	return nil
}
