package knowledge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/rowstore"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// knowledge is the workspace folder of the tests, as the miner's layout puts it.
const knowledge = ".miner/knowledge"

// openOn opens the workspace of st with the cache folder cache, closed when the
// test ends; its events are signed by "tester".
func openOn(t testing.TB, st store.Store, cache string) *Workspace {
	t.Helper()
	ws, err := Open(t.Context(), st, knowledge, cache)
	require.NoError(t, err)
	ws.Actor = "tester"
	// The test's context has ended when cleanups run.
	t.Cleanup(func() { _ = ws.Close(context.Background()) })
	return ws
}

// newWS opens a fresh workspace on a local store.
func newWS(t testing.TB) *Workspace {
	t.Helper()
	return openOn(t, newStore(t), t.TempDir())
}

func TestStateOf(t *testing.T) {
	t.Run("a missing file is the zero state", func(t *testing.T) {
		st, err := stateOf(filepath.Join(t.TempDir(), "nope"))
		require.NoError(t, err)
		assert.Equal(t, fileState{}, st)
	})
	t.Run("a file has its size and modification time", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "f")
		require.NoError(t, os.WriteFile(f, []byte("abc"), 0o600))
		st, err := stateOf(f)
		require.NoError(t, err)
		assert.EqualValues(t, 3, st.size)
		assert.NotZero(t, st.mtime)
	})
}

func TestOpen(t *testing.T) {
	t.Run("creates the catalog and the root folder", func(t *testing.T) {
		ws := openOn(t, newStore(t), t.TempDir())
		var es []catalog.Entry
		require.NoError(t, ws.Cat.View(t.Context(), func(tx *catalog.Tx) error {
			var err error
			es, err = tx.ScanEntries(ws.RootID, "", catalog.EntryFilter{})
			return err
		}))
		require.Len(t, es, 1, "the root folder exists from the start, nothing else")
		assert.Equal(t, catalog.KindFolder, es[0].Kind)
		assert.Equal(t, defaultRoot, ws.RootID)
	})
	t.Run("reopening keeps the content", func(t *testing.T) {
		st, cache := newStore(t), t.TempDir()
		ws, err := Open(t.Context(), st, knowledge, cache)
		require.NoError(t, err)
		_, err = ws.Put(t.Context(), "a.md", []byte("a"), "")
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		ws = openOn(t, st, cache)
		got, err := ws.Blobs.Get(t.Context(), entry(t, ws, "a.md").Blob)
		require.NoError(t, err)
		assert.Equal(t, "a", string(got))
	})
	t.Run("a workspace on another cache sees what the first one closed", func(t *testing.T) {
		st := newStore(t)
		a, err := Open(t.Context(), st, knowledge, t.TempDir())
		require.NoError(t, err)
		_, err = a.Put(t.Context(), "a.md", []byte("from a"), "")
		require.NoError(t, err)
		require.NoError(t, a.Close(t.Context()))
		b := openOn(t, st, t.TempDir())
		got, err := b.Blobs.Get(t.Context(), entry(t, b, "a.md").Blob)
		require.NoError(t, err)
		assert.Equal(t, "from a", string(got))
	})
	t.Run("a cache that is behind the store is brought up to date", func(t *testing.T) {
		st, cacheB := newStore(t), t.TempDir()
		b, err := Open(t.Context(), st, knowledge, cacheB)
		require.NoError(t, err)
		require.NoError(t, b.Close(t.Context()))
		a, err := Open(t.Context(), st, knowledge, t.TempDir())
		require.NoError(t, err)
		_, err = a.Put(t.Context(), "new.md", []byte("n"), "")
		require.NoError(t, err)
		require.NoError(t, a.Close(t.Context()))
		b = openOn(t, st, cacheB)
		assert.Equal(t, catalog.KindFile, entry(t, b, "new.md").Kind)
	})
	t.Run("the catalog and the blobs live in the store", func(t *testing.T) {
		st := newStore(t)
		ws, err := Open(t.Context(), st, knowledge, t.TempDir())
		require.NoError(t, err)
		r, err := ws.Put(t.Context(), "a.md", []byte("a"), "")
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		_, err = st.Stat(t.Context(), knowledge+"/"+catalog.FileName)
		assert.NoError(t, err)
		_, err = st.Stat(t.Context(), knowledge+"/blobs/"+r.Blob[:2]+"/"+r.Blob)
		assert.NoError(t, err)
	})
	t.Run("a folder outside the store is refused", func(t *testing.T) {
		_, err := Open(t.Context(), newStore(t), "../k", t.TempDir())
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("a cache folder that is a file fails", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(f, []byte("x"), 0o600))
		_, err := Open(t.Context(), newStore(t), knowledge, f)
		assert.Error(t, err)
	})
}

