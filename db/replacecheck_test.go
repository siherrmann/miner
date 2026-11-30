package db

import (
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_soleDeclarationSite(t *testing.T) {
	t.Run("OnlyAPlaceInsideADeclarationIsRedirected", func(t *testing.T) {
		database, dir := setupTestDB(t)
		path := filepath.Join(dir, "p.go")
		require.NoError(t, database.CreateFile(t.Context(), &model.File{Path: path, Content: "package p\n\nconst Version = \"unique-version-string\"\n\n// Run is documented.\nfunc Run() string {\n\treturn \"unique-body-string\"\n}\n"}))

		site, ok := database.soleDeclarationSite(t.Context(), "unique-body-string")
		require.True(t, ok)
		assert.Equal(t, "Run", site.Node.Name)
		assert.False(t, site.InDoc)

		doc, ok := database.soleDeclarationSite(t.Context(), "is documented")
		require.True(t, ok)
		assert.True(t, doc.InDoc, "a hit in the doc comment is pointed at update comment")

		_, ok = database.soleDeclarationSite(t.Context(), "unique-version-string")
		assert.False(t, ok, "a constant has no declaration to edit it by, so a replace is fine")
		_, ok = database.soleDeclarationSite(t.Context(), "string")
		assert.False(t, ok, "text that occurs in several places is what replace is for")
	})
}

func TestReplaceSite_advice(t *testing.T) {
	tests := []struct {
		name string
		site replaceSite
		want string
	}{
		{"doc comment", replaceSite{Node: &model.Node{Name: "Foo", Type: "func"}, InDoc: true}, "update comment Foo <text> rewrites its doc comment"},
		{"type", replaceSite{Node: &model.Node{Name: "Bar", Type: "type"}}, "update type Bar <new source> (send the whole declaration)"},
		{"interface", replaceSite{Node: &model.Node{Name: "I", Type: "interface"}}, "update type I <new source> (send the whole declaration)"},
		{"function", replaceSite{Node: &model.Node{Name: "Baz", Type: "func"}}, "update function Baz <new source> (send the whole function)"},
		{"unknown kind falls back to function", replaceSite{Node: &model.Node{Name: "V", Type: "var"}}, "update function V <new source> (send the whole function)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.site.advice())
		})
	}
}
