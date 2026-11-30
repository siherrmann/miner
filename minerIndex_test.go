package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/index"
	"github.com/siherrmann/miner/model"
)

func TestMiner_Index(t *testing.T) {
	st := newStore(t)
	for p, c := range projectFiles {
		require.NoError(t, st.Write(t.Context(), p, []byte(c)))
	}
	m := open(t, st)
	var lines []string
	rep, err := m.Index(t.Context(), &model.Index{}, func(s string) { lines = append(lines, s) })
	require.NoError(t, err)

	t.Run("the index, the workspace and the blacklist are written into the store", func(t *testing.T) {
		assert.Positive(t, rep.Nodes)
		for _, p := range []string{".miner/knowledge/catalog.bolt", m.layout.Blacklist(), m.layout.Index() + ".gob.index"} {
			_, err := st.Stat(t.Context(), p)
			assert.NoError(t, err, p)
		}
	})
	t.Run("emit gets what is indexed, the report is the result alone", func(t *testing.T) {
		assert.Equal(t, "Indexing ....", lines[0], "the root is named .")
		assert.Contains(t, lines, "Also honouring .gitignore")
		for _, l := range lines {
			assert.NotContains(t, l, "Successfully saved")
		}
		assert.Contains(t, rep.Text, "Successfully saved")
	})
	t.Run("a nil emit is fine and a second run is incremental", func(t *testing.T) {
		again, err := open(t, st).Index(t.Context(), &model.Index{}, nil)
		require.NoError(t, err)
		assert.False(t, again.Report.Code.Full, again.Report.Code.Reason)
	})
	t.Run("turning the ignore files off is reported", func(t *testing.T) {
		got, err := m.Index(t.Context(), &model.Index{NoGitignore: true, NoMinerignore: true}, nil)
		require.NoError(t, err)
		assert.False(t, got.GitIgnore)
		assert.False(t, got.MinerIgnore)
	})
	t.Run("the blacklist the first run wrote guards the next change", func(t *testing.T) {
		_, err := m.CreateFile(t.Context(), &model.File{Path: ".miner/x", Content: "x"})
		assert.Error(t, err)
	})
	t.Run("an unknown pipeline is invalid", func(t *testing.T) {
		_, err := m.Index(t.Context(), &model.Index{Pipeline: "text"}, nil)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_run(t *testing.T) {
	t.Run("a run without a pipeline indexes the code", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "a.go", []byte("package a\n\nfunc A() {}\n")))
		m := open(t, st)
		database, err := m.walker(t.Context())
		require.NoError(t, err)
		rep, err := m.run(t.Context(), database, index.Options{Database: database})
		require.NoError(t, err)
		assert.Positive(t, rep.Code.Parsed)
	})
}
