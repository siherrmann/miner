package knowledge

import (
	"context"
	"strings"
	"testing"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewGuard(t *testing.T) {
	t.Run("guards the workspace", func(t *testing.T) {
		ws := newWS(t)
		assert.Same(t, ws, NewGuard(ws).WS)
	})
}

func TestGuard_rel(t *testing.T) {
	g := NewGuard(newWS(t))
	for in, want := range map[string]string{
		"law/a.md":    "law/a.md",
		"./law//a.md": "law/a.md",
		"/law/a.md":   "law/a.md",
		"":            "",
		`law\a.md`:    "law/a.md",
	} {
		t.Run("inside: "+in, func(t *testing.T) {
			got, ok := g.rel(in)
			require.True(t, ok)
			assert.Equal(t, want, got)
		})
	}
	for _, in := range []string{"..", "../x", "../law/a.md", "a/../../law/a.md", "C:/x", "a\x00"} {
		t.Run("outside: "+in, func(t *testing.T) {
			_, ok := g.rel(in)
			assert.False(t, ok)
		})
	}
}

func FuzzGuard_rel(f *testing.F) {
	g := &Guard{}
	for _, s := range []string{"law/a.md", "./law//a.md", "/proj/law/a.md", "..", "../x", "a/../../x", "a\x00", `a\..\..\x`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		c, ok := g.rel(p)
		if !ok {
			return
		}
		assert.False(t, c == ".." || strings.HasPrefix(c, "../") || strings.HasPrefix(c, "/"), c)
		assert.NotContains(t, c, "\x00")
	})
}

func TestGuard_CheckWrite(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	_, err := ws.Put(ctx, "law/a.md", []byte("A"), "")
	require.NoError(t, err)
	_, err = ws.Seal(ctx, "law")
	require.NoError(t, err)
	g := NewGuard(ws)

	t.Run("a store path", func(t *testing.T) {
		assert.ErrorIs(t, g.CheckWrite(ctx, "law/a.md", "change"), seal.ErrSealed)
		assert.ErrorIs(t, g.CheckWrite(ctx, "law/new.md", "create"), seal.ErrSealed, "a new file below a sealed folder")
		assert.NoError(t, g.CheckWrite(ctx, "src/main.go", "change"))
	})
	t.Run("a leading slash is the project root", func(t *testing.T) {
		assert.ErrorIs(t, g.CheckWrite(ctx, "/law/a.md", "change"), seal.ErrSealed)
	})
	t.Run("outside the project is not governed", func(t *testing.T) {
		assert.NoError(t, g.CheckWrite(ctx, "../x", "change"))
		assert.NoError(t, g.CheckWrite(ctx, "../law/a.md", "change"), "a sibling project's law folder is not this one's")
	})
	t.Run("message names the sealing folder", func(t *testing.T) {
		err := g.CheckWrite(ctx, "law/a.md", "change")
		var se *seal.SealedError
		require.ErrorAs(t, err, &se)
		assert.Equal(t, "law", se.By)
		assert.Equal(t, int64(2), se.Seq)
	})
}

func TestGuard_CheckTree(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	_, err := ws.Put(ctx, "p/open.md", []byte("o"), "")
	require.NoError(t, err)
	_, err = ws.Put(ctx, "p/locked/x.md", []byte("x"), "")
	require.NoError(t, err)
	_, err = ws.Seal(ctx, "p/locked")
	require.NoError(t, err)
	g := NewGuard(ws)
	t.Run("an open parent with a sealed child is refused", func(t *testing.T) {
		assert.ErrorIs(t, g.CheckTree(ctx, "p", "delete"), seal.ErrSealed)
	})
	t.Run("an open file is allowed", func(t *testing.T) {
		assert.NoError(t, g.CheckTree(ctx, "p/open.md", "delete"))
	})
	t.Run("the sealed folder itself is refused", func(t *testing.T) {
		assert.ErrorIs(t, g.CheckTree(ctx, "p/locked", "move"), seal.ErrSealed)
	})
	t.Run("outside the project is not governed", func(t *testing.T) {
		assert.NoError(t, g.CheckTree(ctx, "../p", "delete"))
	})
}

func TestGuard_Seal(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	_, err := ws.Put(ctx, "law/a.md", []byte("A"), "")
	require.NoError(t, err)
	g := NewGuard(ws)
	t.Run("seals a project path", func(t *testing.T) {
		require.NoError(t, g.Seal(ctx, "law"))
		assert.ErrorIs(t, g.CheckWrite(ctx, "law/a.md", "change"), seal.ErrSealed)
	})
	t.Run("a path outside the project is refused", func(t *testing.T) {
		assert.ErrorContains(t, g.Seal(ctx, "../elsewhere"), "outside the project")
	})
}

func TestGuard_SetSeal(t *testing.T) {
	ctx := context.Background()
	ws := newWS(t)
	_, err := ws.Put(ctx, "law/a.md", []byte("A"), "")
	require.NoError(t, err)
	g := NewGuard(ws)
	require.NoError(t, g.Seal(ctx, "law"))
	t.Run("inherit does not lift a seal", func(t *testing.T) {
		assert.Error(t, g.SetSeal(ctx, "law", ""))
	})
	t.Run("open does", func(t *testing.T) {
		require.NoError(t, g.SetSeal(ctx, "law", catalog.SealOpen))
		assert.NoError(t, g.CheckWrite(ctx, "law/a.md", "change"))
	})
	t.Run("a path outside the project is refused", func(t *testing.T) {
		assert.ErrorContains(t, g.SetSeal(ctx, "../elsewhere", catalog.SealOpen), "outside the project")
	})
}
