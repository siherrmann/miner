//go:build windows

package system

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSys_ProcessAlive(t *testing.T) {
	t.Run("current process is alive", func(t *testing.T) {
		assert.True(t, sys{}.ProcessAlive(os.Getpid()))
	})
	t.Run("nonexistent pid is not alive", func(t *testing.T) {
		assert.False(t, sys{}.ProcessAlive(0x7ffffff0))
	})
	t.Run("exited child is not alive", func(t *testing.T) {
		assert.False(t, sys{}.ProcessAlive(exitedPid(t)))
	})
	t.Run("process owned by another account is alive", func(t *testing.T) {
		// pid 4 is the Windows System process
		assert.True(t, sys{}.ProcessAlive(4))
	})
}

func TestSys_MmapReadOnly(t *testing.T) {
	t.Run("maps file content", func(t *testing.T) {
		f := writeTemp(t, []byte("hello mmap"))
		data, err := sys{}.MmapReadOnly(f, 10)
		require.NoError(t, err)
		assert.Equal(t, "hello mmap", string(data))
		assert.NoError(t, sys{}.Munmap(data))
	})
	t.Run("maps a prefix of the file", func(t *testing.T) {
		f := writeTemp(t, []byte("hello mmap"))
		data, err := sys{}.MmapReadOnly(f, 5)
		require.NoError(t, err)
		assert.Equal(t, "hello", string(data))
		assert.NoError(t, sys{}.Munmap(data))
	})
	t.Run("size larger than file errors", func(t *testing.T) {
		f := writeTemp(t, []byte("abcd"))
		data, err := sys{}.MmapReadOnly(f, 1<<20)
		assert.Error(t, err)
		assert.Nil(t, data)
	})
	t.Run("zero size returns nil", func(t *testing.T) {
		f := writeTemp(t, []byte("x"))
		data, err := sys{}.MmapReadOnly(f, 0)
		assert.NoError(t, err)
		assert.Nil(t, data)
	})
	t.Run("closed file errors", func(t *testing.T) {
		f := writeTemp(t, []byte("abcd"))
		require.NoError(t, f.Close())
		data, err := sys{}.MmapReadOnly(f, 4)
		assert.Error(t, err)
		assert.Nil(t, data)
	})
}

func TestSys_Munmap(t *testing.T) {
	t.Run("empty slice is a no-op", func(t *testing.T) {
		assert.NoError(t, sys{}.Munmap(nil))
	})
	t.Run("unmaps a real mapping", func(t *testing.T) {
		f := writeTemp(t, []byte("abcd"))
		data, err := sys{}.MmapReadOnly(f, 4)
		require.NoError(t, err)
		assert.NoError(t, sys{}.Munmap(data))
	})
}
