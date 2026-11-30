//go:build windows

package system

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sys is the System of this platform.
type sys struct{}

// winStillActive is STILL_ACTIVE (259), the exit code Windows reports for a
// process that hasn't exited yet. It's a fixed WinAPI constant, not exported
// by golang.org/x/sys/windows under that name.
const winStillActive = 259

// ProcessAlive opens the process with the minimum access WinAPI offers just
// to query it, then checks its exit code -- OpenProcess itself fails for a
// pid that doesn't exist at all, and a still-running process' exit code is
// always winStillActive. ERROR_ACCESS_DENIED (a process owned by another
// user/session) is treated as alive, mirroring Unix's kill(pid,0)+EPERM
// convention in system_unix.go, so a stale-lock check never steals a lock
// it can't prove is dead.
func (sys) ProcessAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_ACCESS_DENIED)
	}
	defer windows.CloseHandle(h)

	var exitCode uint32
	if err := windows.GetExitCodeProcess(h, &exitCode); err != nil {
		return true // couldn't tell either way; assume alive rather than steal a live lock
	}
	return exitCode == winStillActive
}

// MmapReadOnly maps size bytes of f via CreateFileMapping+MapViewOfFile,
// the Windows equivalent of Unix's mmap(2). The mapping handle itself is
// only needed to create the view and can be closed immediately after --
// the view stays valid until UnmapViewOfFile (see Munmap).
func (sys) MmapReadOnly(f *os.File, size int) ([]byte, error) {
	if size == 0 {
		return nil, nil
	}
	// A closed *os.File reports Fd() == INVALID_HANDLE_VALUE; CreateFileMapping
	// would treat that as "pagefile-backed" and return zeroed memory.
	if windows.Handle(f.Fd()) == windows.InvalidHandle {
		return nil, fmt.Errorf("MmapReadOnly: %w", os.ErrClosed)
	}
	h, err := windows.CreateFileMapping(windows.Handle(f.Fd()), nil, windows.PAGE_READONLY, uint32(uint64(size)>>32), uint32(size), nil)
	if err != nil {
		return nil, fmt.Errorf("CreateFileMapping: %w", err)
	}
	defer windows.CloseHandle(h)

	addr, err := windows.MapViewOfFile(h, windows.FILE_MAP_READ, 0, 0, uintptr(size))
	if err != nil {
		return nil, fmt.Errorf("MapViewOfFile: %w", err)
	}
	// addr is an OS-owned address, not Go memory; reinterpret the uintptr bits
	// as a pointer without the uintptr->Pointer conversion that go vet flags.
	return unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&addr))), size), nil
}

// Munmap releases the view with UnmapViewOfFile.
func (sys) Munmap(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if err := windows.UnmapViewOfFile(uintptr(unsafe.Pointer(&data[0]))); err != nil {
		return fmt.Errorf("UnmapViewOfFile: %w", err)
	}
	return nil
}
