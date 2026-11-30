package miner

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/core/feed"
	"github.com/siherrmann/miner/core/ingest"
	"github.com/siherrmann/miner/model"
)

// ticket is a document of the scope tickets with two atoms.
func ticket(origin string) model.Doc {
	return model.Doc{Scope: "tickets", Origin: origin, Atoms: []model.DocAtom{
		{Text: "The login page returns an error after the password reset."},
		{Text: "Workaround: clear the session cookie and sign in again."},
	}}
}

func TestMiner_CreateDoc(t *testing.T) {
	m := open(t, newStore(t))
	t.Run("stores the document in its scope", func(t *testing.T) {
		d := ticket("4711")
		rep, err := m.CreateDoc(t.Context(), &d)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Added)
		assert.Equal(t, 2, rep.AtomsNew)
	})
	t.Run("the same document again changes nothing", func(t *testing.T) {
		d := ticket("4711")
		rep, err := m.CreateDoc(t.Context(), &d)
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Unchanged)
	})
	t.Run("a document without an origin is invalid", func(t *testing.T) {
		_, err := m.CreateDoc(t.Context(), &model.Doc{Scope: "tickets"})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_UpdateDoc(t *testing.T) {
	m := open(t, newStore(t))
	a, b := ticket("a"), ticket("b")
	_, err := m.CreateDoc(t.Context(), &a)
	require.NoError(t, err)
	t.Run("the scope holds exactly the documents given", func(t *testing.T) {
		rep, err := m.UpdateDoc(t.Context(), "tickets", []model.Doc{b})
		require.NoError(t, err)
		assert.Equal(t, 1, rep.Added)
		assert.Equal(t, 1, rep.Removed)
		got, err := m.ListDoc(t.Context(), "tickets")
		require.NoError(t, err)
		assert.Equal(t, []string{"b"}, got)
	})
	t.Run("a document of another scope is invalid", func(t *testing.T) {
		other := ticket("c")
		other.Scope = "wiki"
		_, err := m.UpdateDoc(t.Context(), "tickets", []model.Doc{other})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("documents with different signatures are invalid", func(t *testing.T) {
		c := ticket("c")
		c.VectorSig = "emb"
		_, err := m.UpdateDoc(t.Context(), "tickets", []model.Doc{b, c})
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestMiner_ListDoc(t *testing.T) {
	m := open(t, newStore(t))
	t.Run("the origins of the scope, sorted", func(t *testing.T) {
		for _, o := range []string{"b", "a"} {
			d := ticket(o)
			_, err := m.CreateDoc(t.Context(), &d)
			require.NoError(t, err)
		}
		got, err := m.ListDoc(t.Context(), "tickets")
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b"}, got)
	})
}

func TestDocOf(t *testing.T) {
	t.Run("keeps the origin, the metadata and the atoms with their entities", func(t *testing.T) {
		d := model.Doc{Origin: "o", Meta: map[string]string{"k": "v"}, Atoms: []model.DocAtom{{Text: "t", Vector: []float32{1}, Entities: []model.Span{{End: 1, Label: "x"}}}}}
		assert.Equal(t, ingest.Doc{Origin: "o", Meta: map[string]string{"k": "v"}, Atoms: []ingest.Atom{{Text: "t", Vector: []float32{1}, Entities: []feed.Span{{End: 1, Label: "x"}}}}}, docOf(d))
	})
}