func TestDefaultActor(t *testing.T) {
	t.Run("USERNAME wins", func(t *testing.T) {
		t.Setenv("USERNAME", "win")
		t.Setenv("USER", "unix")
		assert.Equal(t, "win", defaultActor())
	})
	t.Run("USER without USERNAME", func(t *testing.T) {
		t.Setenv("USERNAME", "")
		t.Setenv("USER", "unix")
		assert.Equal(t, "unix", defaultActor())
	})
	t.Run("miner without either", func(t *testing.T) {
		t.Setenv("USERNAME", "")
		t.Setenv("USER", "")
		assert.Equal(t, "miner", defaultActor())
	})
}

func TestWorkspace_ensureRoot(t *testing.T) {
	ctx := context.Background()
	t.Run("an existing root is left alone", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "", Attrs{Pipeline: catalog.PipelineKnowledge}))
		require.NoError(t, ws.ensureRoot(ctx))
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(ws.RootID, "")
			require.NoError(t, err)
			assert.Equal(t, catalog.PipelineKnowledge, e.PipelineEff)
			return nil
		}))
	})
	t.Run("a missing root is created", func(t *testing.T) {
		ws := newWS(t)
		ws.RootID = "other"
		require.NoError(t, ws.ensureRoot(ctx))
		require.NoError(t, ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			_, err := tx.GetEntry("other", "")
			assert.NoError(t, err)
			return nil
		}))
	})
	t.Run("a catalog error is returned, not taken as an existing root", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.Close(ctx))
		assert.Error(t, ws.ensureRoot(ctx))
	})
}

func TestWorkspace_Close(t *testing.T) {
	t.Run("the catalog is unusable after close", func(t *testing.T) {
		ws, err := Open(t.Context(), newStore(t), knowledge, t.TempDir())
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		_, err = ws.Events(t.Context(), catalog.EventFilter{})
		assert.Error(t, err)
	})
	t.Run("an unchanged catalog is not pushed", func(t *testing.T) {
		st := newStore(t)
		ws, err := Open(t.Context(), st, knowledge, t.TempDir())
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		before, err := st.Stat(t.Context(), knowledge+"/"+catalog.FileName)
		require.NoError(t, err)
		ws, err = Open(t.Context(), st, knowledge, t.TempDir())
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		after, err := st.Stat(t.Context(), knowledge+"/"+catalog.FileName)
		require.NoError(t, err)
		assert.Equal(t, before.Version, after.Version)
	})
	t.Run("a changed catalog is pushed", func(t *testing.T) {
		st := newStore(t)
		ws, err := Open(t.Context(), st, knowledge, t.TempDir())
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		before, err := st.Stat(t.Context(), knowledge+"/"+catalog.FileName)
		require.NoError(t, err)
		ws, err = Open(t.Context(), st, knowledge, t.TempDir())
		require.NoError(t, err)
		_, err = ws.Put(t.Context(), "a.md", []byte("a"), "")
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		after, err := st.Stat(t.Context(), knowledge+"/"+catalog.FileName)
		require.NoError(t, err)
		assert.NotEqual(t, before.Version, after.Version)
	})
}

