package knowledge

import (
	"context"
	"testing"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// entry reads the catalog row of p.
func entry(t *testing.T, ws *Workspace, p string) catalog.Entry {
	t.Helper()
	var e catalog.Entry
	require.NoError(t, ws.Cat.View(context.Background(), func(tx *catalog.Tx) error {
		var err error
		e, err = tx.GetEntry(ws.RootID, p)
		return err
	}))
	return e
}

func TestWorkspace_Seal(t *testing.T) {
	ctx := context.Background()
	t.Run("seals in the catalog only and verifies", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "law/a.md", []byte("A"), "")
		require.NoError(t, err)
		_, err = ws.Put(ctx, "law/b.md", []byte("B"), "")
		require.NoError(t, err)
		_, err = ws.Seal(ctx, "law")
		require.NoError(t, err)
		_, err = ws.Project.Stat(ctx, "law/"+seal.ManifestName)
		assert.ErrorIs(t, err, store.ErrNotFound, "no manifest is written into the project")
		rep, err := ws.Verify(ctx, true)
		require.NoError(t, err)
		assert.True(t, rep.OK(), rep.Problems)
		assert.Equal(t, 1, rep.SealsChecked)
	})
	t.Run("a sealed folder refuses writes", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "law/a.md", []byte("A"), "")
		require.NoError(t, err)
		_, err = ws.Seal(ctx, "law")
		require.NoError(t, err)
		assert.Equal(t, catalog.SealSealed, entry(t, ws, "law").Seal)
		_, err = ws.Put(ctx, "law/a.md", []byte("B"), "")
		assert.ErrorIs(t, err, seal.ErrSealed)
	})
	t.Run("an invalid path is refused", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Seal(ctx, "a\x00")
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestWorkspace_UpdateAttrs(t *testing.T) {
	ctx := context.Background()
	t.Run("open lifts the seal, writes are allowed again", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "law/a.md", []byte("A"), "")
		require.NoError(t, err)
		_, err = ws.Seal(ctx, "law")
		require.NoError(t, err)
		require.NoError(t, ws.UpdateAttrs(ctx, "law", Attrs{Seal: catalog.SealOpen}))
		assert.NoError(t, NewGuard(ws).CheckWrite(ctx, "law/a.md", "change"))
	})
	t.Run("a seal on a path that does not clean is refused", func(t *testing.T) {
		assert.Error(t, newWS(t).UpdateAttrs(ctx, "../x", Attrs{Seal: catalog.SealOpen}))
	})
	t.Run("a folder can get a pipeline before it has files", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", Attrs{Pipeline: catalog.PipelineKnowledge}))
		_, err := ws.Put(ctx, "docs/a.md", []byte("a"), "")
		require.NoError(t, err)
		assert.Equal(t, catalog.PipelineKnowledge, entry(t, ws, "docs/a.md").PipelineEff)
	})
	t.Run("a pipeline on an invalid path is refused", func(t *testing.T) {
		ws := newWS(t)
		assert.ErrorIs(t, ws.UpdateAttrs(ctx, "a\x00", Attrs{Pipeline: catalog.PipelineCode}), errInvalid)
	})
	t.Run("the pipeline the folder already has journals nothing", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", Attrs{Pipeline: catalog.PipelineKnowledge}))
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", Attrs{Pipeline: catalog.PipelineKnowledge}))
		evs, err := ws.Events(ctx, catalog.EventFilter{Op: "pipeline"})
		require.NoError(t, err)
		assert.Len(t, evs, 1)
	})
	t.Run("the level is set, journaled and cleared", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", Attrs{Level: catalog.LevelEmbed}))
		assert.Equal(t, catalog.LevelEmbed, entry(t, ws, "docs").Attrs[catalog.AttrLevel])
		evs, err := ws.Events(ctx, catalog.EventFilter{Op: "level"})
		require.NoError(t, err)
		require.Len(t, evs, 1)
		assert.Equal(t, catalog.LevelEmbed, evs[0].Payload)
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", Attrs{Level: Inherit}))
		assert.NotContains(t, entry(t, ws, "docs").Attrs, catalog.AttrLevel)
	})
	t.Run("an unknown level is refused", func(t *testing.T) {
		ws := newWS(t)
		assert.ErrorIs(t, ws.UpdateAttrs(ctx, "docs", Attrs{Level: "deep"}), errInvalid)
	})
	t.Run("a level on a file is refused", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "a.md", []byte("a"), "")
		require.NoError(t, err)
		assert.ErrorIs(t, ws.UpdateAttrs(ctx, "a.md", Attrs{Level: catalog.LevelEnts}), errInvalid)
	})
	t.Run("the head flag is set, journaled and cleared", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "mem", Attrs{Head: catalog.HeadOn}))
		assert.Equal(t, catalog.HeadOn, entry(t, ws, "mem").Attrs[catalog.AttrHead])
		evs, err := ws.Events(ctx, catalog.EventFilter{Op: "head"})
		require.NoError(t, err)
		require.Len(t, evs, 1)
		require.NoError(t, ws.UpdateAttrs(ctx, "mem", Attrs{Head: Inherit}))
		assert.NotContains(t, entry(t, ws, "mem").Attrs, catalog.AttrHead)
	})
	t.Run("an unknown flag is refused", func(t *testing.T) {
		ws := newWS(t)
		assert.ErrorIs(t, ws.UpdateAttrs(ctx, "mem", Attrs{Head: "yes"}), errInvalid)
	})
	t.Run("a head flag on a file is refused", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.Put(ctx, "a.md", []byte("a"), "")
		require.NoError(t, err)
		assert.ErrorIs(t, ws.UpdateAttrs(ctx, "a.md", Attrs{Head: catalog.HeadOff}), errInvalid)
	})
	t.Run("several attributes change in one call", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "docs", Attrs{Level: catalog.LevelEmbed, Pipeline: catalog.PipelineKnowledge, Head: catalog.HeadOn}))
		e := entry(t, ws, "docs")
		assert.Equal(t, catalog.LevelEmbed, e.Attrs[catalog.AttrLevel])
		assert.Equal(t, catalog.HeadOn, e.Attrs[catalog.AttrHead])
		assert.Equal(t, catalog.PipelineKnowledge, e.Pipeline)
	})
}

