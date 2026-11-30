package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store/local"
)

func TestCheckHash(t *testing.T) {
	t.Run("lower case hex is a hash", func(t *testing.T) {
		assert.NoError(t, CheckHash("4dd967d5b682065933dbef41e321b69a"))
	})
	for name, h := range map[string]string{
		"empty is refused":        "",
		"upper case is refused":   "ABCD",
		"a path is refused":       "../etc",
		"too long is refused":     strings.Repeat("a", MaxHashLen+1),
		"a line break is refused": "ab\ncd",
	} {
		t.Run(name, func(t *testing.T) {
			assert.ErrorIs(t, CheckHash(h), model.ErrInvalid)
		})
	}
}

func TestCheckRows(t *testing.T) {
	t.Run("whole rows have their width", func(t *testing.T) {
		d, err := CheckRows([]int32{0, 5}, make([]float32, 8))
		require.NoError(t, err)
		assert.Equal(t, 4, d)
	})
	t.Run("rows wider than the bound are refused", func(t *testing.T) {
		_, err := CheckRows([]int32{1}, make([]float32, MaxWidth+1))
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("no rows are refused", func(t *testing.T) {
		_, err := CheckRows([]int32{1}, nil)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestRowTarget(t *testing.T) {
	st, err := local.New(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	m, err := miner.Open(t.Context(), miner.Options{Store: st, CacheDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.Close(context.Background())) })

	t.Run("nothing configured and no signature is an error", func(t *testing.T) {
		_, _, err := RowTarget(t.Context(), m, "")
		assert.ErrorIs(t, err, ErrNoSignature)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("nothing configured takes the signature over the whole project", func(t *testing.T) {
		sig, scope, err := RowTarget(t.Context(), m, "toy")
		require.NoError(t, err)
		assert.Equal(t, "toy", sig)
		assert.Equal(t, model.RowFilter{}, scope)
	})
	_, err = m.UpdateRecall(t.Context(), &model.Recall{Sig: "conf", Scope: model.RowFilter{Prefix: "docs"}})
	require.NoError(t, err)
	t.Run("the configured signature and scope", func(t *testing.T) {
		sig, scope, err := RowTarget(t.Context(), m, "")
		require.NoError(t, err)
		assert.Equal(t, "conf", sig)
		assert.Equal(t, "docs", scope.Prefix)
	})
	t.Run("another signature over the configured scope", func(t *testing.T) {
		sig, scope, err := RowTarget(t.Context(), m, "toy")
		require.NoError(t, err)
		assert.Equal(t, "toy", sig)
		assert.Equal(t, "docs", scope.Prefix)
	})
}

func TestAtomList_MarshalJSON(t *testing.T) {
	t.Run("is the array of the atoms alone", func(t *testing.T) {
		raw, err := AtomList{Title: "t", Atoms: []Atom{{Hash: "ab", Path: "a.md", Read: "x"}}}.MarshalJSON()
		require.NoError(t, err)
		assert.JSONEq(t, `[{"hash": "ab", "path": "a.md", "read": "x"}]`, string(raw))
	})
	t.Run("no atoms are an empty array", func(t *testing.T) {
		raw, err := AtomList{Title: "t"}.MarshalJSON()
		require.NoError(t, err)
		assert.Equal(t, "[]", string(raw))
	})
}

func TestAtomList_String(t *testing.T) {
	t.Run("the title, then every atom with its text indented", func(t *testing.T) {
		l := AtomList{Title: "2 atoms", Atoms: []Atom{
			{Hash: "ab", Path: "a.go", Line: 3, Read: "// a.go\nfunc A() {}\n"},
			{Hash: "cd", Path: "a_test.go", Line: 1, Test: true, Read: "x"},
		}}
		assert.Equal(t, "2 atoms\n\nab  a.go:3\n    // a.go\n    func A() {}\n\ncd  a_test.go:1 (test)\n    x\n", l.String())
	})
}

func TestAtomList_Keys(t *testing.T) {
	t.Run("the hashes", func(t *testing.T) {
		assert.Equal(t, []string{"ab", "cd"}, AtomList{Atoms: []Atom{{Hash: "ab"}, {Hash: "cd"}}}.Keys())
		assert.Empty(t, AtomList{}.Keys())
	})
}

func TestNewPut(t *testing.T) {
	t.Run("an empty report under the signature", func(t *testing.T) {
		p := NewPut("sig", "rows", "next")
		assert.Equal(t, &Put{Signature: "sig", what: "rows", next: "next"}, p)
	})
}

func TestPut_Skip(t *testing.T) {
	t.Run("counts every skip and lists the first", func(t *testing.T) {
		p := NewPut("sig", "rows", "")
		for i := range maxSkipsShown + 5 {
			p.Skip(i+1, "ab", "why")
		}
		assert.Equal(t, maxSkipsShown+5, p.Skipped)
		assert.Len(t, p.Skips, maxSkipsShown)
		assert.Equal(t, Skip{Line: 1, Hash: "ab", Reason: "why"}, p.Skips[0])
	})
}

func TestPut_String(t *testing.T) {
	t.Run("says what was stored, what was skipped and what is next", func(t *testing.T) {
		p := NewPut("sig", "rows", "next step")
		p.Stored, p.Skipped, p.Skips = 2, 3, []Skip{{Line: 4, Hash: "ab", Reason: "unknown"}}
		out := p.String()
		assert.Contains(t, out, "Stored the rows of 2 atoms under sig.")
		assert.Contains(t, out, "Skipped 3 lines:\n  line 4 ab: unknown\n  ... and 2 more\n")
		assert.True(t, strings.HasSuffix(out, "next step\n"))
	})
	t.Run("nothing skipped lists nothing", func(t *testing.T) {
		assert.Equal(t, "Stored the rows of 0 atoms under sig.\n", NewPut("sig", "rows", "").String())
	})
}

func TestPut_Keys(t *testing.T) {
	t.Run("the signature", func(t *testing.T) {
		assert.Equal(t, []string{"sig"}, NewPut("sig", "rows", "").Keys())
	})
}
