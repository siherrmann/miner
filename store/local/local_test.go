package local

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/store"
)

// newStore opens a store in a fresh folder that is closed with the test.
func newStore(t testing.TB, dir string) *Store {
	t.Helper()
	s, err := New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s
}

// fresh is a store in a fresh folder of its own, for the cases of the
// store.Store contract.
func fresh(t *testing.T) *Store { return newStore(t, filepath.Join(t.TempDir(), "store")) }

// badPaths leave the store root or name a drive or a network share.
var badPaths = []string{"../x", "a/../../x", `..\x`, "C:/x", `\\server\share`}

// bigSize is the size of the streamed file of the WriteFrom and Open cases:
// big enough that an S3 upload takes more than one multipart part.
const bigSize = 20<<20 + 123

// paths lists the entries' paths with a trailing "/" on folders.
func paths(es []store.Entry) []string {
	out := []string{}
	for _, e := range es {
		if e.Dir {
			out = append(out, e.Path+"/")
		} else {
			out = append(out, e.Path)
		}
	}
	return out
}

// write stores "content of <f>" at every f.
func write(t testing.TB, s store.Store, files ...string) {
	t.Helper()
	for _, f := range files {
		require.NoError(t, s.Write(t.Context(), f, []byte("content of "+f)))
	}
}

// big returns bigSize bytes that are not a repetition of a short pattern, so
// a misplaced part shows.
func big() []byte {
	data := make([]byte, bigSize)
	x := uint32(2463534242)
	for i := range data {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		data[i] = byte(x)
	}
	return data
}

// errBroken is the error of a reader that breaks off.
var errBroken = errors.New("the reader broke off")

// brokenReader yields its bytes and then fails with errBroken, like a dropped
// download.
func brokenReader(data []byte) io.Reader {
	return io.MultiReader(bytes.NewReader(data), iotest.ErrReader(errBroken))
}

// escape is a folder with a store folder in it, a secret file next to the
// store and links in the store that point out of it.
type escape struct {
	dir    string // the folder holding the store and the secret
	secret string // the file outside of the store
	s      *Store
}

// newEscape builds an escape: "out" links to the folder, "secret" to the
// secret file, "rel" to the secret by a relative path.
func newEscape(t *testing.T) escape {
	t.Helper()
	dir := t.TempDir()
	e := escape{dir: dir, secret: filepath.Join(dir, "secret.txt")}
	require.NoError(t, os.WriteFile(e.secret, []byte("secret"), 0o644))
	root := filepath.Join(dir, "store")
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, os.Symlink(dir, filepath.Join(root, "out")))
	require.NoError(t, os.Symlink(e.secret, filepath.Join(root, "secret")))
	require.NoError(t, os.Symlink(filepath.Join("..", "secret.txt"), filepath.Join(root, "rel")))
	e.s = newStore(t, root)
	return e
}

// outside lists the folder holding the store: only the secret and the store
// itself may be there.
func (e escape) outside(t *testing.T) []string {
	t.Helper()
	des, err := os.ReadDir(e.dir)
	require.NoError(t, err)
	out := []string{}
	for _, de := range des {
		out = append(out, de.Name())
	}
	return out
}

func TestNew(t *testing.T) {
	t.Run("creates the missing folder", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a", "store")
		newStore(t, dir)
		info, err := os.Stat(dir)
		require.NoError(t, err)
		assert.True(t, info.IsDir())
		assert.Zero(t, info.Mode().Perm()&^dirMode, "no permission beyond dirMode")
	})
	t.Run("opens an existing folder with its files", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "x.md"), []byte("x"), 0o644))
		got, err := newStore(t, dir).Read(t.Context(), "x.md")
		require.NoError(t, err)
		assert.Equal(t, "x", string(got))
	})
	t.Run("a file is not a folder", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "f")
		require.NoError(t, os.WriteFile(f, nil, 0o644))
		_, err := New(f)
		assert.Error(t, err)
	})
}

func TestStore_Close(t *testing.T) {
	t.Run("the store is unusable after close", func(t *testing.T) {
		s, err := New(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, s.Close())
		assert.Error(t, s.Write(t.Context(), "x", nil))
	})
}

func TestName(t *testing.T) {
	t.Run("maps the slashes to the system separator", func(t *testing.T) {
		assert.Equal(t, filepath.Join("a", "b.md"), name("a/b.md"))
	})
	t.Run("the root is the folder itself", func(t *testing.T) { assert.Equal(t, ".", name("")) })
}

func TestNotExist(t *testing.T) {
	t.Run("a missing file is not found", func(t *testing.T) {
		assert.ErrorIs(t, notExist(fs.ErrNotExist, "p"), store.ErrNotFound)
	})
	t.Run("a file used as a folder is not found", func(t *testing.T) {
		assert.ErrorIs(t, notExist(syscall.ENOTDIR, "p"), store.ErrNotFound)
	})
	t.Run("another error is kept", func(t *testing.T) {
		boom := errors.New("boom")
		err := notExist(boom, "p")
		assert.ErrorIs(t, err, boom)
		assert.NotErrorIs(t, err, store.ErrNotFound)
	})
}

