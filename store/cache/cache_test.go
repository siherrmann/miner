package cache

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
)

// newStore is a store/local store of a fresh temporary folder, closed when
// the test ends.
func newStore(t testing.TB) store.Store {
	t.Helper()
	return folderStore(t, t.TempDir())
}

// folderStore is the store/local store of the folder dir, closed when the
// test ends.
func folderStore(t testing.TB, dir string) store.Store {
	t.Helper()
	st, err := local.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	return st
}

// newCache is a cache of the store folder "data" in a fresh local folder.
func newCache(t *testing.T, st store.Store) *Cache {
	t.Helper()
	c, err := New(st, "data", t.TempDir())
	require.NoError(t, err)
	return c
}

// folderRoot is an os.Root of the folder dir, closed when the test ends.
func folderRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.Close()) })
	return r
}

// cacheRoot is an os.Root of the local folder of c, closed when the test ends.
func cacheRoot(t *testing.T, c *Cache) *os.Root {
	t.Helper()
	r, err := c.root()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.Close()) })
	return r
}

// localCopy reads the local copy of rel.
func localCopy(t *testing.T, c *Cache, rel string) string {
	t.Helper()
	p, err := c.Path(rel)
	require.NoError(t, err)
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	return string(data)
}

func TestNew(t *testing.T) {
	t.Run("cleans the base folder", func(t *testing.T) {
		c, err := New(nil, `/a\b/`, "x")
		require.NoError(t, err)
		assert.Equal(t, "a/b", c.base)
	})
	t.Run("refuses a base outside the store", func(t *testing.T) {
		_, err := New(nil, "../x", "x")
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
}

func TestCache_Dir(t *testing.T) {
	t.Run("is the local folder", func(t *testing.T) {
		c, err := New(nil, "", "/tmp/c")
		require.NoError(t, err)
		assert.Equal(t, "/tmp/c", c.Dir())
	})
}

func TestCache_key(t *testing.T) {
	c, err := New(nil, "data", filepath.Join("l", "c"))
	require.NoError(t, err)
	t.Run("maps rel below base and to its name in the folder", func(t *testing.T) {
		key, name, err := c.key("a/b.bin")
		require.NoError(t, err)
		assert.Equal(t, "data/a/b.bin", key)
		assert.Equal(t, filepath.Join("a", "b.bin"), name)
	})
	t.Run("refuses a path that leaves the folder", func(t *testing.T) {
		_, _, err := c.key("../x")
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
}

func TestCache_Path(t *testing.T) {
	t.Run("is the local file of rel", func(t *testing.T) {
		c, err := New(nil, "", "d")
		require.NoError(t, err)
		p, err := c.Path("x/y")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join("d", "x", "y"), p)
	})
}

func TestCache_root(t *testing.T) {
	t.Run("creates the missing folder readable by the user only", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "c")
		c, err := New(nil, "", dir)
		require.NoError(t, err)
		cacheRoot(t, c)
		info, err := os.Stat(dir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	})
	t.Run("a folder that is a file fails", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		c, err := New(nil, "", file)
		require.NoError(t, err)
		_, err = c.root()
		assert.Error(t, err)
	})
}

func TestCache_Open(t *testing.T) {
	t.Run("opens the local copy", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("one")))
		c := newCache(t, st)
		_, err := c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		f, err := c.Open("a.bin")
		require.NoError(t, err)
		defer f.Close()
		got, err := io.ReadAll(f)
		require.NoError(t, err)
		assert.Equal(t, "one", string(got))
	})
	t.Run("a missing local copy is an error", func(t *testing.T) {
		_, err := newCache(t, newStore(t)).Open("nope")
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})
	t.Run("a path that leaves the folder is refused", func(t *testing.T) {
		_, err := newCache(t, newStore(t)).Open("../x")
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("a link out of the folder is refused", func(t *testing.T) {
		c := newCache(t, newStore(t))
		outside := filepath.Join(t.TempDir(), "secret")
		require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
		require.NoError(t, os.Symlink(outside, filepath.Join(c.Dir(), "link")))
		_, err := c.Open("link")
		assert.Error(t, err)
	})
}

func TestCache_Create(t *testing.T) {
	t.Run("creates the file and its folders, and Push uploads it", func(t *testing.T) {
		st := newStore(t)
		c := newCache(t, st)
		f, err := c.Create("x/a.bin")
		require.NoError(t, err)
		_, err = f.Write([]byte("mine"))
		require.NoError(t, err)
		require.NoError(t, f.Close())
		require.NoError(t, c.Push(t.Context(), "x/a.bin"))
		got, err := st.Read(t.Context(), "data/x/a.bin")
		require.NoError(t, err)
		assert.Equal(t, "mine", string(got))
	})
	t.Run("empties a file that is there", func(t *testing.T) {
		c := newCache(t, newStore(t))
		p, _ := c.Path("a")
		require.NoError(t, os.WriteFile(p, []byte("old"), 0o600))
		f, err := c.Create("a")
		require.NoError(t, err)
		require.NoError(t, f.Close())
		assert.Equal(t, "", localCopy(t, c, "a"))
	})
	t.Run("a path that leaves the folder is refused", func(t *testing.T) {
		_, err := newCache(t, newStore(t)).Create("../x")
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("a link out of the folder is refused", func(t *testing.T) {
		c := newCache(t, newStore(t))
		outside := filepath.Join(t.TempDir(), "secret")
		require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o600))
		require.NoError(t, os.Symlink(outside, filepath.Join(c.Dir(), "link")))
		_, err := c.Create("link")
		assert.Error(t, err)
		got, err := os.ReadFile(outside)
		require.NoError(t, err)
		assert.Equal(t, "secret", string(got), "the file outside is not emptied")
	})
}

func TestRecorded(t *testing.T) {
	t.Run("is empty without a record", func(t *testing.T) {
		assert.Equal(t, "", recorded(folderRoot(t, t.TempDir()), "f"))
	})
	t.Run("reads what record wrote", func(t *testing.T) {
		r := folderRoot(t, t.TempDir())
		require.NoError(t, record(r, "f", "v1"))
		assert.Equal(t, "v1", recorded(r, "f"))
	})
}

func TestRecord(t *testing.T) {
	t.Run("fails in a missing folder", func(t *testing.T) {
		assert.Error(t, record(folderRoot(t, t.TempDir()), filepath.Join("no", "f"), "v"))
	})
}

func TestCache_Pull(t *testing.T) {
	t.Run("downloads a file the cache does not have", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("one")))
		c := newCache(t, st)
		ok, err := c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		assert.True(t, ok)
		assert.Equal(t, "one", localCopy(t, c, "a.bin"))
	})
	t.Run("keeps an unchanged file without downloading it", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("one")))
		c := newCache(t, st)
		_, err := c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		p, _ := c.Path("a.bin")
		require.NoError(t, os.WriteFile(p, []byte("local change"), 0o600))
		_, err = c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		assert.Equal(t, "local change", localCopy(t, c, "a.bin"), "the local copy is not replaced")
	})
	t.Run("downloads again when another writer changed the store", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("one")))
		c := newCache(t, st)
		_, err := c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("two")))
		_, err = c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		assert.Equal(t, "two", localCopy(t, c, "a.bin"))
	})
	t.Run("removes the local copy of a file the store lost", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("one")))
		c := newCache(t, st)
		_, err := c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		require.NoError(t, st.Delete(t.Context(), "data/a.bin"))
		ok, err := c.Pull(t.Context(), "a.bin")
		require.NoError(t, err)
		assert.False(t, ok)
		p, _ := c.Path("a.bin")
		assert.NoFileExists(t, p)
		assert.NoFileExists(t, p+versionSuffix)
	})
	t.Run("streams a big file", func(t *testing.T) {
		st := newStore(t)
		big := bytes.Repeat([]byte("0123456789abcdef"), 1<<20+7)
		require.NoError(t, st.WriteFrom(t.Context(), "data/big", bytes.NewReader(big)))
		c := newCache(t, st)
		_, err := c.Pull(t.Context(), "big")
		require.NoError(t, err)
		assert.Equal(t, string(big), localCopy(t, c, "big"))
	})
	t.Run("a folder is not a file", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/d/x", nil))
		_, err := newCache(t, st).Pull(t.Context(), "d")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("a path that leaves the folder is refused", func(t *testing.T) {
		_, err := newCache(t, newStore(t)).Pull(t.Context(), "../x")
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("a cache folder that cannot be created fails the pull", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("one")))
		file := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		c, err := New(st, "data", file)
		require.NoError(t, err)
		ok, err := c.Pull(t.Context(), "a.bin")
		assert.Error(t, err)
		assert.False(t, ok)
	})
}

