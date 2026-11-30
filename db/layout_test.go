package db

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/store"
)

func TestDefaultCache(t *testing.T) {
	t.Run("is a folder of its own below the user cache folder", func(t *testing.T) {
		a, err := DefaultCache("file:///p", ".miner")
		require.NoError(t, err)
		assert.Equal(t, "miner", filepath.Base(filepath.Dir(a)))
	})
	t.Run("another store or data folder gets another folder", func(t *testing.T) {
		a, err := DefaultCache("file:///p", ".miner")
		require.NoError(t, err)
		b, err := DefaultCache("file:///q", ".miner")
		require.NoError(t, err)
		c, err := DefaultCache("file:///p", ".coder/miner")
		require.NoError(t, err)
		assert.NotEqual(t, a, b)
		assert.NotEqual(t, a, c)
	})
	t.Run("the same store and data folder get the same folder", func(t *testing.T) {
		a, err := DefaultCache("s3://b/p", ".miner")
		require.NoError(t, err)
		b, err := DefaultCache("s3://b/p", ".miner")
		require.NoError(t, err)
		assert.Equal(t, a, b)
	})
}

func TestLayout_check(t *testing.T) {
	st := newStore(t)
	t.Run("a complete layout passes", func(t *testing.T) {
		assert.NoError(t, Layout{Store: st, Cache: "c"}.check())
	})
	t.Run("a layout needs a store", func(t *testing.T) {
		assert.Error(t, Layout{Cache: "c"}.check())
	})
	t.Run("a layout needs a cache folder", func(t *testing.T) {
		assert.Error(t, Layout{Store: st}.check())
	})
	t.Run("a data folder outside the store is refused", func(t *testing.T) {
		assert.ErrorIs(t, Layout{Store: st, Cache: "c", Dir: "../x"}.check(), store.ErrBadPath)
	})
	t.Run("the store root is no data folder", func(t *testing.T) {
		assert.ErrorIs(t, Layout{Store: st, Cache: "c", Dir: "/"}.check(), store.ErrBadPath)
	})
}

func TestLayout_data(t *testing.T) {
	t.Run("defaults to .miner", func(t *testing.T) {
		assert.Equal(t, ".miner", Layout{}.data())
	})
	t.Run("is cleaned into a store path", func(t *testing.T) {
		assert.Equal(t, ".coder/miner", Layout{Dir: `./.coder\miner/`}.data())
	})
}

func TestLayout_Data(t *testing.T) {
	t.Run("is the data folder", func(t *testing.T) {
		assert.Equal(t, "state", Layout{Dir: "state"}.Data())
	})
}

func TestLayout_Index(t *testing.T) {
	t.Run("is the index prefix in the data folder", func(t *testing.T) {
		assert.Equal(t, ".miner/index", Layout{}.Index())
		assert.Equal(t, ".coder/miner/index", Layout{Dir: ".coder/miner"}.Index())
	})
}

func TestLayout_Knowledge(t *testing.T) {
	t.Run("is the knowledge folder in the data folder", func(t *testing.T) {
		assert.Equal(t, ".miner/knowledge", Layout{}.Knowledge())
	})
}

func TestLayout_Lock(t *testing.T) {
	t.Run("is the lock file in the data folder", func(t *testing.T) {
		assert.Equal(t, "state/lock", Layout{Dir: "state"}.Lock())
	})
}

func TestLayout_Blacklist(t *testing.T) {
	t.Run("is the blacklist file in the data folder", func(t *testing.T) {
		assert.Equal(t, ".miner/blacklist", Layout{}.Blacklist())
	})
}

func TestLayout_Descriptors(t *testing.T) {
	t.Run("is the descriptor file in the data folder", func(t *testing.T) {
		assert.Equal(t, ".miner/descriptors", Layout{}.Descriptors())
	})
}

func TestLayout_cache(t *testing.T) {
	t.Run("maps the data folder to the cache folder", func(t *testing.T) {
		dir := t.TempDir()
		c, err := Layout{Store: newStore(t), Cache: dir}.cache()
		require.NoError(t, err)
		p, err := c.Path("index.gob.index")
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, "index.gob.index"), p)
	})
}

func TestLayout_OpenWorkspace(t *testing.T) {
	t.Run("opens the workspace in the knowledge folder and pushes it on close", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		ws, err := l.OpenWorkspace(t.Context())
		require.NoError(t, err)
		require.NoError(t, ws.Close(t.Context()))
		ok, err := l.HistoryExists(t.Context())
		require.NoError(t, err)
		assert.True(t, ok)
		assert.True(t, strings.HasPrefix(ws.HeadDir(), l.Cache), "the memory head is local, in the cache")
	})
	t.Run("an incomplete layout is refused", func(t *testing.T) {
		_, err := Layout{}.OpenWorkspace(t.Context())
		assert.Error(t, err)
	})
}

func TestLayout_exists(t *testing.T) {
	l := newLayout(t, newStore(t))
	writeStore(t, l.Store, map[string]string{"x": "x"})
	t.Run("a file of the store exists", func(t *testing.T) {
		ok, err := l.exists(t.Context(), "x")
		require.NoError(t, err)
		assert.True(t, ok)
	})
	t.Run("a missing one does not", func(t *testing.T) {
		ok, err := l.exists(t.Context(), "y")
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func TestLayout_HistoryExists(t *testing.T) {
	t.Run("false before the journal is opened, true after", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		ok, err := l.HistoryExists(t.Context())
		require.NoError(t, err)
		assert.False(t, ok)
		h, err := OpenHistory(t.Context(), l)
		require.NoError(t, err)
		require.NoError(t, h.Close(t.Context()))
		ok, err = l.HistoryExists(t.Context())
		require.NoError(t, err)
		assert.True(t, ok)
	})
}

func TestLayout_Indexed(t *testing.T) {
	t.Run("false until the index is saved, true after", func(t *testing.T) {
		database := dbOn(t, newStore(t))
		ok, err := database.Layout.Indexed(t.Context())
		require.NoError(t, err)
		assert.False(t, ok)
		require.NoError(t, database.SaveIndex(t.Context()))
		ok, err = database.Layout.Indexed(t.Context())
		require.NoError(t, err)
		assert.True(t, ok)
	})
}

func TestLayout_ProtectedPattern(t *testing.T) {
	match := func(l Layout, p string) bool { return regexp.MustCompile(l.ProtectedPattern()).MatchString(p) }
	t.Run("the default data folder and its contents are protected", func(t *testing.T) {
		assert.True(t, match(Layout{}, ".miner/blacklist"))
		assert.True(t, match(Layout{}, ".miner"))
		assert.False(t, match(Layout{}, "src/main.go"))
	})
	t.Run("a nested data folder matches itself and its contents", func(t *testing.T) {
		l := Layout{Dir: ".coder/miner"}
		assert.True(t, match(l, ".coder/miner/index.gob.index"))
		assert.False(t, match(l, ".coder/other"))
	})
	t.Run("dots in the folder name are literal", func(t *testing.T) {
		assert.False(t, match(Layout{}, "xminer/a"))
	})
}

func TestLayout_topDir(t *testing.T) {
	t.Run("is the first element of the data folder", func(t *testing.T) {
		assert.Equal(t, ".coder", Layout{Dir: ".coder/miner"}.topDir())
		assert.Equal(t, ".miner", Layout{}.topDir())
	})
}