func TestEntry(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "h.txt"), []byte("hello"), 0o644))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755))

	t.Run("a file has its size and a version of size and modification time", func(t *testing.T) {
		fi, err := os.Stat(filepath.Join(dir, "h.txt"))
		require.NoError(t, err)
		v := "5-" + strconv.FormatInt(fi.ModTime().UnixNano(), 16)
		assert.Equal(t, store.Entry{Path: "h.txt", Size: 5, ModTime: fi.ModTime(), Version: v}, entry("h.txt", fi))
	})
	t.Run("a folder has no size and no version", func(t *testing.T) {
		fi, err := os.Stat(filepath.Join(dir, "sub"))
		require.NoError(t, err)
		assert.Equal(t, store.Entry{Path: "sub", Dir: true, ModTime: fi.ModTime()}, entry("sub", fi))
	})
}

func TestIsLink(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), nil, 0o644))
	require.NoError(t, os.Symlink("f", filepath.Join(dir, "l")))

	t.Run("a symbolic link is a link", func(t *testing.T) {
		fi, err := os.Lstat(filepath.Join(dir, "l"))
		require.NoError(t, err)
		assert.True(t, isLink(fi))
	})
	t.Run("a file is not", func(t *testing.T) {
		fi, err := os.Lstat(filepath.Join(dir, "f"))
		require.NoError(t, err)
		assert.False(t, isLink(fi))
	})
}