func TestCache_download(t *testing.T) {
	t.Run("a missing file leaves nothing behind", func(t *testing.T) {
		c := newCache(t, newStore(t))
		p, _ := c.Path("a.bin")
		assert.ErrorIs(t, c.download(t.Context(), cacheRoot(t, c), "data/a.bin", "a.bin"), store.ErrNotFound)
		assert.NoFileExists(t, p)
	})
	t.Run("a folder in the place of the local file fails and leaves no temporary file", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a.bin", []byte("one")))
		c := newCache(t, st)
		p, _ := c.Path("a.bin")
		require.NoError(t, os.MkdirAll(filepath.Join(p, "inside"), 0o700))
		assert.Error(t, c.download(t.Context(), cacheRoot(t, c), "data/a.bin", "a.bin"))
		left, err := filepath.Glob(filepath.Join(c.Dir(), tmpPrefix+"*"))
		require.NoError(t, err)
		assert.Empty(t, left)
	})
}

func TestCache_Push(t *testing.T) {
	t.Run("uploads the local file and a later pull keeps it", func(t *testing.T) {
		st := newStore(t)
		c := newCache(t, st)
		p, _ := c.Path("x/a.bin")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("mine"), 0o600))
		require.NoError(t, c.Push(t.Context(), "x/a.bin"))
		got, err := st.Read(t.Context(), "data/x/a.bin")
		require.NoError(t, err)
		assert.Equal(t, "mine", string(got))
		e, err := st.Stat(t.Context(), "data/x/a.bin")
		require.NoError(t, err)
		assert.Equal(t, e.Version, recorded(cacheRoot(t, c), filepath.Join("x", "a.bin")))
	})
	t.Run("a second cache sees what the first pushed", func(t *testing.T) {
		st := newStore(t)
		a, b := newCache(t, st), newCache(t, st)
		require.NoError(t, st.Write(t.Context(), "data/f", []byte("v1")))
		_, err := b.Pull(t.Context(), "f")
		require.NoError(t, err)
		p, _ := a.Path("f")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("v2 from a"), 0o600))
		require.NoError(t, a.Push(t.Context(), "f"))
		_, err = b.Pull(t.Context(), "f")
		require.NoError(t, err)
		assert.Equal(t, "v2 from a", localCopy(t, b, "f"))
	})
	t.Run("a missing local file is an error", func(t *testing.T) {
		assert.Error(t, newCache(t, newStore(t)).Push(t.Context(), "nope"))
	})
	t.Run("a path that leaves the folder is refused", func(t *testing.T) {
		assert.ErrorIs(t, newCache(t, newStore(t)).Push(t.Context(), "../x"), store.ErrBadPath)
	})
	t.Run("a store that cannot take the file fails and records no version", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/f", []byte("a file, not a folder")))
		c := newCache(t, st)
		p, _ := c.Path("f/x")
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte("mine"), 0o600))
		assert.Error(t, c.Push(t.Context(), "f/x"))
		assert.Equal(t, "", recorded(cacheRoot(t, c), filepath.Join("f", "x")))
	})
}

