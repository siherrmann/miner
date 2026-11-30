package index

import (
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/blob"
	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// R is the catalog root of the scans.
const R = "r"

// dirOf is the scanned folder of a fixture; the workspace lives beside it.
const dirOf = "proj"

// fixture is a project folder in a store with a workspace whose catalog and blobs the scans use.
type fixture struct {
	project store.Store
	cat     *catalog.Catalog
	st      *blob.Store
}

// newFixture builds a fixture on a fresh store of newStore.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	project := newStore(t)
	ws, err := knowledge.Open(ctx, project, ".miner/knowledge", t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, ws.Close(ctx)) })
	return &fixture{project: project, cat: ws.Cat, st: ws.Blobs}
}

// path is the store path of rel.
func (f *fixture) path(rel string) string { return dirOf + "/" + rel }

// write writes the project file rel.
func (f *fixture) write(t *testing.T, rel, content string) {
	t.Helper()
	require.NoError(t, f.project.Write(ctx, f.path(rel), []byte(content)))
}

// remove deletes the project file rel.
func (f *fixture) remove(t *testing.T, rel string) {
	t.Helper()
	require.NoError(t, f.project.Delete(ctx, f.path(rel)))
}

// move renames the project file from to to.
func (f *fixture) move(t *testing.T, from, to string) {
	t.Helper()
	require.NoError(t, f.project.Move(ctx, f.path(from), f.path(to)))
}

// touch writes rel again with the same bytes.
func (f *fixture) touch(t *testing.T, rel string) {
	t.Helper()
	data, err := f.project.Read(ctx, f.path(rel))
	require.NoError(t, err)
	require.NoError(t, f.project.Write(ctx, f.path(rel), data))
}

// walker lists every file below the scanned folder.
func (f *fixture) walker() walkFunc {
	return func(fn func(rel string, e store.Entry) error) error {
		es, err := f.project.List(ctx, dirOf, true)
		if err != nil {
			return err
		}
		for _, e := range es {
			if e.Dir {
				continue
			}
			if err := fn(strings.TrimPrefix(e.Path, dirOf+"/"), e); err != nil {
				return err
			}
		}
		return nil
	}
}

// scan runs scanFolder with the defaults, changed by mut.
func (f *fixture) scan(t *testing.T, mut func(*scanOptions)) ScanResult {
	t.Helper()
	o := scanOptions{Root: R, Store: f.project, Dir: dirOf, Walk: f.walker(), Blobs: f.st, DefaultPipeline: catalog.PipelineKnowledge, Actor: "t"}
	if mut != nil {
		mut(&o)
	}
	res, err := scanFolder(ctx, f.cat, o)
	require.NoError(t, err)
	return res
}

func paths(cs []Change) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Kind+":"+c.Path)
	}
	sort.Strings(out)
	return out
}