func TestOwn(t *testing.T) {
	t.Run("inherit is the empty catalog value", func(t *testing.T) {
		assert.Equal(t, "", own(Inherit))
	})
	t.Run("another value is kept", func(t *testing.T) {
		assert.Equal(t, "embed", own("embed"))
	})
}

func TestWorkspace_setFolderAttr(t *testing.T) {
	ctx := context.Background()
	set := func(ws *Workspace, p, attr, val string) error {
		return ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
			if err := seal.EnsureFolders(tx, ws.RootID, p); err != nil {
				return err
			}
			return ws.setFolderAttr(tx, p, attr, val, "op")
		})
	}
	t.Run("creates the folder and keeps other attributes", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, set(ws, "a/b", "x", "1"))
		require.NoError(t, set(ws, "a/b", "y", "2"))
		e := entry(t, ws, "a/b")
		assert.Equal(t, catalog.KindFolder, e.Kind)
		assert.Equal(t, map[string]string{"x": "1", "y": "2"}, e.Attrs)
		assert.Equal(t, catalog.KindFolder, entry(t, ws, "a").Kind)
	})
	t.Run("clearing an unset attribute is harmless", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, set(ws, "c", "x", ""))
		assert.Empty(t, entry(t, ws, "c").Attrs)
	})
	t.Run("each call is one journal event", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, set(ws, "c", "x", "v"))
		evs, err := ws.Events(ctx, catalog.EventFilter{Op: "op"})
		require.NoError(t, err)
		require.Len(t, evs, 1)
		assert.Equal(t, "c", evs[0].Path)
		assert.Equal(t, "v", evs[0].Payload)
		assert.Equal(t, "tester", evs[0].Actor)
	})
	t.Run("the value the folder already has journals nothing", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, set(ws, "c", "x", "v"))
		require.NoError(t, set(ws, "c", "x", "v"))
		require.NoError(t, set(ws, "d", "x", ""))
		evs, err := ws.Events(ctx, catalog.EventFilter{Op: "op"})
		require.NoError(t, err)
		assert.Len(t, evs, 1)
	})
}

