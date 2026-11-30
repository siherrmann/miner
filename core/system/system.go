// Package system holds the few OS specific primitives the rest of the miner
// needs, so every other package can stay plain os and io: checking whether a
// process is alive and mapping a file read-only. system_unix.go uses kill(pid,0)
// and mmap(2), system_windows.go OpenProcess and CreateFileMapping
// (golang.org/x/sys/windows); callers (db's Cleaner and Indexer, core/rowstore) go through Sys.
package system

import "os"

// System groups miner/db's two platform-specific needs: checking whether
// another process is still alive (Cleaner's stale-lock detection) and
// read-only memory-mapping a file (Indexer's zero-copy Decode).
type System interface {
	// ProcessAlive reports whether a process with the given pid exists, as
	// best as the platform can tell without elevated privileges. A process
	// owned by another user may be alive but unqueryable; that is reported
	// as alive (matching Unix's kill(pid,0)+EPERM convention) so a
	// stale-lock check never steals a lock it can't prove is dead.
	ProcessAlive(pid int) bool

	// MmapReadOnly maps the first size bytes of f into memory read-only,
	// zero-copy. size must not exceed f's length. The returned slice is
	// valid until Munmap is called with it, and becomes invalid the moment
	// the underlying file is truncated or removed out from under the
	// mapping.
	MmapReadOnly(f *os.File, size int) ([]byte, error)

	// Munmap releases a mapping returned by MmapReadOnly. Calling it with
	// anything else is undefined.
	Munmap(data []byte) error
}

// Sys is the platform's System implementation, selected at compile time by
// system_unix.go / system_windows.go's build tags.
var Sys System = sys{}
