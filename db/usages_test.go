package db

import (
	"path/filepath"
	"testing"

	"github.com/siherrmann/miner/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDB_ListUsage(t *testing.T) {

	database, tempDir := setupTestDB(t)

	filePath := filepath.Join(tempDir, "test.go")
	content := `package main
	func main() {
		var a = 1
		a = 2
		b = a + 1
	}`
	err := database.CreateFile(t.Context(), &model.File{Path: filePath, Content: content})
	require.NoError(t, err)

	t.Run("Success", func(t *testing.T) {
		usages, err := database.ListUsage(t.Context(), "a", "main")
		require.NoError(t, err)

		// Expected usages of 'a':
		// Line 3: var a = 1 (declaration)
		// Line 4: a = 2
		// Line 5: b = a + 1
		require.Len(t, usages, 3)
		assert.Equal(t, 3, usages[0])
		assert.Equal(t, 4, usages[1])
		assert.Equal(t, 5, usages[2])
	})

	t.Run("NotFound", func(t *testing.T) {
		usages, err := database.ListUsage(t.Context(), "missing", "main")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not found in scope")
		assert.Nil(t, usages)
	})

	t.Run("UnsupportedExtension", func(t *testing.T) {
		badFilePath := filepath.Join(tempDir, "test.bad")
		badContent := `func target() { var x = 1; x = 2; }`

		// Force it into DB
		database.parseFile(t.Context(), badFilePath) // this will fail to parse properly but we inject manually below

		err = database.CreateFile(t.Context(), &model.File{Path: badFilePath, Content: badContent})
		// We manually inject because CreateFile will skip unsupported
		database.nodes["target"] = []*model.Node{{
			Name:     "target",
			Type:     "func",
			FilePath: badFilePath,
		}}
		database.varIndex["x"] = append(database.varIndex["x"], &model.Node{
			Name:     "x",
			Type:     "variable",
			Scope:    "target",
			FilePath: badFilePath,
		})

		usages, err := database.ListUsage(t.Context(), "x", "target")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported file extension")
		assert.Nil(t, usages)
	})

}
