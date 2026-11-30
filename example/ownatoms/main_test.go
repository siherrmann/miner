package main

import (
	"bytes"
	"context"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The example runs end to end with the fake embedder (no GPU, no model runner).
func TestRun(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, run(context.Background(), t.TempDir(), &out))
	s := out.String()

	t.Run("ingest is idempotent", func(t *testing.T) {
		assert.Contains(t, s, "ingest: 2 added, 0 unchanged, 4 new atom hashes")
		assert.Contains(t, s, "ingest again: 0 added, 2 unchanged")
	})
	t.Run("the first build computes every vector", func(t *testing.T) {
		assert.Contains(t, s, "vectors computed: 4")
	})
	t.Run("after the sync the surviving atoms keep their vectors", func(t *testing.T) {
		assert.Contains(t, s, "vectors computed: 0")
	})
	t.Run("sync removes the deleted ticket", func(t *testing.T) {
		assert.Contains(t, s, "sync: 1 removed, 2 atom hashes gone")
	})
	t.Run("questions find their tickets", func(t *testing.T) {
		assert.Contains(t, s, "1. [support/tickets/4712.md] Invoices are rounded to full cents before the tax is added.")
		assert.Contains(t, s, "1. [support/tickets/4711.md] The login page returns a 500 error")
	})
	t.Run("after the sync the deleted ticket is no answer", func(t *testing.T) {
		assert.NotContains(t, s[strings.LastIndex(s, "sync:"):], "4712")
	})
}

func TestBowEmbedder_Sig(t *testing.T) {
	t.Run("names the embedder", func(t *testing.T) {
		assert.Equal(t, "example-bow", bowEmbedder{}.Sig())
	})
}

func TestBowEmbedder_vec(t *testing.T) {
	e := bowEmbedder{dim: 16}
	norm := func(v []float32) float64 {
		var n float64
		for _, x := range v {
			n += float64(x * x)
		}
		return math.Sqrt(n)
	}
	t.Run("unit length", func(t *testing.T) {
		v := e.vec("invoices are rounded")
		assert.Len(t, v, 16)
		assert.InDelta(t, 1, norm(v), 1e-6)
	})
	t.Run("deterministic", func(t *testing.T) {
		assert.Equal(t, e.vec("login fails"), e.vec("login fails"))
	})
	t.Run("a text without words gets the first axis", func(t *testing.T) {
		v := e.vec("")
		assert.Equal(t, float32(1), v[0])
		assert.InDelta(t, 1, norm(v), 1e-6)
	})
}

func TestBowEmbedder_embed(t *testing.T) {
	t.Run("one vector per text", func(t *testing.T) {
		e := bowEmbedder{dim: 8}
		got := e.embed([]string{"a b", "c"})
		require.Len(t, got, 2)
		assert.Equal(t, e.vec("a b"), got[0])
		assert.Equal(t, e.vec("c"), got[1])
	})
}