func TestStore_List(t *testing.T) {
	listed := func(t *testing.T) store.Store {
		s := fresh(t)
		write(t, s, "skills/go/SKILL.md", "skills/go/ref/a.md", "skills/py/SKILL.md", "knowledge/x.md", "top.md")
		require.NoError(t, s.MkdirAll(t.Context(), "skills/empty"))
		return s
	}

	t.Run("an empty root lists nothing", func(t *testing.T) {
		s := fresh(t)
		l, err := s.List(t.Context(), "", false)
		require.NoError(t, err)
		assert.Empty(t, l)
		l, err = s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Empty(t, l)
	})

	t.Run("a missing folder is not found", func(t *testing.T) {
		_, err := fresh(t).List(t.Context(), "nope", false)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("lists the direct children", func(t *testing.T) {
		s := listed(t)
		l, err := s.List(t.Context(), "", false)
		require.NoError(t, err)
		assert.Equal(t, []string{"knowledge/", "skills/", "top.md"}, paths(l))
		l, err = s.List(t.Context(), "skills", false)
		require.NoError(t, err)
		assert.Equal(t, []string{"skills/empty/", "skills/go/", "skills/py/"}, paths(l))
	})

	t.Run("lists everything below a folder recursively", func(t *testing.T) {
		l, err := listed(t).List(t.Context(), "skills/", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"skills/empty/", "skills/go/", "skills/go/SKILL.md", "skills/go/ref/",
			"skills/go/ref/a.md", "skills/py/", "skills/py/SKILL.md"}, paths(l))
	})

	t.Run("the whole tree is sorted and agrees with Stat", func(t *testing.T) {
		s := listed(t)
		l, err := s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Len(t, l, 11)
		assert.IsIncreasing(t, paths(l))
		for _, e := range l {
			if !e.Dir {
				assert.NotEmpty(t, e.Version, e.Path)
				st, err := s.Stat(t.Context(), e.Path)
				require.NoError(t, err)
				assert.Equal(t, st, e, "List and Stat agree")
			}
		}
	})

	t.Run("an empty folder lists nothing", func(t *testing.T) {
		l, err := listed(t).List(t.Context(), "skills/empty", true)
		require.NoError(t, err)
		assert.Empty(t, l)
	})

	t.Run("a missing subfolder is not found", func(t *testing.T) {
		_, err := listed(t).List(t.Context(), "skills/nope", false)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("a file is not a folder", func(t *testing.T) {
		_, err := listed(t).List(t.Context(), "top.md", false)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		s := fresh(t)
		for _, p := range badPaths {
			_, err := s.List(t.Context(), p, false)
			assert.ErrorIs(t, err, store.ErrBadPath, p)
		}
	})

	t.Run("is a plain folder: files placed by hand show, temp files do not", func(t *testing.T) {
		dir := t.TempDir()
		s := newStore(t, dir)
		require.NoError(t, s.Write(t.Context(), "skills/go/SKILL.md", []byte("x")))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", "manual.md"), []byte("m"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "skills", tmpPrefix+"123"), []byte("t"), 0o644))
		l, err := s.List(t.Context(), "skills", false)
		require.NoError(t, err)
		assert.Equal(t, []string{"skills/go/", "skills/manual.md"}, paths(l))
	})

	t.Run("a link out of the folder is not followed", func(t *testing.T) {
		e := newEscape(t)
		_, err := e.s.List(t.Context(), "out", true)
		assert.Error(t, err)
		l, err := e.s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Empty(t, l, "links are not listed, so nothing outside is described")
	})
	t.Run("a link inside the folder is not listed either", func(t *testing.T) {
		dir := t.TempDir()
		s := newStore(t, dir)
		write(t, s, "a.md")
		require.NoError(t, os.Symlink("a.md", filepath.Join(dir, "b.md")))
		l, err := s.List(t.Context(), "", false)
		require.NoError(t, err)
		assert.Equal(t, []string{"a.md"}, paths(l))
	})
}

func TestStore_walk(t *testing.T) {
	s := newStore(t, t.TempDir())
	write(t, s, "a/b/c.md", "a/d.md")

	t.Run("lists one level", func(t *testing.T) {
		var out []store.Entry
		require.NoError(t, s.walk(t.Context(), "a", false, &out))
		assert.ElementsMatch(t, []string{"a/b/", "a/d.md"}, paths(out))
	})
	t.Run("descends when recursive", func(t *testing.T) {
		var out []store.Entry
		require.NoError(t, s.walk(t.Context(), "a", true, &out))
		assert.ElementsMatch(t, []string{"a/b/", "a/b/c.md", "a/d.md"}, paths(out))
	})
	t.Run("stops when the context is done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var out []store.Entry
		assert.ErrorIs(t, s.walk(ctx, "a", true, &out), context.Canceled)
	})
	t.Run("a missing folder is not found", func(t *testing.T) {
		var out []store.Entry
		assert.ErrorIs(t, s.walk(t.Context(), "nope", false, &out), store.ErrNotFound)
	})
}

func TestStore_Stat(t *testing.T) {
	t.Run("the root is a folder", func(t *testing.T) {
		e, err := fresh(t).Stat(t.Context(), "")
		require.NoError(t, err)
		assert.True(t, e.Dir)
	})

	t.Run("describes a file", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Write(t.Context(), "skills/go/SKILL.md", []byte("# Go")))
		e, err := s.Stat(t.Context(), "skills/go/SKILL.md")
		require.NoError(t, err)
		assert.Equal(t, "skills/go/SKILL.md", e.Path)
		assert.False(t, e.Dir)
		assert.EqualValues(t, 4, e.Size)
		assert.NotEmpty(t, e.Version)
		assert.False(t, e.ModTime.IsZero())
	})

	t.Run("describes a folder without a version", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "skills/go/SKILL.md")
		d, err := s.Stat(t.Context(), "skills/go")
		require.NoError(t, err)
		assert.True(t, d.Dir)
		assert.Equal(t, "", d.Version)
	})

	t.Run("describes an empty file", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Write(t.Context(), "dir/empty.txt", nil))
		e, err := s.Stat(t.Context(), "dir/empty.txt")
		require.NoError(t, err)
		assert.False(t, e.Dir)
		assert.EqualValues(t, 0, e.Size)
	})

	t.Run("a missing path is not found", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "skills/go/SKILL.md")
		_, err := s.Stat(t.Context(), "skills/rust")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		s := fresh(t)
		for _, p := range badPaths {
			_, err := s.Stat(t.Context(), p)
			assert.ErrorIs(t, err, store.ErrBadPath, p)
		}
	})

	t.Run("the version is size and modification time", func(t *testing.T) {
		dir := t.TempDir()
		s := newStore(t, dir)
		require.NoError(t, s.Write(t.Context(), "h.txt", []byte("hello")))
		e, err := s.Stat(t.Context(), "h.txt")
		require.NoError(t, err)
		fi, err := os.Stat(filepath.Join(dir, "h.txt"))
		require.NoError(t, err)
		assert.Equal(t, "5-"+strconv.FormatInt(fi.ModTime().UnixNano(), 16), e.Version)
	})

	t.Run("a link out of the folder is not followed", func(t *testing.T) {
		e := newEscape(t)
		for _, p := range []string{"out", "out/secret.txt", "secret", "rel"} {
			_, err := e.s.Stat(t.Context(), p)
			assert.Error(t, err, p)
		}
	})
}

func TestStore_Read(t *testing.T) {
	t.Run("returns the bytes written", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Write(t.Context(), `skills\go\SKILL.md`, []byte("# Go")))
		got, err := s.Read(t.Context(), "/skills/go/SKILL.md")
		require.NoError(t, err)
		assert.Equal(t, "# Go", string(got))
	})

	t.Run("an empty file reads empty", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Write(t.Context(), "dir/empty.txt", nil))
		got, err := s.Read(t.Context(), "dir/empty.txt")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("a missing file is not found", func(t *testing.T) {
		_, err := fresh(t).Read(t.Context(), "skills/rust/SKILL.md")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("a folder is not readable", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "skills/go/SKILL.md")
		_, err := s.Read(t.Context(), "skills/go")
		assert.Error(t, err)
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		s := fresh(t)
		for _, p := range badPaths {
			_, err := s.Read(t.Context(), p)
			assert.ErrorIs(t, err, store.ErrBadPath, p)
		}
	})

	t.Run("a link out of the folder is not followed", func(t *testing.T) {
		e := newEscape(t)
		for _, p := range []string{"out/secret.txt", "secret", "rel"} {
			got, err := e.s.Read(t.Context(), p)
			assert.Error(t, err, p)
			assert.Empty(t, got, p)
		}
	})

	t.Run("a link inside the folder is followed", func(t *testing.T) {
		dir := t.TempDir()
		s := newStore(t, dir)
		write(t, s, "a/x.md")
		require.NoError(t, os.Symlink(filepath.Join("a", "x.md"), filepath.Join(dir, "l")))
		got, err := s.Read(t.Context(), "l")
		require.NoError(t, err)
		assert.Equal(t, "content of a/x.md", string(got))
	})
}