func TestWorkspace_HeadDir(t *testing.T) {
	t.Run("is local, in the cache, and never in the store", func(t *testing.T) {
		st, cache := newStore(t), t.TempDir()
		ws := openOn(t, st, cache)
		assert.Equal(t, filepath.Join(cache, HeadDirName), ws.HeadDir())
		require.NoError(t, os.MkdirAll(ws.HeadDir(), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(ws.HeadDir(), "state"), []byte("x"), 0o600))
		_, err := ws.Put(t.Context(), "a.md", []byte("a"), "")
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		_, err = st.Stat(t.Context(), knowledge+"/"+HeadDirName)
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestWorkspace_OpenRow(t *testing.T) {
	t.Run("rows pushed by one workspace are opened by another", func(t *testing.T) {
		st := newStore(t)
		a := openOn(t, st, t.TempDir())
		rs, err := a.OpenRow(t.Context(), "sig")
		require.NoError(t, err)
		require.NoError(t, rs.Put("k", []int32{1, 2}, []float32{1, 2, 3, 4}))
		require.NoError(t, rs.Close())
		require.NoError(t, a.PushRows(t.Context(), "sig"))
		b := openOn(t, st, t.TempDir())
		rs, err = b.OpenRow(t.Context(), "sig")
		require.NoError(t, err)
		defer rs.Close()
		assert.Empty(t, rs.Missing([]string{"k"}))
	})
	t.Run("an empty signature is invalid", func(t *testing.T) {
		_, err := newWS(t).OpenRow(t.Context(), "")
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestWorkspace_PushRows(t *testing.T) {
	t.Run("uploads the files of the row store", func(t *testing.T) {
		st := newStore(t)
		ws := openOn(t, st, t.TempDir())
		rs, err := ws.OpenRow(t.Context(), "sig")
		require.NoError(t, err)
		require.NoError(t, rs.Put("k", []int32{1}, []float32{1}))
		require.NoError(t, rs.Close())
		require.NoError(t, ws.PushRows(t.Context(), "sig"))
		for _, f := range rowstore.Files("sig") {
			_, err := st.Stat(t.Context(), knowledge+"/rows/"+f)
			assert.NoError(t, err, f)
		}
	})
	t.Run("a store without rows uploads its empty data file only", func(t *testing.T) {
		st := newStore(t)
		ws := openOn(t, st, t.TempDir())
		rs, err := ws.OpenRow(t.Context(), "sig")
		require.NoError(t, err)
		require.NoError(t, rs.Close())
		require.NoError(t, ws.PushRows(t.Context(), "sig"))
		files := rowstore.Files("sig")
		_, err = st.Stat(t.Context(), knowledge+"/rows/"+files[0])
		assert.NoError(t, err, "the data file")
		_, err = st.Stat(t.Context(), knowledge+"/rows/"+files[1])
		assert.ErrorIs(t, err, store.ErrNotFound, "no meta file before the first put")
	})
}

func TestWorkspace_Cache(t *testing.T) {
	t.Run("is the cache of the workspace folder", func(t *testing.T) {
		cache := t.TempDir()
		ws := openOn(t, newStore(t), cache)
		assert.Equal(t, cache, ws.Cache().Dir())
	})
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"a/b":                   "a/b",
		"./a//b/":               "a/b",
		"/a":                    "a",
		".":                     "",
		"":                      "",
		"/":                     "",
		"a/../b":                "b",
		"../x":                  "x",
		filepath.Join("a", "b"): "a/b",
	} {
		t.Run("normalizes "+in, func(t *testing.T) {
			got, err := Clean(in)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
	t.Run("a backslash is a separator only where the system uses it", func(t *testing.T) {
		got, err := Clean(`a\b`)
		require.NoError(t, err)
		if filepath.Separator == '\\' {
			assert.Equal(t, "a/b", got)
		} else {
			assert.Equal(t, `a\b`, got)
		}
	})
	t.Run("a NUL byte is invalid", func(t *testing.T) {
		_, err := Clean("a\x00b")
		assert.ErrorIs(t, err, errInvalid)
	})
}

func FuzzClean(f *testing.F) {
	for _, s := range []string{"a/b", "./a//b/", "/a", ".", "", "a/../b", "../x", `a\b`, "a\x00b", "../../..//./"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		c, err := Clean(p)
		if err != nil {
			return
		}
		assert.LessOrEqual(t, len(c), len(p)+1)
		assert.False(t, strings.HasPrefix(c, "/"), c)
		for _, seg := range strings.Split(c, "/") {
			assert.NotContains(t, []string{".", ".."}, seg, c)
		}
		again, err := Clean(c)
		require.NoError(t, err)
		assert.Equal(t, c, again, "clean is idempotent")
	})
}

// fillCatalog gives the workspace a catalog of a real project's size: files
// entries, their blob rows and events, and one vector row per file, written
// in batches straight into the catalog (the blobs themselves do not matter
// for the cost of the catalog file).
func fillCatalog(b *testing.B, ws *Workspace, files int) {
	b.Helper()
	vec := make([]byte, 1536) // 768 dimensions in float16
	for lo := 0; lo < files; lo += 1000 {
		require.NoError(b, ws.Cat.Tx(b.Context(), func(tx *catalog.Tx) error {
			for i := lo; i < min(lo+1000, files); i++ {
				p := fmt.Sprintf("src/pkg%03d/file%05d.go", i/50, i)
				h := blob.Sum([]byte(p))
				if err := tx.PutEntry(catalog.Entry{Root: ws.RootID, Path: p, Kind: catalog.KindFile, Blob: h, Size: 4096, Version: strconv.Itoa(i), SealEff: catalog.SealOpen}); err != nil {
					return err
				}
				if err := tx.PutBlob(catalog.BlobRow{Root: ws.RootID, Hash: h, Size: 4096, Refs: 1}); err != nil {
					return err
				}
				if _, err := tx.AppendEvent(catalog.Event{Root: ws.RootID, Op: "add", Path: p, Blob: h, Actor: "bench"}); err != nil {
					return err
				}
				for j := range 4 {
					vec[0], vec[1] = byte(i), byte(j)
					if err := tx.PutRow(ws.RootID, catalog.TableVec, fmt.Sprintf("%s-%d", h, j), vec); err != nil {
						return err
					}
				}
			}
			return nil
		}))
	}
}

// BenchmarkOpen is the cost of one open+save of a workspace of a real
// project's size on store/local: Open (pull: one Stat while the cache is
// current), one write transaction, Close (push: the whole catalog file is
// copied to the store). "cold" starts on an empty cache folder each time, as
// a fresh machine does (download, then upload).
func BenchmarkOpen(b *testing.B) {
	st := folderStore(b, b.TempDir())
	cache := b.TempDir()
	ws, err := Open(b.Context(), st, knowledge, cache)
	require.NoError(b, err)
	fillCatalog(b, ws, 3000)
	require.NoError(b, ws.Close(b.Context()))
	e, err := st.Stat(b.Context(), knowledge+"/"+catalog.FileName)
	require.NoError(b, err)
	b.Logf("catalog.bolt: %d MiB", e.Size>>20)
	cycle := func(b *testing.B, cache string, i int) {
		ws, err := Open(b.Context(), st, knowledge, cache)
		require.NoError(b, err)
		require.NoError(b, ws.Cat.Tx(b.Context(), func(tx *catalog.Tx) error {
			return tx.PutRow(ws.RootID, catalog.TableMeta, "bench", []byte(strconv.Itoa(i)))
		}))
		require.NoError(b, ws.Close(b.Context()))
	}
	b.Run("warm", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(e.Size)
		i := 0
		for b.Loop() {
			cycle(b, cache, i)
			i++
		}
	})
	b.Run("cold", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(e.Size)
		i := 0
		for b.Loop() {
			cycle(b, b.TempDir(), i)
			i++
		}
	})
}

// BenchmarkWorkspace_PushRows is the cost of storing the rows of one more atom
// in a row store of a real project's size: the whole data file is pushed.
func BenchmarkWorkspace_PushRows(b *testing.B) {
	ws := openOn(b, folderStore(b, b.TempDir()), b.TempDir())
	rs, err := ws.OpenRow(b.Context(), "sig")
	require.NoError(b, err)
	tokens, rows := make([]int32, 256), make([]float32, 256*1024)
	for i := range 64 { // 64 MiB of rows
		require.NoError(b, rs.Put(strconv.Itoa(i), tokens, rows))
	}
	require.NoError(b, rs.Close())
	require.NoError(b, ws.PushRows(b.Context(), "sig"))
	b.ReportAllocs()
	i := 64
	for b.Loop() {
		rs, err := ws.OpenRow(b.Context(), "sig")
		require.NoError(b, err)
		require.NoError(b, rs.Put(strconv.Itoa(i), tokens[:1], rows[:1024]))
		require.NoError(b, rs.Close())
		require.NoError(b, ws.PushRows(b.Context(), "sig"))
		i++
	}
}
