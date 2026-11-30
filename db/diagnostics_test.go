package db

import (
	"testing"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/parser"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticSink_add(t *testing.T) {
	t.Run("appends in order and ignores an empty call", func(t *testing.T) {
		var s diagnosticSink
		s.add()
		assert.Empty(t, s.items)
		s.add(model.Diagnostic{Path: "a.go", Message: "one"})
		s.add(model.Diagnostic{Path: "b.go", Message: "two"}, model.Diagnostic{Path: "c.go", Message: "three"})
		assert.Len(t, s.items, 3)
		assert.Equal(t, "three", s.items[2].Message)
	})
}

func TestDiagnosticSink_take(t *testing.T) {
	t.Run("an empty sink gives nothing", func(t *testing.T) {
		var s diagnosticSink
		assert.Empty(t, s.take())
	})
	t.Run("orders by path, then line, then column", func(t *testing.T) {
		var s diagnosticSink
		s.add(
			model.Diagnostic{Path: "b.go", Line: 1, Message: "b1"},
			model.Diagnostic{Path: "a.go", Line: 9, Message: "a9"},
			model.Diagnostic{Path: "a.go", Line: 2, Column: 5, Message: "a2c5"},
			model.Diagnostic{Path: "a.go", Line: 2, Column: 1, Message: "a2c1"},
		)
		out := s.take()
		require.Len(t, out, 4)
		var msgs []string
		for _, d := range out {
			msgs = append(msgs, d.Message)
		}
		assert.Equal(t, []string{"a2c1", "a2c5", "a9", "b1"}, msgs)
	})
	t.Run("drops exact duplicates", func(t *testing.T) {
		var s diagnosticSink
		d := model.Diagnostic{Path: "a.go", Line: 1, Message: "same"}
		s.add(d, d, d)
		assert.Len(t, s.take(), 1)
	})
	t.Run("forgets what it returned", func(t *testing.T) {
		var s diagnosticSink
		s.add(model.Diagnostic{Path: "a.go", Message: "m"})
		s.take()
		assert.Empty(t, s.take())
	})
}

func TestLexerDiagnostics(t *testing.T) {
	t.Run("maps each problem", func(t *testing.T) {
		out := lexerDiagnostics("a.js", []parser.Problem{{Line: 3, Column: 4, Message: "unterminated string"}, {Line: 9, Message: "bad"}})
		assert.Equal(t, []model.Diagnostic{
			{Path: "a.js", Line: 3, Column: 4, Message: "unterminated string"},
			{Path: "a.js", Line: 9, Message: "bad"},
		}, out)
	})
	t.Run("no problems give an empty non-nil slice", func(t *testing.T) {
		out := lexerDiagnostics("a.js", nil)
		assert.NotNil(t, out)
		assert.Empty(t, out)
	})
}

func TestDB_ListDiagnostic(t *testing.T) {
	t.Run("returns every problem collected once and forgets them", func(t *testing.T) {
		database, err := New(nil)
		require.NoError(t, err)
		for i := 1; i <= 20; i++ {
			database.cleaner.diags.add(model.Diagnostic{Path: "a.go", Line: i, Message: "bad"}, model.Diagnostic{Path: "a.go", Line: i, Message: "bad"})
		}
		assert.Len(t, database.ListDiagnostic(), 20)
		assert.Empty(t, database.ListDiagnostic())
	})
}