func FuzzStore_Read(f *testing.F) {
	dir := f.TempDir()
	require.NoError(f, os.WriteFile(filepath.Join(dir, "outside.txt"), []byte("secret"), 0o644))
	root := filepath.Join(dir, "store")
	s := newStore(f, root)
	require.NoError(f, s.Write(f.Context(), "a/b.md", []byte("x")))
	require.NoError(f, os.Symlink(filepath.Join("..", "outside.txt"), filepath.Join(root, "rel")))
	require.NoError(f, os.Symlink(dir, filepath.Join(root, "out")))
	for _, p := range []string{"a/b.md", `a\b.md`, "/a/b.md", "../outside.txt", "a/../../outside.txt", "rel",
		"out/outside.txt", "out/store/a/b.md", "C:/x", "a", ""} {
		f.Add(p)
	}
	f.Fuzz(func(t *testing.T, p string) {
		data, err := s.Read(t.Context(), p)
		if err == nil {
			assert.Equal(t, "x", string(data), "only the one file of the store is readable")
		}
	})
}

func TestStore_Open(t *testing.T) {
	t.Run("streams the bytes written", func(t *testing.T) {
		s := fresh(t)
		data := big()
		require.NoError(t, s.Write(t.Context(), "rows/big.bin", data))
		r, err := s.Open(t.Context(), "rows/big.bin")
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		assert.True(t, bytes.Equal(data, got), "the streamed bytes are the written ones")
	})

	t.Run("an empty file streams nothing", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Write(t.Context(), "e", nil))
		r, err := s.Open(t.Context(), "e")
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		require.NoError(t, r.Close())
		assert.Empty(t, got)
	})

	t.Run("a missing file is not found", func(t *testing.T) {
		_, err := fresh(t).Open(t.Context(), "nope")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("a folder is not openable", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "d/x.md")
		r, err := s.Open(t.Context(), "d")
		if err == nil {
			_, err = io.ReadAll(r)
			require.NoError(t, r.Close())
		}
		assert.Error(t, err)
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		s := fresh(t)
		for _, p := range append(badPaths, "") {
			_, err := s.Open(t.Context(), p)
			assert.ErrorIs(t, err, store.ErrBadPath, p)
		}
	})

	t.Run("a link out of the folder is not followed", func(t *testing.T) {
		e := newEscape(t)
		for _, p := range []string{"out/secret.txt", "secret", "rel"} {
			_, err := e.s.Open(t.Context(), p)
			assert.Error(t, err, p)
		}
	})
}

