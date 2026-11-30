package db

import (
	"fmt"
	"os"
	"sort"
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// deltaFiles is the small project of the delta tests.
var deltaFiles = map[string]string{
	"a/a.go": `package a

func Alpha() {
	shared := 1
	Beta()
}

func Beta() {}
`,
	"b/b.go": `package b

func Beta() {}

func Gamma() {
	shared := 2
	Alpha()
}
`,
	"c/c.go": "package c\n\nfunc Delta() { Gamma() }\n",
}

// deltaOn writes the project into st, indexes it fully and returns a DB with
// a cache of its own freshly loaded from the saved index.
func deltaOn(t *testing.T, st store.Store) *DB {
	t.Helper()
	writeStore(t, st, deltaFiles)
	d := freshOn(t, st)
	require.NoError(t, d.SaveIndex(t.Context()))
	return loadOn(t, st)
}

// loadOn is a DB with a cache of its own loaded from the index of st.
func loadOn(t *testing.T, st store.Store) *DB {
	t.Helper()
	d := dbOn(t, st)
	require.NoError(t, d.LoadIndex(t.Context()))
	return d
}

// freshOn is a DB that parsed the project of st from scratch.
func freshOn(t *testing.T, st store.Store) *DB {
	t.Helper()
	d := dbOn(t, st)
	require.NoError(t, d.Index(t.Context(), ""))
	return d
}

// cwdStore is the store of the working directory.
func cwdStore(t *testing.T) store.Store {
	t.Helper()
	return folderStore(t, ".")
}

// deltaProject is deltaOn in a fresh working directory, so a test changes the
// project with plain file writes.
func deltaProject(t *testing.T) *DB {
	t.Helper()
	t.Chdir(t.TempDir())
	return deltaOn(t, cwdStore(t))
}

// loadDB is loadOn of the working directory.
func loadDB(t *testing.T) *DB { return loadOn(t, cwdStore(t)) }

// snapshot is everything observable about the graph, independent of how it was built.
func snapshot(d *DB) []string {
	var out []string
	for _, name := range d.allNames() {
		for _, n := range d.nodesNamed(name) {
			out = append(out, fmt.Sprintf("node %s %s:%d", name, n.FilePath, n.Line))
		}
		for _, v := range d.ListVariable(name, "") {
			out = append(out, fmt.Sprintf("var %s %s", name, v.FilePath))
		}
	}
	for _, e := range d.edges {
		out = append(out, fmt.Sprintf("edge %s->%s", e.Source, e.Target))
	}
	sort.Strings(out)
	return out
}

// fresh is freshOn of the working directory.
func fresh(t *testing.T) *DB { return freshOn(t, cwdStore(t)) }

func TestDB_ApplyFileChange(t *testing.T) {
	t.Run("an incremental index through the store equals a from-scratch one", func(t *testing.T) {
		st := newStore(t)
		d := deltaOn(t, st)
		writeStore(t, st, map[string]string{"a/a.go": "package a\n\nfunc Alpha() { Beta(); Zeta() }\n\nfunc Zeta() {}\n"})
		require.NoError(t, st.Delete(t.Context(), "c/c.go"))
		require.NoError(t, d.ApplyFileChange(t.Context(), "a/a.go"))
		require.NoError(t, d.ApplyFileChange(t.Context(), "c/c.go"))
		require.NoError(t, d.SaveDelta(t.Context()))
		_, err := st.Stat(t.Context(), ".miner/index.delta")
		require.NoError(t, err)
		assert.Equal(t, snapshot(freshOn(t, st)), snapshot(loadOn(t, st)), "another cache loads base + delta")
		assert.Empty(t, loadOn(t, st).nodesNamed("Delta"))
	})
	t.Run("a path that leaves the store is refused", func(t *testing.T) {
		assert.ErrorIs(t, deltaProject(t).ApplyFileChange(t.Context(), "../x.go"), store.ErrBadPath)
	})
	t.Run("a changed file equals a from-scratch index, with the delta saved and loaded", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, os.WriteFile("a/a.go", []byte("package a\n\nfunc Alpha() { Beta(); Zeta() }\n\nfunc Zeta() {}\n"), 0o644))
		require.NoError(t, d.ApplyFileChange(t.Context(), "a/a.go"))
		require.NoError(t, d.SaveDelta(t.Context()))
		assert.FileExists(t, ".miner/index.delta")
		assert.Equal(t, 1, len(d.deltaFiles))

		assert.Equal(t, snapshot(fresh(t)), snapshot(d), "in the process that made the change")
		assert.Equal(t, snapshot(fresh(t)), snapshot(loadDB(t)), "after reloading base + delta")
	})

	t.Run("a deleted file and a name shared with another file", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, os.Remove("b/b.go"))
		require.NoError(t, d.ApplyFileChange(t.Context(), "b/b.go"))
		require.NoError(t, d.SaveDelta(t.Context()))
		for _, db := range []*DB{d, loadDB(t)} {
			assert.Equal(t, []string{"a/a.go"}, locations(db, "Beta"), "Beta stays in a/a.go only")
			assert.Empty(t, db.nodesNamed("Gamma"))
			assert.Equal(t, snapshot(fresh(t)), snapshot(db))
		}
	})

	t.Run("variables of a shared name", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, os.WriteFile("b/b.go", []byte(`package b

func Beta() {}

func Gamma() {
	shared := 3
}
`), 0o644))
		require.NoError(t, d.ApplyFileChange(t.Context(), "b/b.go"))
		require.NoError(t, d.SaveDelta(t.Context()))
		assert.Equal(t, snapshot(fresh(t)), snapshot(loadDB(t)))
	})

	t.Run("successive changes accumulate in the delta", func(t *testing.T) {
		d := deltaProject(t)
		for i, body := range []string{"func Delta() {}\n\nfunc One() {}", "func Delta() { One() }\n\nfunc One() {}\n\nfunc Two() {}"} {
			require.NoError(t, os.WriteFile("c/c.go", []byte("package c\n\n"+body+"\n"), 0o644))
			d = loadDB(t)
			require.NoError(t, d.ApplyFileChange(t.Context(), "c/c.go"), i)
			require.NoError(t, d.SaveDelta(t.Context()))
		}
		require.NoError(t, os.WriteFile("a/a.go", []byte("package a\n\nfunc Alpha() {}\n"), 0o644))
		d = loadDB(t)
		require.NoError(t, d.ApplyFileChange(t.Context(), "a/a.go"))
		require.NoError(t, d.SaveDelta(t.Context()))
		assert.Equal(t, 2, len(loadDB(t).deltaFiles))
		assert.Equal(t, snapshot(fresh(t)), snapshot(loadDB(t)))
	})

	t.Run("a graph without file references is refused", func(t *testing.T) {
		d := fresh(t)
		assert.ErrorContains(t, d.ApplyFileChange(t.Context(), "a/a.go"), "per-file references")
	})
}

