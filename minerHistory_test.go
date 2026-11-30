package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/db"
	"github.com/siherrmann/miner/model"
)

func TestMiner_CreateMarker(t *testing.T) {
	m := project(t)
	t.Run("names the head of the history: the latest change, as get status reports it", func(t *testing.T) {
		_, err := m.CreateFile(t.Context(), &model.File{Path: "b.md", Content: "b\n"})
		require.NoError(t, err)
		mk, err := m.CreateMarker(t.Context(), &model.Marker{Name: "good"})
		require.NoError(t, err)
		st, err := m.GetStatus(t.Context())
		require.NoError(t, err)
		assert.Equal(t, st.Head, mk.Seq, "the marker event itself is no change")
	})
	t.Run("a number is no marker name", func(t *testing.T) {
		_, err := m.CreateMarker(t.Context(), &model.Marker{Name: "42"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("works in a project never indexed", func(t *testing.T) {
		_, err := open(t, newStore(t)).CreateMarker(t.Context(), &model.Marker{Name: "start"})
		assert.NoError(t, err)
	})
}

func TestMiner_DeleteMarker(t *testing.T) {
	m := project(t)
	_, err := m.CreateMarker(t.Context(), &model.Marker{Name: "good"})
	require.NoError(t, err)
	t.Run("the marker is gone", func(t *testing.T) {
		require.NoError(t, m.DeleteMarker(t.Context(), "good"))
		_, err := m.GetMarker(t.Context(), "good")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
	t.Run("an unknown marker is an error", func(t *testing.T) {
		assert.Error(t, m.DeleteMarker(t.Context(), "nope"))
	})
}

func TestMiner_GetMarker(t *testing.T) {
	m := project(t)
	_, err := m.CreateMarker(t.Context(), &model.Marker{Name: "good"})
	require.NoError(t, err)
	t.Run("the sequence number it names", func(t *testing.T) {
		mk, err := m.GetMarker(t.Context(), "good")
		require.NoError(t, err)
		assert.Equal(t, "good", mk.Name)
	})
	t.Run("an unknown marker is not found", func(t *testing.T) {
		_, err := m.GetMarker(t.Context(), "nope")
		assert.ErrorIs(t, err, model.ErrNotFound)
	})
}

func TestMiner_ListMarker(t *testing.T) {
	m := project(t)
	t.Run("none before any is created", func(t *testing.T) {
		got, err := open(t, newStore(t)).ListMarker(t.Context())
		require.NoError(t, err)
		assert.Empty(t, got)
	})
	t.Run("oldest first", func(t *testing.T) {
		_, err := m.CreateMarker(t.Context(), &model.Marker{Name: "b"})
		require.NoError(t, err)
		_, err = m.CreateFile(t.Context(), &model.File{Path: "c.md", Content: "c\n"})
		require.NoError(t, err)
		_, err = m.CreateMarker(t.Context(), &model.Marker{Name: "a"})
		require.NoError(t, err)
		got, err := m.ListMarker(t.Context())
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "b", got[0].Name)
		assert.Equal(t, "a", got[1].Name)
	})
}

func TestMiner_RevertMarker(t *testing.T) {
	m := project(t)
	_, err := m.CreateMarker(t.Context(), &model.Marker{Name: "good"})
	require.NoError(t, err)
	_, err = m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "# broken\n"})
	require.NoError(t, err)
	t.Run("brings the files back to the marker", func(t *testing.T) {
		touched, err := m.RevertMarker(t.Context(), "good")
		require.NoError(t, err)
		assert.Equal(t, []string{"README.md"}, touched)
		assert.Equal(t, "# demo\n", read(t, m, "README.md"))
	})
}

func TestMiner_GetChange(t *testing.T) {
	m := project(t)
	_, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "# new\n"})
	require.NoError(t, err)
	changes, err := m.ListChange(t.Context(), model.ChangeFilter{Path: "README.md"})
	require.NoError(t, err)
	require.Len(t, changes, 1)
	t.Run("the change with the content before and after", func(t *testing.T) {
		c, err := m.GetChange(t.Context(), changes[0].Seq)
		require.NoError(t, err)
		assert.Equal(t, model.OpUpdate, c.Op)
		assert.Equal(t, "# demo\n", c.OldContent)
		assert.Equal(t, "# new\n", c.NewContent)
	})
	t.Run("an unknown sequence is an error", func(t *testing.T) {
		_, err := m.GetChange(t.Context(), 9999)
		assert.Error(t, err)
	})
}

func TestMiner_ListChange(t *testing.T) {
	m := project(t)
	_, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "# new\n"})
	require.NoError(t, err)
	_, err = m.UpdateFile(t.Context(), &model.File{Path: "go.mod", Content: "module other\n"})
	require.NoError(t, err)
	t.Run("the changes of one file", func(t *testing.T) {
		got, err := m.ListChange(t.Context(), model.ChangeFilter{Path: "go.mod"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "go.mod", got[0].Path)
	})
	t.Run("a negative after is invalid", func(t *testing.T) {
		_, err := m.ListChange(t.Context(), model.ChangeFilter{After: -1})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("a project without a history has none", func(t *testing.T) {
		got, err := open(t, newStore(t)).ListChange(t.Context(), model.ChangeFilter{})
		require.NoError(t, err)
		assert.Empty(t, got)
	})
}

func TestMiner_RevertChange(t *testing.T) {
	m := project(t)
	_, err := m.UpdateFile(t.Context(), &model.File{Path: "README.md", Content: "# new\n"})
	require.NoError(t, err)
	changes, err := m.ListChange(t.Context(), model.ChangeFilter{Path: "README.md"})
	require.NoError(t, err)
	t.Run("undoes the change", func(t *testing.T) {
		p, err := m.RevertChange(t.Context(), changes[0].Seq)
		require.NoError(t, err)
		assert.Equal(t, "README.md", p)
		assert.Equal(t, "# demo\n", read(t, m, "README.md"))
	})
}

func TestMiner_history(t *testing.T) {
	t.Run("a project without a history runs nothing and creates none", func(t *testing.T) {
		m := open(t, newStore(t))
		ran := false
		require.NoError(t, m.history(t.Context(), func(*db.History) error {
			ran = true
			return nil
		}))
		assert.False(t, ran)
		exists, err := m.layout.HistoryExists(t.Context())
		require.NoError(t, err)
		assert.False(t, exists)
	})
	t.Run("runs on the history of an indexed project", func(t *testing.T) {
		m := project(t)
		assert.ErrorIs(t, m.history(t.Context(), func(*db.History) error { return assert.AnError }), assert.AnError)
	})
}