func BenchmarkStore_Read(b *testing.B) {
	s := newStore(b, b.TempDir())
	data := bytes.Repeat([]byte("x"), 64<<10)
	require.NoError(b, s.Write(b.Context(), "a/f", data))
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.Read(b.Context(), "a/f"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStore_Open(b *testing.B) {
	s := newStore(b, b.TempDir())
	data := big()
	require.NoError(b, s.Write(b.Context(), "rows/big", data))
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		r, err := s.Open(b.Context(), "rows/big")
		if err != nil {
			b.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, r); err != nil {
			b.Fatal(err)
		}
		if err := r.Close(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStore_Write(t *testing.T) {
	t.Run("replacing a file keeps its mode, an executable stays executable", func(t *testing.T) {
		dir := t.TempDir()
		f := filepath.Join(dir, "run.sh")
		require.NoError(t, os.WriteFile(f, []byte("echo one\n"), fileMode))
		require.NoError(t, os.Chmod(f, 0o755))
		before := perm(t, f)
		s := newStore(t, dir)
		require.NoError(t, s.Write(t.Context(), "run.sh", []byte("echo two\n")))
		assert.Equal(t, before, perm(t, f))
		got, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.Equal(t, "echo two\n", string(got))
	})
	t.Run("creates the parent folders", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "a/b/c.md")
		e, err := s.Stat(t.Context(), "a/b")
		require.NoError(t, err)
		assert.True(t, e.Dir)
	})

	t.Run("overwriting changes the bytes and the version", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Write(t.Context(), "a.md", []byte("one")))
		e1, err := s.Stat(t.Context(), "a.md")
		require.NoError(t, err)
		require.NoError(t, s.Write(t.Context(), "a.md", []byte("two!")))
		e2, err := s.Stat(t.Context(), "a.md")
		require.NoError(t, err)
		assert.NotEqual(t, e1.Version, e2.Version)
		assert.EqualValues(t, 4, e2.Size)
		got, err := s.Read(t.Context(), "a.md")
		require.NoError(t, err)
		assert.Equal(t, "two!", string(got))
	})

	t.Run("overwriting with as many other bytes changes the version", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Write(t.Context(), "a.md", []byte("one")))
		e1, err := s.Stat(t.Context(), "a.md")
		require.NoError(t, err)
		require.NoError(t, s.Write(t.Context(), "a.md", []byte("two")))
		e2, err := s.Stat(t.Context(), "a.md")
		require.NoError(t, err)
		assert.NotEqual(t, e1.Version, e2.Version)
	})

	t.Run("leaves nothing but the file", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "a/x.md", "a/x.md")
		l, err := s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"a/", "a/x.md"}, paths(l))
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		s := fresh(t)
		for _, p := range badPaths {
			assert.ErrorIs(t, s.Write(t.Context(), p, nil), store.ErrBadPath, p)
		}
	})

	t.Run("the root is not a file", func(t *testing.T) {
		assert.ErrorIs(t, fresh(t).Write(t.Context(), "/", []byte("x")), store.ErrBadPath)
	})

	t.Run("writes a plain file at the path", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, newStore(t, dir).Write(t.Context(), "skills/go/SKILL.md", []byte("x")))
		data, err := os.ReadFile(filepath.Join(dir, "skills", "go", "SKILL.md"))
		require.NoError(t, err)
		assert.Equal(t, "x", string(data))
	})

	t.Run("a link out of the folder is not written through", func(t *testing.T) {
		e := newEscape(t)
		assert.Error(t, e.s.Write(t.Context(), "out/new.txt", []byte("x")))
		assert.Error(t, e.s.Write(t.Context(), "out/secret.txt", []byte("x")))
		assert.Equal(t, []string{"secret.txt", "store"}, e.outside(t))
		got, err := os.ReadFile(e.secret)
		require.NoError(t, err)
		assert.Equal(t, "secret", string(got))
	})

	t.Run("a folder at the path is an error", func(t *testing.T) {
		s := newStore(t, t.TempDir())
		write(t, s, "d/x")
		assert.Error(t, s.Write(t.Context(), "d", []byte("x")))
	})
}

func FuzzStore_Write(f *testing.F) {
	dir := f.TempDir()
	root := filepath.Join(dir, "store")
	require.NoError(f, os.MkdirAll(root, 0o755))
	require.NoError(f, os.Symlink(dir, filepath.Join(root, "out")))
	s := newStore(f, root)
	for _, p := range []string{"a/b.md", `a\b.md`, "/a/b.md", "../x", "a/../../x", "out/x", "out/store/y", "C:/x",
		`\\srv\share\x`, "a", ""} {
		f.Add(p)
	}
	f.Fuzz(func(t *testing.T, p string) {
		_ = s.Write(t.Context(), p, []byte("x")) // most fuzzed paths are rejected; only the effect counts
		des, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, des, 1, "nothing is written next to the store")
		assert.Equal(t, "store", des[0].Name())
	})
}

func TestStore_WriteFrom(t *testing.T) {
	t.Run("replacing a file keeps its mode, an executable stays executable", func(t *testing.T) {
		dir := t.TempDir()
		f := filepath.Join(dir, "run.sh")
		require.NoError(t, os.WriteFile(f, []byte("echo one\n"), fileMode))
		require.NoError(t, os.Chmod(f, 0o755))
		before := perm(t, f)
		s := newStore(t, dir)
		require.NoError(t, s.WriteFrom(t.Context(), "run.sh", strings.NewReader("echo two\n")))
		assert.Equal(t, before, perm(t, f))
		got, err := os.ReadFile(f)
		require.NoError(t, err)
		assert.Equal(t, "echo two\n", string(got))
	})
	t.Run("stores a big stream", func(t *testing.T) {
		s := fresh(t)
		data := big()
		require.NoError(t, s.WriteFrom(t.Context(), "rows/big.bin", bytes.NewReader(data)))
		got, err := s.Read(t.Context(), "rows/big.bin")
		require.NoError(t, err)
		assert.True(t, bytes.Equal(data, got), "the stored bytes are the streamed ones")
		e, err := s.Stat(t.Context(), "rows/big.bin")
		require.NoError(t, err)
		assert.EqualValues(t, bigSize, e.Size)
	})

	t.Run("stores a small stream", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.WriteFrom(t.Context(), "a/s.md", bytes.NewReader([]byte("small"))))
		got, err := s.Read(t.Context(), "a/s.md")
		require.NoError(t, err)
		assert.Equal(t, "small", string(got))
	})

	t.Run("an empty stream is an empty file", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.WriteFrom(t.Context(), "e", bytes.NewReader(nil)))
		e, err := s.Stat(t.Context(), "e")
		require.NoError(t, err)
		assert.False(t, e.Dir)
		assert.EqualValues(t, 0, e.Size)
	})

	t.Run("replaces the file", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "x")
		require.NoError(t, s.WriteFrom(t.Context(), "x", bytes.NewReader([]byte("new"))))
		got, err := s.Read(t.Context(), "x")
		require.NoError(t, err)
		assert.Equal(t, "new", string(got))
	})

	t.Run("a stream that breaks off keeps the old file and leaves nothing", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "d/x")
		for _, n := range []int{10, bigSize} {
			err := s.WriteFrom(t.Context(), "d/x", brokenReader(big()[:n]))
			assert.ErrorIs(t, err, errBroken, n)
			err = s.WriteFrom(t.Context(), "d/new", brokenReader(big()[:n]))
			assert.ErrorIs(t, err, errBroken, n)
		}
		got, err := s.Read(t.Context(), "d/x")
		require.NoError(t, err)
		assert.Equal(t, "content of d/x", string(got))
		l, err := s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"d/", "d/x"}, paths(l))
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		s := fresh(t)
		for _, p := range append(badPaths, "") {
			assert.ErrorIs(t, s.WriteFrom(t.Context(), p, bytes.NewReader(nil)), store.ErrBadPath, p)
		}
	})

	t.Run("a stream that breaks off leaves no temporary file", func(t *testing.T) {
		dir := t.TempDir()
		s := newStore(t, dir)
		require.Error(t, s.WriteFrom(t.Context(), "x", io.MultiReader(strings.NewReader("part"), iotest.ErrReader(errors.New("broken")))))
		des, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Empty(t, des)
	})
}

