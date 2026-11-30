package miner

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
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

// projectFiles is the Go project of the tests: two packages, a type that
// implements an interface, a variable, a document and a README.
var projectFiles = map[string]string{
	"go.mod":     "module demo\n",
	"main.go":    "package main\n\nimport \"demo/lib\"\n\n// Run runs.\nfunc Run() int { return lib.Helper() }\n\n// Box holds a number.\ntype Box struct{ N int }\n\n// Get returns the number.\nfunc (b Box) Get() int { return b.N }\n\nfunc main() { Run() }\n",
	"lib/lib.go": "package lib\n\n// Helper helps.\nfunc Helper() int {\n\tx := 1\n\treturn x\n}\n\n// Getter gets.\ntype Getter interface{ Get() int }\n",
	"docs/a.md":  "# Rent\n\nDer Mieter zahlt die Miete am dritten Werktag jedes Monats.\n\n# Repairs\n\nSchaeden zeigt der Mieter dem Vermieter sofort an.\n",
	"README.md":  "# demo\n",
}

// open is a Miner over st with a cache folder of the test, closed when the
// test ends; nothing is indexed.
func open(t *testing.T, st store.Store) *Miner {
	t.Helper()
	m, err := Open(t.Context(), Options{Store: st, CacheDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, m.Close(context.Background())) })
	return m
}

// project is a Miner over a fresh store of newStore that holds projectFiles,
// indexed.
func project(t *testing.T) *Miner {
	t.Helper()
	st := newStore(t)
	for p, c := range projectFiles {
		require.NoError(t, st.Write(t.Context(), p, []byte(c)))
	}
	m := open(t, st)
	_, err := m.Index(t.Context(), &model.Index{}, nil)
	require.NoError(t, err)
	return m
}

// read is the content of the file p of the store of m.
func read(t *testing.T, m *Miner, p string) string {
	t.Helper()
	b, err := m.layout.Store.Read(t.Context(), p)
	require.NoError(t, err)
	return string(b)
}

func TestOpen(t *testing.T) {
	t.Run("opens a project without loading anything", func(t *testing.T) {
		m, err := Open(t.Context(), Options{Store: newStore(t), CacheDir: t.TempDir()})
		require.NoError(t, err)
		assert.False(t, m.loaded)
		assert.NoError(t, m.Close(t.Context()))
	})
	t.Run("without a store it is invalid", func(t *testing.T) {
		_, err := Open(t.Context(), Options{CacheDir: t.TempDir()})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("without a cache folder the layout is refused", func(t *testing.T) {
		_, err := Open(t.Context(), Options{Store: newStore(t)})
		assert.Error(t, err)
	})
}

func TestMiner_Close(t *testing.T) {
	t.Run("releases a loaded index", func(t *testing.T) {
		m := project(t)
		_, err := m.graph(t.Context())
		require.NoError(t, err)
		assert.NoError(t, m.Close(t.Context()))
	})
}

func TestMiner_HeadDir(t *testing.T) {
	t.Run("is the memory head folder of the workspace in the cache", func(t *testing.T) {
		m := open(t, newStore(t))
		assert.Equal(t, filepath.Join(m.layout.Cache, "knowledge", knowledge.HeadDirName), m.HeadDir())
	})
}

func TestMiner_graph(t *testing.T) {
	t.Run("loads the index once", func(t *testing.T) {
		m := project(t)
		d, err := m.graph(t.Context())
		require.NoError(t, err)
		assert.True(t, m.loaded)
		again, err := m.graph(t.Context())
		require.NoError(t, err)
		assert.Same(t, d, again)
	})
	t.Run("a project never indexed says to run index", func(t *testing.T) {
		_, err := open(t, newStore(t)).graph(t.Context())
		assert.ErrorContains(t, err, "run index first")
	})
}

func TestMiner_journal(t *testing.T) {
	t.Run("runs with the history and the seals, and drops both after", func(t *testing.T) {
		m := open(t, newStore(t))
		require.NoError(t, m.journal(t.Context(), func(d *db.DB) error {
			assert.NotNil(t, d.History)
			assert.NotNil(t, d.Seals)
			return nil
		}))
		assert.Nil(t, m.db.History)
		assert.Nil(t, m.db.Seals)
	})
	t.Run("the lock is released after an error", func(t *testing.T) {
		m := open(t, newStore(t))
		assert.ErrorIs(t, m.journal(t.Context(), func(*db.DB) error { return assert.AnError }), assert.AnError)
		assert.NoError(t, m.journal(t.Context(), func(*db.DB) error { return nil }))
	})
}

func TestMiner_mutate(t *testing.T) {
	t.Run("loads the index under the lock and saves it after", func(t *testing.T) {
		m := project(t)
		require.NoError(t, m.mutate(t.Context(), func(d *db.DB) error {
			return d.CreateFile(t.Context(), &model.File{Path: "lib/more.go", Content: "package lib\n\nfunc More() {}\n"})
		}))
		assert.True(t, m.loaded)
		other := open(t, m.layout.Store)
		_, err := other.GetFunction(t.Context(), "More")
		assert.NoError(t, err, "another Miner of the store sees the saved index")
	})
	t.Run("a failed change saves nothing", func(t *testing.T) {
		m := project(t)
		assert.ErrorIs(t, m.mutate(t.Context(), func(*db.DB) error { return assert.AnError }), assert.AnError)
		assert.False(t, m.loaded)
	})
	t.Run("a project never indexed says to run index", func(t *testing.T) {
		err := open(t, newStore(t)).mutate(t.Context(), func(*db.DB) error { return nil })
		assert.ErrorContains(t, err, "run index first")
	})
}

func TestMiner_workspace(t *testing.T) {
	t.Run("runs on the open workspace", func(t *testing.T) {
		m := open(t, newStore(t))
		require.NoError(t, m.workspace(t.Context(), func(ws *knowledge.Workspace) error {
			assert.NotNil(t, ws.Cat)
			return nil
		}))
	})
	t.Run("hands the error of fn on", func(t *testing.T) {
		m := open(t, newStore(t))
		assert.ErrorIs(t, m.workspace(t.Context(), func(*knowledge.Workspace) error { return assert.AnError }), assert.AnError)
	})
}

func TestMiner_feed(t *testing.T) {
	t.Run("a change of the workspace reaches the store", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "docs/a.md", []byte("# A\n")))
		m := open(t, st)
		require.NoError(t, m.feed(t.Context(), func(ws *knowledge.Workspace) error {
			return ws.UpdateAttrs(t.Context(), "docs", knowledge.Attrs{Level: "embed"})
		}))
		got, err := open(t, m.layout.Store).GetFolder(t.Context(), "docs", model.FolderOptions{})
		require.NoError(t, err)
		assert.Equal(t, "embed", got.Level)
	})
}

func TestDefaultCache(t *testing.T) {
	t.Run("the default data folder and its name give the same cache", func(t *testing.T) {
		a, err := DefaultCache("file:///p", "")
		require.NoError(t, err)
		b, err := DefaultCache("file:///p", ".miner")
		require.NoError(t, err)
		assert.Equal(t, a, b)
	})
	t.Run("another project gets another cache", func(t *testing.T) {
		a, err := DefaultCache("file:///p", "")
		require.NoError(t, err)
		b, err := DefaultCache("file:///q", "")
		require.NoError(t, err)
		assert.NotEqual(t, a, b)
	})
}