func locations(d *DB, name string) []string {
	var out []string
	for _, n := range d.nodesNamed(name) {
		out = append(out, n.FilePath)
	}
	sort.Strings(out)
	return out
}

func TestDB_SaveDelta(t *testing.T) {
	t.Run("past the threshold it asks for compaction, SaveIndex removes the delta", func(t *testing.T) {
		d := deltaProject(t)
		for i := 0; i <= deltaMaxFiles; i++ {
			p := fmt.Sprintf("many/f%d.go", i)
			require.NoError(t, os.MkdirAll("many", 0o755))
			require.NoError(t, os.WriteFile(p, []byte(fmt.Sprintf("package many\n\nfunc F%d() {}\n", i)), 0o644))
			require.NoError(t, d.ApplyFileChange(t.Context(), p))
		}
		assert.ErrorIs(t, d.SaveDelta(t.Context()), ErrDeltaFull)
		require.NoError(t, d.SaveIndex(t.Context()))
		assert.NoFileExists(t, ".miner/index.delta")
		assert.Equal(t, snapshot(fresh(t)), snapshot(loadDB(t)))
	})

	t.Run("a delta of a replaced base is ignored", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, os.WriteFile("c/c.go", []byte("package c\n\nfunc Stale() {}\n"), 0o644))
		require.NoError(t, d.ApplyFileChange(t.Context(), "c/c.go"))
		require.NoError(t, d.SaveDelta(t.Context()))
		raw, err := os.ReadFile(".miner/index.delta")
		require.NoError(t, err)
		// a new base that does not contain Stale (the file changed back), then the old delta reappears
		require.NoError(t, os.WriteFile("c/c.go", []byte("package c\n\nfunc Delta() {}\n"), 0o644))
		require.NoError(t, fresh(t).SaveIndex(t.Context()))
		require.NoError(t, os.WriteFile(".miner/index.delta", raw, 0o644))
		assert.Empty(t, loadDB(t).nodesNamed("Stale"))
	})

	t.Run("without a loaded base", func(t *testing.T) {
		d, _ := setupTestDB(t)
		assert.Error(t, d.SaveDelta(t.Context()))
	})
}