func BenchmarkStore_Write(b *testing.B) {
	s := newStore(b, b.TempDir())
	data := bytes.Repeat([]byte("x"), 64<<10)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if err := s.Write(b.Context(), "a/f", data); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkStore_WriteFrom(b *testing.B) {
	s := newStore(b, b.TempDir())
	data := big()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if err := s.WriteFrom(b.Context(), "rows/big", bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStore_Create(t *testing.T) {
	t.Run("creates a missing file and its parents", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Create(t.Context(), "locks/index.lock", []byte("pid 1")))
		got, err := s.Read(t.Context(), "locks/index.lock")
		require.NoError(t, err)
		assert.Equal(t, "pid 1", string(got))
	})

	t.Run("an existing file is not replaced", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Create(t.Context(), "l", []byte("first")))
		assert.ErrorIs(t, s.Create(t.Context(), "l", []byte("second")), store.ErrExists)
		got, err := s.Read(t.Context(), "l")
		require.NoError(t, err)
		assert.Equal(t, "first", string(got))
	})

	t.Run("a file of Write counts as existing", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "l")
		assert.ErrorIs(t, s.Create(t.Context(), "l", nil), store.ErrExists)
	})

	t.Run("succeeds again after the file is deleted", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Create(t.Context(), "l", []byte("a")))
		require.NoError(t, s.Delete(t.Context(), "l"))
		assert.NoError(t, s.Create(t.Context(), "l", []byte("b")))
	})

	t.Run("of many at once exactly one wins", func(t *testing.T) {
		s := fresh(t)
		const n = 16
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() { errs[i] = s.Create(t.Context(), "l", []byte{byte(i)}) })
		}
		wg.Wait()
		won := -1
		for i, err := range errs {
			if err == nil {
				assert.Equal(t, -1, won, "a second winner")
				won = i
				continue
			}
			assert.ErrorIs(t, err, store.ErrExists)
		}
		require.NotEqual(t, -1, won, "a winner")
		got, err := s.Read(t.Context(), "l")
		require.NoError(t, err)
		assert.Equal(t, []byte{byte(won)}, got, "the file holds the winner's bytes")
	})

	t.Run("leaves nothing but the file", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.Create(t.Context(), "a/l", nil))
		require.ErrorIs(t, s.Create(t.Context(), "a/l", nil), store.ErrExists)
		l, err := s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"a/", "a/l"}, paths(l))
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		s := fresh(t)
		for _, p := range append(badPaths, "") {
			assert.ErrorIs(t, s.Create(t.Context(), p, nil), store.ErrBadPath, p)
		}
	})

	t.Run("a folder at the path counts as existing", func(t *testing.T) {
		s := newStore(t, t.TempDir())
		require.NoError(t, s.MkdirAll(t.Context(), "d"))
		assert.ErrorIs(t, s.Create(t.Context(), "d", nil), store.ErrExists)
	})

	t.Run("a link out of the folder is not created through", func(t *testing.T) {
		e := newEscape(t)
		assert.Error(t, e.s.Create(t.Context(), "out/new.txt", []byte("x")))
		assert.Equal(t, []string{"secret.txt", "store"}, e.outside(t))
	})
}