func TestWorkspace_GetFolder(t *testing.T) {
	ctx := context.Background()
	t.Run("an unknown folder has the defaults", func(t *testing.T) {
		ws := newWS(t)
		a, err := ws.GetFolder(ctx, "nope")
		require.NoError(t, err)
		assert.Equal(t, model.Folder{Path: "nope", LevelEffective: catalog.LevelStruct}, a)
	})
	t.Run("own values and the effective ones of the nearest folder that sets them", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, ".", Attrs{Level: catalog.LevelEmbed}))
		require.NoError(t, ws.UpdateAttrs(ctx, "a", Attrs{Pipeline: catalog.PipelineKnowledge}))
		require.NoError(t, ws.UpdateAttrs(ctx, "a/b", Attrs{Level: catalog.LevelEnts}))
		a, err := ws.GetFolder(ctx, "a/b")
		require.NoError(t, err)
		assert.Equal(t, model.Folder{Path: "a/b", Level: catalog.LevelEnts, LevelEffective: catalog.LevelEnts, PipelineEffective: catalog.PipelineKnowledge}, a)
		a, err = ws.GetFolder(ctx, "a/b/c")
		require.NoError(t, err)
		assert.Equal(t, model.Folder{Path: "a/b/c", LevelEffective: catalog.LevelEnts, PipelineEffective: catalog.PipelineKnowledge}, a)
		a, err = ws.GetFolder(ctx, ".")
		require.NoError(t, err)
		assert.Equal(t, model.Folder{Level: catalog.LevelEmbed, LevelEffective: catalog.LevelEmbed}, a)
	})
	t.Run("an invalid path is refused", func(t *testing.T) {
		ws := newWS(t)
		_, err := ws.GetFolder(ctx, "a\x00")
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestWorkspace_ListFolder(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	require.NoError(t, ws.UpdateAttrs(ctx, "a", Attrs{Level: catalog.LevelEmbed, Head: catalog.HeadOn}))
	require.NoError(t, ws.UpdateAttrs(ctx, "a/b", Attrs{Pipeline: catalog.PipelineKnowledge}))
	require.NoError(t, ws.UpdateAttrs(ctx, "c", Attrs{Level: catalog.LevelEnts}))

	t.Run("every folder with its own and effective attributes, in path order", func(t *testing.T) {
		got, err := ws.ListFolder(ctx, "")
		require.NoError(t, err)
		require.Len(t, got, 4)
		assert.Equal(t, "", got[0].Path)
		assert.Equal(t, model.Folder{Path: "a", Level: catalog.LevelEmbed, Head: catalog.HeadOn, LevelEffective: catalog.LevelEmbed}, got[1])
		assert.Equal(t, model.Folder{Path: "a/b", Pipeline: catalog.PipelineKnowledge, LevelEffective: catalog.LevelEmbed, PipelineEffective: catalog.PipelineKnowledge}, got[2])
	})
	t.Run("a root keeps the folders at and below it", func(t *testing.T) {
		got, err := ws.ListFolder(ctx, "a")
		require.NoError(t, err)
		require.Len(t, got, 2)
		assert.Equal(t, "a/b", got[1].Path)
	})
	t.Run("an invalid root is refused", func(t *testing.T) {
		_, err := ws.ListFolder(ctx, "a\x00")
		assert.ErrorIs(t, err, errInvalid)
	})
}

func TestWorkspace_Heads(t *testing.T) {
	ctx := context.Background()
	t.Run("reads the own flags of all folders", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "a", Attrs{Head: catalog.HeadOn}))
		require.NoError(t, ws.UpdateAttrs(ctx, "a/b", Attrs{Head: catalog.HeadOff}))
		require.NoError(t, ws.UpdateAttrs(ctx, "c", Attrs{Level: catalog.LevelEnts}))
		h, err := ws.Heads(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"a": catalog.HeadOn, "a/b": catalog.HeadOff}, h.Own())
	})
}