func TestDB_maskFile(t *testing.T) {
	t.Run("a graph that was only parsed has no references", func(t *testing.T) {
		deltaProject(t)
		_, ok := fresh(t).maskFile("a/a.go")
		assert.False(t, ok)
	})
	t.Run("drops the file's offsets and hydrates the rest of its names", func(t *testing.T) {
		d := deltaProject(t)
		names, ok := d.maskFile("b/b.go")
		require.True(t, ok)
		assert.Contains(t, names, "Beta")
		assert.Equal(t, []string{"a/a.go"}, locations(d, "Beta"))
		_, again := d.index.FileRefs["b/b.go"]
		assert.False(t, again, "masking twice is a no-op")
	})
}

func TestDB_ResetGraph(t *testing.T) {
	t.Run("drops every node and the index", func(t *testing.T) {
		d := deltaProject(t)
		require.NotEmpty(t, d.allNames())
		d.ResetGraph()
		assert.Empty(t, d.allNames())
		assert.Nil(t, d.index)
	})
}

func TestDB_refreshFiles(t *testing.T) {
	t.Run("drops deleted files and adds new ones to the index", func(t *testing.T) {
		d := deltaProject(t)
		d.refreshFiles(map[string]fileDelta{"a/a.go": {Deleted: true}, "new.go": {Nodes: fresh(t).nodes["Alpha"]}})
		assert.NotContains(t, d.index.Files, "a/a.go")
		assert.Contains(t, d.index.Files, "new.go")
	})
}

func TestDB_ensureVar(t *testing.T) {
	t.Run("indexes a known variable once per file and ignores an unknown one", func(t *testing.T) {
		d := deltaProject(t)
		d.ensureVar("shared")
		assert.Len(t, d.varIndex["shared"], 2)
		d.ensureVar("NoSuchVar")
		assert.NotContains(t, d.varIndex, "NoSuchVar")
	})
}

func TestDeltaPath(t *testing.T) {
	t.Run("the delta sits next to the index prefix", func(t *testing.T) {
		assert.Equal(t, "state/index.delta", deltaPath(Layout{Dir: "state"}))
	})
}

func TestDB_removeDelta(t *testing.T) {
	t.Run("removes the delta file and tolerates a missing one", func(t *testing.T) {
		d := dbOn(t, newStore(t))
		writeStore(t, d.Layout.Store, map[string]string{deltaPath(d.Layout): "x"})
		require.NoError(t, d.removeDelta(t.Context()))
		_, err := d.Layout.Store.Stat(t.Context(), deltaPath(d.Layout))
		assert.ErrorIs(t, err, store.ErrNotFound)
		assert.NoError(t, d.removeDelta(t.Context()))
	})
}

func TestDB_unlinkFile(t *testing.T) {
	t.Run("drops the base offsets of the file and names what it defines", func(t *testing.T) {
		d := deltaProject(t)
		names := d.unlinkFile("b/b.go")
		assert.ElementsMatch(t, []string{"Beta", "Gamma"}, names)
		assert.NotContains(t, d.index.NodeOffsets, "Gamma", "Gamma lived only in b/b.go")
		assert.Len(t, d.index.NodeOffsets["Beta"], 1, "a/a.go's Beta stays")
		assert.Len(t, d.index.VarOffsets["shared"], 1, "a/a.go's variable stays")
		assert.NotContains(t, d.index.FileRefs, "b/b.go")
	})
	t.Run("an unknown file has nothing to unlink", func(t *testing.T) {
		d := deltaProject(t)
		before := len(d.index.NodeOffsets)
		assert.Empty(t, d.unlinkFile("none.go"))
		assert.Len(t, d.index.NodeOffsets, before)
	})
	t.Run("names noted by a parse in this run count too", func(t *testing.T) {
		d := deltaProject(t)
		d.noteNames("new.go", []*model.Node{{Name: "Fresh"}})
		assert.Equal(t, []string{"Fresh"}, d.unlinkFile("new.go"))
	})
}