func TestStore_temp(t *testing.T) {
	t.Run("holds the bytes in a hidden file next to the target", func(t *testing.T) {
		dir := t.TempDir()
		s := newStore(t, dir)
		tmp, err := s.temp(t.Context(), "a/b/c.md", strings.NewReader("x"), fileMode, false)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join("a", "b"), filepath.Dir(tmp))
		assert.True(t, strings.HasPrefix(filepath.Base(tmp), tmpPrefix))
		got, err := os.ReadFile(filepath.Join(dir, tmp))
		require.NoError(t, err)
		assert.Equal(t, "x", string(got))
	})
	t.Run("a new file and its folders get the usual modes under the umask", func(t *testing.T) {
		dir := t.TempDir()
		tmp, err := newStore(t, dir).temp(t.Context(), "a/c.md", strings.NewReader("x"), fileMode, false)
		require.NoError(t, err)
		ref := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(ref, "f"), nil, fileMode))
		require.NoError(t, os.Mkdir(filepath.Join(ref, "d"), dirMode))
		assert.Equal(t, perm(t, filepath.Join(ref, "f")), perm(t, filepath.Join(dir, tmp)))
		assert.Equal(t, perm(t, filepath.Join(ref, "d")), perm(t, filepath.Join(dir, "a")))
	})
	t.Run("a kept mode is set exactly, past the umask", func(t *testing.T) {
		dir := t.TempDir()
		tmp, err := newStore(t, dir).temp(t.Context(), "c.sh", strings.NewReader("x"), 0o700, true)
		require.NoError(t, err)
		ref := filepath.Join(t.TempDir(), "f")
		require.NoError(t, os.WriteFile(ref, nil, fileMode))
		require.NoError(t, os.Chmod(ref, 0o700))
		assert.Equal(t, perm(t, ref), perm(t, filepath.Join(dir, tmp)))
	})
	t.Run("two temporary files have different names", func(t *testing.T) {
		s := newStore(t, t.TempDir())
		a, err := s.temp(t.Context(), "c.md", strings.NewReader("x"), fileMode, false)
		require.NoError(t, err)
		b, err := s.temp(t.Context(), "c.md", strings.NewReader("x"), fileMode, false)
		require.NoError(t, err)
		assert.NotEqual(t, a, b)
	})
	t.Run("a done context writes nothing", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := newStore(t, dir).temp(ctx, "a/c.md", strings.NewReader("x"), fileMode, false)
		assert.ErrorIs(t, err, context.Canceled)
		assert.NoDirExists(t, filepath.Join(dir, "a"))
	})
}

func TestStore_Delete(t *testing.T) {
	filled := func(t *testing.T) store.Store {
		s := fresh(t)
		write(t, s, "d/one.md", "d/sub/two.md", "d/sub/deeper/three.md", "keep/x.md")
		require.NoError(t, s.MkdirAll(t.Context(), "d/sub/empty"))
		return s
	}

	t.Run("removes a file and keeps its parent", func(t *testing.T) {
		s := filled(t)
		require.NoError(t, s.Delete(t.Context(), "keep/x.md"))
		_, err := s.Stat(t.Context(), "keep/x.md")
		assert.ErrorIs(t, err, store.ErrNotFound)
		e, err := s.Stat(t.Context(), "keep")
		require.NoError(t, err, "the parent survives losing its last file")
		assert.True(t, e.Dir)
	})

	t.Run("removes a folder with everything below it", func(t *testing.T) {
		s := filled(t)
		require.NoError(t, s.Delete(t.Context(), "d/sub"))
		l, err := s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"d/", "d/one.md", "keep/", "keep/x.md"}, paths(l))
	})

	t.Run("missing is not an error", func(t *testing.T) {
		assert.NoError(t, fresh(t).Delete(t.Context(), "missing/thing"))
	})

	t.Run("the root cannot be deleted", func(t *testing.T) {
		assert.ErrorIs(t, fresh(t).Delete(t.Context(), ""), store.ErrBadPath)
	})

	t.Run("a link out of the folder is removed, not what it points to", func(t *testing.T) {
		e := newEscape(t)
		require.NoError(t, e.s.Delete(t.Context(), "out"))
		require.NoError(t, e.s.Delete(t.Context(), "secret"))
		assert.Equal(t, []string{"secret.txt", "store"}, e.outside(t))
		assert.FileExists(t, e.secret)
	})
}