func TestHeads_Own(t *testing.T) {
	t.Run("returns the own flags", func(t *testing.T) {
		h := &Heads{own: map[string]string{"a": catalog.HeadOn}}
		assert.Equal(t, map[string]string{"a": catalog.HeadOn}, h.Own())
	})
}

func TestHeads_Any(t *testing.T) {
	t.Run("none set", func(t *testing.T) {
		assert.False(t, (&Heads{own: map[string]string{}}).Any())
	})
	t.Run("only off", func(t *testing.T) {
		assert.False(t, (&Heads{own: map[string]string{"a": catalog.HeadOff}}).Any())
	})
	t.Run("one on", func(t *testing.T) {
		assert.True(t, (&Heads{own: map[string]string{"a": catalog.HeadOff, "b": catalog.HeadOn}}).Any())
	})
}

func TestHeads_On(t *testing.T) {
	h := &Heads{own: map[string]string{"a": catalog.HeadOn, "a/b": catalog.HeadOff}}
	t.Run("inherits from the nearest folder", func(t *testing.T) {
		assert.True(t, h.On("a/x.md"))
		assert.True(t, h.On("a"))
	})
	t.Run("an own off below an on wins", func(t *testing.T) {
		assert.False(t, h.On("a/b/c/x.md"))
	})
	t.Run("off where nothing is set", func(t *testing.T) {
		assert.False(t, h.On("z/x.md"))
		assert.False(t, h.On(""))
	})
	t.Run("the root flag reaches everything", func(t *testing.T) {
		assert.True(t, (&Heads{own: map[string]string{"": catalog.HeadOn}}).On("z/x.md"))
	})
}

func TestWorkspace_Levels(t *testing.T) {
	ctx := context.Background()
	t.Run("reads the own levels of all folders", func(t *testing.T) {
		ws := newWS(t)
		require.NoError(t, ws.UpdateAttrs(ctx, "a", Attrs{Level: catalog.LevelEnts}))
		require.NoError(t, ws.UpdateAttrs(ctx, "b", Attrs{Head: catalog.HeadOn}))
		l, err := ws.Levels(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"a": catalog.LevelEnts}, l.Own())
	})
}

func TestLevels_Own(t *testing.T) {
	t.Run("returns the own levels", func(t *testing.T) {
		l := &Levels{own: map[string]string{"a": catalog.LevelEmbed}}
		assert.Equal(t, map[string]string{"a": catalog.LevelEmbed}, l.Own())
	})
}

func TestLevels_Of(t *testing.T) {
	l := &Levels{own: map[string]string{"a": catalog.LevelEmbed, "a/b": catalog.LevelEnts}}
	t.Run("inherits from the nearest folder", func(t *testing.T) {
		assert.Equal(t, catalog.LevelEmbed, l.Of("a/x.md"))
		assert.Equal(t, catalog.LevelEnts, l.Of("a/b/c/x.md"))
		assert.Equal(t, catalog.LevelEnts, l.Of("a/b"))
	})
	t.Run("struct where nothing is set", func(t *testing.T) {
		assert.Equal(t, catalog.LevelStruct, l.Of("z/x.md"))
		assert.Equal(t, catalog.LevelStruct, l.Of(""))
	})
}