func TestDB_noteNames(t *testing.T) {
	t.Run("remembers the names of a file, replacing what was noted before", func(t *testing.T) {
		d, err := New(nil)
		require.NoError(t, err)
		d.noteNames("a.go", []*model.Node{{Name: "A"}, {Name: "B"}})
		assert.Equal(t, map[string]bool{"A": true, "B": true}, d.fileNames["a.go"])
		d.noteNames("a.go", []*model.Node{{Name: "C"}})
		assert.Equal(t, map[string]bool{"C": true}, d.fileNames["a.go"])
	})
}

func TestDB_takeParsed(t *testing.T) {
	t.Run("the top-level nodes the last parse of the file produced", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, os.WriteFile("c/c.go", []byte("package c\n\nfunc Delta() {}\n\nfunc Epsilon() {}\n"), 0o644))
		require.NoError(t, d.ApplyFileChange(t.Context(), "c/c.go"))
		var names []string
		for _, n := range d.takeParsed("c/c.go") {
			assert.Equal(t, "c/c.go", n.FilePath)
			names = append(names, n.Name)
		}
		assert.ElementsMatch(t, []string{"Delta", "Epsilon"}, names)
	})
	t.Run("nothing for a file not parsed in this run", func(t *testing.T) {
		assert.Empty(t, deltaProject(t).takeParsed("a/a.go"))
	})
}

func TestDB_applyDelta(t *testing.T) {
	t.Run("no delta file leaves the base as it is", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, d.applyDelta(t.Context()))
		assert.Zero(t, len(d.deltaFiles))
	})
	t.Run("folds a saved delta into a freshly loaded base", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, os.WriteFile("c/c.go", []byte("package c\n\nfunc Zeta() {}\n"), 0o644))
		require.NoError(t, d.ApplyFileChange(t.Context(), "c/c.go"))
		require.NoError(t, d.SaveDelta(t.Context()))

		base := loadDB(t)
		assert.Equal(t, 1, len(base.deltaFiles))
		assert.Equal(t, []string{"c/c.go"}, locations(base, "Zeta"))
		assert.Empty(t, base.nodesNamed("Delta"))
	})
	t.Run("a delta that does not decode is an error", func(t *testing.T) {
		d := deltaProject(t)
		require.NoError(t, os.WriteFile(".miner/index.delta", []byte("not gob"), 0o644))
		assert.ErrorContains(t, d.applyDelta(t.Context()), "decode index delta")
	})
}

// FuzzDB_applyDelta feeds arbitrary bytes as the delta file of a loaded index:
// it may be refused, never panic.
func FuzzDB_applyDelta(f *testing.F) {
	st := newStore(f)
	writeStore(f, st, map[string]string{
		"a/a.go": "package a\n\nfunc Alpha() {\n\tshared := 1\n\tBeta()\n}\n\nfunc Beta() {}\n",
		"b/b.go": "package b\n\nfunc Gamma() { Alpha() }\n",
	})
	d := dbOn(f, st)
	require.NoError(f, d.Index(f.Context(), ""))
	require.NoError(f, d.SaveIndex(f.Context()))

	loaded := dbOn(f, st)
	require.NoError(f, loaded.LoadIndex(f.Context()))
	writeStore(f, st, map[string]string{"b/b.go": "package b\n\nfunc Other() { shared := 2 }\n"})
	require.NoError(f, loaded.ApplyFileChange(f.Context(), "b/b.go"))
	require.NoError(f, loaded.SaveDelta(f.Context()))
	valid := readStore(f, st, deltaPath(loaded.Layout))

	f.Add([]byte(valid))
	f.Add([]byte{})
	f.Add([]byte("not gob"))
	f.Add([]byte(valid[:len(valid)/2]))
	f.Fuzz(func(t *testing.T, raw []byte) {
		require.NoError(t, st.Write(t.Context(), deltaPath(loaded.Layout), raw))
		db, err := New(nil)
		require.NoError(t, err)
		require.NoError(t, db.UseLayout(t.Context(), loaded.Layout))
		_ = db.LoadIndex(t.Context()) // refusing the delta is fine, panicking is not
		_ = db.Close()
	})
}