func TestCache_Remove(t *testing.T) {
	t.Run("deletes the store's and the local copy", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a", []byte("a")))
		c := newCache(t, st)
		_, err := c.Pull(t.Context(), "a")
		require.NoError(t, err)
		require.NoError(t, c.Remove(t.Context(), "a"))
		_, err = st.Stat(t.Context(), "data/a")
		assert.ErrorIs(t, err, store.ErrNotFound)
		p, _ := c.Path("a")
		assert.NoFileExists(t, p)
	})
	t.Run("a path that leaves the folder is refused", func(t *testing.T) {
		assert.ErrorIs(t, newCache(t, newStore(t)).Remove(t.Context(), "../x"), store.ErrBadPath)
	})
	t.Run("a local copy that cannot be removed is an error after the store's is gone", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/a", []byte("a")))
		c := newCache(t, st)
		p, _ := c.Path("a")
		require.NoError(t, os.MkdirAll(filepath.Join(p, "inside"), 0o700))
		assert.Error(t, c.Remove(t.Context(), "a"))
		_, err := st.Stat(t.Context(), "data/a")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestRemove(t *testing.T) {
	t.Run("a missing file is not an error", func(t *testing.T) {
		assert.NoError(t, remove(folderRoot(t, t.TempDir()), "nope"))
	})
	t.Run("a folder that is not empty is an error", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "d")
		require.NoError(t, os.MkdirAll(filepath.Join(p, "inside"), 0o700))
		assert.Error(t, remove(folderRoot(t, dir), "d"))
		assert.DirExists(t, p)
	})
}