func TestScanFolder(t *testing.T) {
	t.Run("first scan adds, second one reads nothing", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.write(t, "d/b.md", "B")
		r1 := f.scan(t, nil)
		assert.Equal(t, []string{"add:a.md", "add:d/b.md"}, paths(r1.Changes))
		assert.Equal(t, 2, r1.Hashed)

		r2 := f.scan(t, nil)
		assert.Empty(t, r2.Changes)
		assert.Equal(t, 0, r2.Hashed, "unchanged size+mtime: not a single byte is read")
		assert.Equal(t, 2, r2.Statted)
		assert.Equal(t, 2, r2.Unchanged)
	})

	t.Run("modified file: only it is hashed, old version stays", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.write(t, "b.md", "B")
		f.scan(t, nil)
		f.write(t, "a.md", "A2 longer")
		r := f.scan(t, nil)
		assert.Equal(t, []string{"modify:a.md"}, paths(r.Changes))
		assert.Equal(t, 1, r.Hashed)
		assert.Equal(t, blob.Sum([]byte("A")), r.Changes[0].PrevBlob)
		ok, _ := f.st.Has(ctx, blob.Sum([]byte("A")))
		assert.True(t, ok)
	})

	t.Run("the same bytes written again are not a change", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.scan(t, nil)
		f.touch(t, "a.md")
		r := f.scan(t, nil)
		assert.Empty(t, r.Changes)
		assert.Equal(t, 1, r.Hashed, "the version changed, so the file is hashed and found identical")
		r = f.scan(t, nil)
		assert.Equal(t, 0, r.Hashed, "and the stat cache now holds the new version")
	})

	t.Run("move and rename are a row change", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "AAA")
		f.write(t, "b.md", "BBB")
		f.scan(t, nil)
		f.move(t, "a.md", "new/renamed.md")
		r := f.scan(t, nil)
		require.Len(t, r.Changes, 1)
		c := r.Changes[0]
		assert.Equal(t, "move", c.Kind)
		assert.Equal(t, "a.md", c.From)
		assert.Equal(t, "new/renamed.md", c.Path)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			_, err := tx.GetEntry(R, "a.md")
			assert.ErrorIs(t, err, catalog.ErrNotFound)
			e, err := tx.GetEntry(R, "new/renamed.md")
			require.NoError(t, err)
			assert.Equal(t, blob.Sum([]byte("AAA")), e.Blob)
			b, _ := tx.GetBlob(R, e.Blob)
			assert.Equal(t, 1, b.Refs, "a move leaves the reference count alone")
			return nil
		}))
	})

	t.Run("moved derived data survives", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "AAA")
		f.scan(t, nil)
		h := blob.Sum([]byte("AAA"))
		require.NoError(t, f.cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.ReplaceLinks(R, "defines", h, []catalog.Link{{Dst: "s0"}})
		}))
		f.move(t, "a.md", "z.md")
		f.scan(t, nil)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			ls, _ := tx.ScanLinks(R, catalog.LinkFilter{Typ: "defines"})
			assert.Len(t, ls, 1, "derived data hangs on the hash and is shared")
			return nil
		}))
	})

	t.Run("deleted file is retracted", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.scan(t, nil)
		h := blob.Sum([]byte("A"))
		require.NoError(t, f.cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.ReplaceLinks(R, "defines", h, []catalog.Link{{Dst: "s0"}})
		}))
		f.remove(t, "a.md")
		r := f.scan(t, nil)
		assert.Equal(t, []string{"delete:a.md"}, paths(r.Changes))
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			ls, _ := tx.ScanLinks(R, catalog.LinkFilter{})
			assert.Empty(t, ls)
			b, _ := tx.GetBlob(R, h)
			assert.Equal(t, 0, b.Refs)
			return nil
		}))
		ok, _ := f.st.Has(ctx, h)
		assert.True(t, ok, "the bytes stay: the journal points at them")
	})

	t.Run("two copies, one blob", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "same")
		f.write(t, "b.md", "same")
		f.scan(t, nil)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			b, _ := tx.GetBlob(R, blob.Sum([]byte("same")))
			assert.Equal(t, 2, b.Refs)
			return nil
		}))
		bs, _ := f.st.List(ctx)
		assert.Len(t, bs, 1)
	})

	t.Run("journal records the changes", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.scan(t, nil)
		f.write(t, "a.md", "A22")
		f.scan(t, nil)
		f.remove(t, "a.md")
		f.scan(t, nil)
		var ops []string
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			evs, _ := tx.Events(R, catalog.EventFilter{})
			for _, e := range evs {
				ops = append(ops, e.Op)
			}
			return nil
		}))
		assert.Equal(t, []string{"add", "update", "delete"}, ops)
		n, err := catalog.Verify(ctx, f.cat, R)
		require.NoError(t, err)
		assert.Equal(t, 3, n)
	})

	t.Run("NoJournal appends no events", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.scan(t, func(o *scanOptions) { o.NoJournal = true })
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			evs, err := tx.Events(R, catalog.EventFilter{})
			require.NoError(t, err)
			assert.Empty(t, evs)
			return nil
		}))
	})

	t.Run("sealed content is never overwritten by a scan", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "law/a.md", "original")
		f.write(t, "open.md", "o")
		f.scan(t, nil)
		require.NoError(t, f.cat.Tx(ctx, func(tx *catalog.Tx) error { _, err := seal.Seal(tx, R, "law", "u"); return err }))
		f.write(t, "law/a.md", "TAMPERED")
		f.write(t, "law/new.md", "sneaked in")
		f.write(t, "open.md", "o2")
		r := f.scan(t, nil)
		assert.Equal(t, []string{"modify:open.md"}, paths(r.Changes))
		var vs []string
		for _, v := range r.Violations {
			vs = append(vs, v.Path)
		}
		assert.ElementsMatch(t, []string{"law/a.md", "law/new.md"}, vs)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(R, "law/a.md")
			require.NoError(t, err)
			assert.Equal(t, blob.Sum([]byte("original")), e.Blob, "the catalog still holds the sealed bytes")
			_, probs, err := seal.Verify(tx, R, "")
			require.NoError(t, err)
			assert.Empty(t, probs)
			return nil
		}))
		// a deleted sealed file is reported too
		f.remove(t, "law/a.md")
		r = f.scan(t, nil)
		found := false
		for _, v := range r.Violations {
			found = found || v.Path == "law/a.md"
		}
		assert.True(t, found)
	})

	t.Run("pipeline none is not tracked", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "skip/x.md", "x")
		f.write(t, "keep/y.md", "y")
		require.NoError(t, f.cat.Tx(ctx, func(tx *catalog.Tx) error {
			if _, err := seal.EnsureRoot(tx, R, "", ""); err != nil {
				return err
			}
			require.NoError(t, seal.EnsureFolders(tx, R, "skip"))
			return seal.SetPipeline(tx, R, "skip", catalog.PipelineNone, "u")
		}))
		r := f.scan(t, nil)
		assert.Equal(t, []string{"add:keep/y.md"}, paths(r.Changes))
	})

	t.Run("Accept filters the files and CopyBlob keeps only hashes", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.go", "package a")
		f.write(t, "b.txt", "text")
		r := f.scan(t, func(o *scanOptions) {
			o.Accept = func(rel string) bool { return strings.HasSuffix(rel, ".go") }
			o.CopyBlob = func(string) bool { return false }
		})
		assert.Equal(t, []string{"add:a.go"}, paths(r.Changes))
		bs, err := f.st.List(ctx)
		require.NoError(t, err)
		assert.Empty(t, bs, "code pipeline keeps hashes only")
	})

	t.Run("a walk error fails the scan and changes nothing", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		boom := errors.New("walk broke")
		_, err := scanFolder(ctx, f.cat, scanOptions{Root: R, Store: f.project, Dir: dirOf, Blobs: f.st, DefaultPipeline: catalog.PipelineKnowledge,
			Walk: func(func(string, store.Entry) error) error { return boom }})
		assert.ErrorIs(t, err, boom)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			_, err := tx.GetEntry(R, "a.md")
			assert.ErrorIs(t, err, catalog.ErrNotFound)
			return nil
		}))
	})

	t.Run("a file that vanished while walking is absent", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		r := f.scan(t, func(o *scanOptions) {
			o.Walk = func(fn func(string, store.Entry) error) error {
				if err := fn("gone.md", store.Entry{Path: f.path("gone.md"), Size: 1}); err != nil {
					return err
				}
				return f.walker()(fn)
			}
		})
		assert.Equal(t, []string{"add:a.md"}, paths(r.Changes))
		assert.Equal(t, 1, r.Hashed)
	})

	t.Run("an ingested entry is not the scan's to delete", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.scan(t, nil)
		require.NoError(t, f.cat.Tx(ctx, func(tx *catalog.Tx) error {
			return tx.PutEntry(catalog.Entry{Root: R, Path: "handed.md", Kind: catalog.KindFile, Blob: "h", Attrs: map[string]string{catalog.AttrOrigin: catalog.OriginIngest}})
		}))
		r := f.scan(t, nil)
		assert.Empty(t, r.Changes)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			_, err := tx.GetEntry(R, "handed.md")
			assert.NoError(t, err)
			return nil
		}))
	})

	t.Run("a modified file switches between a copied blob and a hash of the tree", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.scan(t, nil)
		attrs := func() map[string]string {
			var e catalog.Entry
			require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
				var err error
				e, err = tx.GetEntry(R, "a.md")
				return err
			}))
			return e.Attrs
		}
		assert.Empty(t, attrs()["store"])

		f.write(t, "a.md", "A2")
		f.scan(t, func(o *scanOptions) { o.CopyBlob = func(string) bool { return false } })
		assert.Equal(t, "tree", attrs()["store"], "only the hash is kept: the bytes live in the working tree")

		f.write(t, "a.md", "A33")
		f.scan(t, nil)
		assert.NotContains(t, attrs(), "store", "copied again")
	})

	t.Run("OwnPipeline gives a new file its own pipeline", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.write(t, "skip.md", "S")
		r := f.scan(t, func(o *scanOptions) {
			o.OwnPipeline = func(rel string) string {
				if rel == "skip.md" {
					return catalog.PipelineNone
				}
				return catalog.PipelineCode
			}
		})
		assert.Equal(t, []string{"add:a.md"}, paths(r.Changes), "a file of pipeline none is not tracked")
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(R, "a.md")
			require.NoError(t, err)
			assert.Equal(t, catalog.PipelineCode, e.Pipeline)
			return nil
		}))
	})

	t.Run("JournalPath leaves the paths it refuses out of the journal", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.write(t, "b.md", "B")
		f.scan(t, func(o *scanOptions) { o.JournalPath = func(rel string) bool { return rel == "a.md" } })
		var journaled []string
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			evs, err := tx.Events(R, catalog.EventFilter{})
			for _, e := range evs {
				journaled = append(journaled, e.Path)
			}
			return err
		}))
		assert.Equal(t, []string{"a.md"}, journaled)
	})

	t.Run("a file moved into a pipeline none folder is deleted", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "AAA")
		f.scan(t, nil)
		require.NoError(t, f.cat.Tx(ctx, func(tx *catalog.Tx) error {
			require.NoError(t, seal.EnsureFolders(tx, R, "skip"))
			return seal.SetPipeline(tx, R, "skip", catalog.PipelineNone, "u")
		}))
		f.move(t, "a.md", "skip/a.md")
		r := f.scan(t, nil)
		assert.Empty(t, r.Changes)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			_, err := tx.GetEntry(R, "a.md")
			assert.ErrorIs(t, err, catalog.ErrNotFound)
			_, err = tx.GetEntry(R, "skip/a.md")
			assert.ErrorIs(t, err, catalog.ErrNotFound)
			b, err := tx.GetBlob(R, blob.Sum([]byte("AAA")))
			require.NoError(t, err)
			assert.Equal(t, 0, b.Refs)
			return nil
		}))
	})

	t.Run("a sealed file is not moved out", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "law/a.md", "AAA")
		f.scan(t, nil)
		require.NoError(t, f.cat.Tx(ctx, func(tx *catalog.Tx) error { _, err := seal.Seal(tx, R, "law", "u"); return err }))
		f.move(t, "law/a.md", "free.md")
		r := f.scan(t, nil)
		assert.Empty(t, r.Changes)
		require.Len(t, r.Violations, 1)
		assert.Equal(t, "law/a.md", r.Violations[0].Path)
		require.NoError(t, f.cat.View(ctx, func(tx *catalog.Tx) error {
			_, err := tx.GetEntry(R, "law/a.md")
			assert.NoError(t, err, "the sealed row stays")
			return nil
		}))
	})

	t.Run("Force rehashes everything", func(t *testing.T) {
		f := newFixture(t)
		f.write(t, "a.md", "A")
		f.scan(t, nil)
		r := f.scan(t, func(o *scanOptions) { o.Force = true })
		assert.Equal(t, 1, r.Hashed)
		assert.Empty(t, r.Changes)
	})
}

func TestScanResult_Count(t *testing.T) {
	r := ScanResult{Changes: []Change{{Kind: "add"}, {Kind: "add"}, {Kind: "delete"}}}
	t.Run("counts the changes of a kind", func(t *testing.T) {
		assert.Equal(t, 2, r.Count("add"))
		assert.Equal(t, 1, r.Count("delete"))
	})
	t.Run("a kind without changes is zero", func(t *testing.T) {
		assert.Equal(t, 0, r.Count("move"))
		assert.Equal(t, 0, ScanResult{}.Count("add"))
	})
}