func TestStore_Move(t *testing.T) {
	t.Run("moves a file and creates the parents of the destination", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "a/x.md")
		require.NoError(t, s.Move(t.Context(), "a/x.md", "b/c/z.md"))
		got, err := s.Read(t.Context(), "b/c/z.md")
		require.NoError(t, err)
		assert.Equal(t, "content of a/x.md", string(got))
		_, err = s.Stat(t.Context(), "a/x.md")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})

	t.Run("an existing destination is an error", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "a/y.md", "b/c/z.md")
		assert.ErrorIs(t, s.Move(t.Context(), "a/y.md", "b/c/z.md"), store.ErrExists)
	})

	t.Run("a missing source is not found", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "a/y.md")
		assert.ErrorIs(t, s.Move(t.Context(), "a/nope.md", "q.md"), store.ErrNotFound)
	})

	t.Run("the emptied folder stays", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "a/y.md")
		require.NoError(t, s.Move(t.Context(), "a/y.md", "y.md"))
		e, err := s.Stat(t.Context(), "a")
		require.NoError(t, err)
		assert.True(t, e.Dir)
	})

	folders := func(t *testing.T) store.Store {
		s := fresh(t)
		write(t, s, "skills/go/SKILL.md", "skills/go/ref/a.md", "skills/gopher.md", "other/x")
		require.NoError(t, s.MkdirAll(t.Context(), "skills/go/empty"))
		return s
	}

	t.Run("moves a folder with its contents", func(t *testing.T) {
		s := folders(t)
		require.NoError(t, s.Move(t.Context(), "skills/go", "archive/golang"))
		l, err := s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"archive/", "archive/golang/", "archive/golang/SKILL.md", "archive/golang/empty/",
			"archive/golang/ref/", "archive/golang/ref/a.md", "other/", "other/x", "skills/", "skills/gopher.md"}, paths(l),
			"a sibling sharing the name prefix is not moved")
		got, err := s.Read(t.Context(), "archive/golang/ref/a.md")
		require.NoError(t, err)
		assert.Equal(t, "content of skills/go/ref/a.md", string(got))
	})

	t.Run("a folder cannot move into itself", func(t *testing.T) {
		assert.ErrorIs(t, folders(t).Move(t.Context(), "skills", "skills/inner"), store.ErrBadPath)
	})

	t.Run("a folder onto an existing one is an error", func(t *testing.T) {
		assert.ErrorIs(t, folders(t).Move(t.Context(), "skills", "other"), store.ErrExists)
	})

	t.Run("the root cannot be moved", func(t *testing.T) {
		assert.ErrorIs(t, fresh(t).Move(t.Context(), "", "x"), store.ErrBadPath)
	})

	t.Run("a link out of the folder is not moved through", func(t *testing.T) {
		e := newEscape(t)
		write(t, e.s, "x.md")
		assert.Error(t, e.s.Move(t.Context(), "x.md", "out/x.md"))
		assert.Error(t, e.s.Move(t.Context(), "out/secret.txt", "stolen.txt"))
		assert.Equal(t, []string{"secret.txt", "store"}, e.outside(t))
	})
}

func TestStore_MkdirAll(t *testing.T) {
	t.Run("creates the folder and its parents", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
		for _, p := range []string{"a", "a/b", "a/b/c"} {
			e, err := s.Stat(t.Context(), p)
			require.NoError(t, err, p)
			assert.True(t, e.Dir, p)
		}
	})

	t.Run("an existing folder is fine", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
		assert.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
	})

	t.Run("the root is fine", func(t *testing.T) {
		assert.NoError(t, fresh(t).MkdirAll(t.Context(), ""))
	})

	t.Run("markers never show as files", func(t *testing.T) {
		s := fresh(t)
		require.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
		l, err := s.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"a/", "a/b/", "a/b/c/"}, paths(l))
	})

	t.Run("a file with the name is an error", func(t *testing.T) {
		s := fresh(t)
		write(t, s, "f")
		assert.Error(t, s.MkdirAll(t.Context(), "f"))
	})

	t.Run("a bad path is rejected", func(t *testing.T) {
		assert.ErrorIs(t, fresh(t).MkdirAll(t.Context(), "../x"), store.ErrBadPath)
	})

	t.Run("a link out of the folder is not created through", func(t *testing.T) {
		e := newEscape(t)
		assert.Error(t, e.s.MkdirAll(t.Context(), "out/new/dir"))
		assert.Equal(t, []string{"secret.txt", "store"}, e.outside(t))
	})
}

// perm is the permission bits the system reports for the file or folder at p.
func perm(t *testing.T, p string) os.FileMode {
	t.Helper()
	info, err := os.Stat(p)
	require.NoError(t, err)
	return info.Mode().Perm()
}

func TestStore_keepMode(t *testing.T) {
	t.Run("a new file gets fileMode under the umask", func(t *testing.T) {
		mode, keep, err := newStore(t, t.TempDir()).keepMode("new.md")
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(fileMode), mode)
		assert.False(t, keep)
	})
	t.Run("an existing file keeps its permission bits", func(t *testing.T) {
		dir := t.TempDir()
		f := filepath.Join(dir, "build.sh")
		require.NoError(t, os.WriteFile(f, nil, fileMode))
		require.NoError(t, os.Chmod(f, 0o755))
		mode, keep, err := newStore(t, dir).keepMode("build.sh")
		require.NoError(t, err)
		assert.Equal(t, perm(t, f), mode)
		assert.True(t, keep)
	})
	t.Run("a folder in the place of the file is no mode to keep", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, "d"), dirMode))
		mode, keep, err := newStore(t, dir).keepMode("d")
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(fileMode), mode)
		assert.False(t, keep)
	})
}
