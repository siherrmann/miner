package seal

import (
	"context"
	"testing"
	"time"

	"github.com/siherrmann/miner/core/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const R = "r"

var ctxb = context.Background()

// tree builds law/a.md law/sub/b.md src/main.go (all open) under a root.
func tree(t *testing.T) *catalog.Catalog {
	t.Helper()
	c, err := catalog.Open(t.TempDir(), time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { c.Close() })
	require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
		_, err := EnsureRoot(tx, R, "", "")
		require.NoError(t, err)
		for _, f := range []string{"law", "law/sub", "src"} {
			require.NoError(t, EnsureFolders(tx, R, f))
		}
		for i, f := range []string{"law/a.md", "law/sub/b.md", "src/main.go"} {
			e := catalog.Entry{Root: R, Path: f, Kind: catalog.KindFile, Blob: hexN(i)}
			require.NoError(t, Inherit(tx, &e))
			require.NoError(t, tx.InsertEntry(e))
		}
		return nil
	}))
	return c
}

func hexN(i int) string { return hx(string(rune('a' + i))) }

func eff(t *testing.T, c *catalog.Catalog, p string) (string, string) {
	var s, pl string
	require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
		var err error
		s, pl, err = effective(tx, R, p)
		return err
	}))
	return s, pl
}

func doSeal(c *catalog.Catalog, p string) error {
	return c.Tx(ctxb, func(tx *catalog.Tx) error { _, err := Seal(tx, R, p, "u"); return err })
}

func TestSealedError_Error(t *testing.T) {
	t.Run("names path, folder, event and operation", func(t *testing.T) {
		msg := (&SealedError{Path: "law/a.md", By: "law", Seq: 4, Op: "update"}).Error()
		assert.Contains(t, msg, `"law/a.md"`)
		assert.Contains(t, msg, `"law"`)
		assert.Contains(t, msg, "#4")
		assert.Contains(t, msg, "update")
	})
	t.Run("a seal on the root is called the root", func(t *testing.T) {
		assert.Contains(t, (&SealedError{Path: "x", Op: "delete"}).Error(), "(root)")
	})
}

func TestSealedError_Unwrap(t *testing.T) {
	t.Run("matches ErrSealed", func(t *testing.T) {
		var err error = &SealedError{Path: "x"}
		assert.ErrorIs(t, err, ErrSealed)
		assert.Equal(t, ErrSealed, (&SealedError{}).Unwrap())
	})
}

func TestEnsureRoot(t *testing.T) {
	t.Run("an existing root is returned unchanged", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			e, err := EnsureRoot(tx, R, "sealed", "code")
			require.NoError(t, err)
			assert.Equal(t, "", e.Seal)
			return nil
		}))
	})
	t.Run("a new root takes the defaults", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			e, err := EnsureRoot(tx, "other", "", catalog.PipelineCode)
			require.NoError(t, err)
			assert.Equal(t, catalog.SealOpen, e.SealEff, "empty seal default is open")
			assert.Equal(t, catalog.PipelineCode, e.PipelineEff)
			got, err := tx.GetEntry("other", "")
			require.NoError(t, err)
			assert.Equal(t, catalog.KindFolder, got.Kind)
			return nil
		}))
	})
}

func TestOrDefault(t *testing.T) {
	t.Run("an own value wins", func(t *testing.T) {
		assert.Equal(t, "v", orDefault("v", "d"))
	})
	t.Run("empty takes the default", func(t *testing.T) {
		assert.Equal(t, "d", orDefault("", "d"))
	})
}

func TestEffective(t *testing.T) {
	c := tree(t)
	t.Run("an open file", func(t *testing.T) {
		s, _ := eff(t, c, "law/a.md")
		assert.Equal(t, catalog.SealOpen, s)
	})
	t.Run("nearest existing ancestor decides", func(t *testing.T) {
		s, _ := eff(t, c, "does/not/exist.md")
		assert.Equal(t, catalog.SealOpen, s)
	})
	t.Run("a file that does not exist yet inherits from the sealed folder", func(t *testing.T) {
		require.NoError(t, doSeal(c, "law"))
		s, _ := eff(t, c, "law/new/deep/file.md")
		assert.Equal(t, catalog.SealSealed, s)
		s, _ = eff(t, c, "src/main.go")
		assert.Equal(t, catalog.SealOpen, s)
	})
	t.Run("no root row: nothing is sealed", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			s, p, err := effective(tx, "noroot", "a/b")
			require.NoError(t, err)
			assert.Equal(t, catalog.SealOpen, s)
			assert.Equal(t, "", p)
			return nil
		}))
	})
}

func TestInherit(t *testing.T) {
	c := tree(t)
	require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
		return SetPipeline(tx, R, "law", catalog.PipelineKnowledge, "u")
	}))
	t.Run("takes the parent's pipeline", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			e := catalog.Entry{Root: R, Path: "law/z.md", Kind: catalog.KindFile}
			require.NoError(t, Inherit(tx, &e))
			assert.Equal(t, catalog.PipelineKnowledge, e.PipelineEff)
			return nil
		}))
	})
	t.Run("an own value wins", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			e := catalog.Entry{Root: R, Path: "law/y.md", Kind: catalog.KindFile, Pipeline: catalog.PipelineNone}
			require.NoError(t, Inherit(tx, &e))
			assert.Equal(t, catalog.PipelineNone, e.PipelineEff)
			return nil
		}))
	})
}

func TestOrigin(t *testing.T) {
	c := tree(t)
	require.NoError(t, doSeal(c, "law"))
	t.Run("finds the sealing folder and its event", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			by, seq := origin(tx, R, "law/sub/b.md")
			assert.Equal(t, "law", by)
			assert.Positive(t, seq)
			return nil
		}))
	})
	t.Run("a path that is not sealed has no origin", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			by, seq := origin(tx, R, "src/main.go")
			assert.Equal(t, "", by)
			assert.Zero(t, seq)
			return nil
		}))
	})
	t.Run("an unreadable event number reads as 0", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(R, "law")
			require.NoError(t, err)
			e.Attrs["seal_seq"] = "garbage"
			require.NoError(t, tx.UpdateEntry(e))
			by, seq := origin(tx, R, "law/a.md")
			assert.Equal(t, "law", by)
			assert.Zero(t, seq)
			return nil
		}))
	})
}

func TestSeal(t *testing.T) {
	t.Run("sealing one subfolder leaves the parent open", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			s, err := Seal(tx, R, "law/sub", "u")
			require.NoError(t, err)
			assert.Len(t, s.Leaves, 1)
			assert.Equal(t, "b.md", s.Leaves[0].Name, "names are relative to the sealed folder")
			return nil
		}))
		s, _ := eff(t, c, "law/sub/b.md")
		assert.Equal(t, catalog.SealSealed, s)
		s, _ = eff(t, c, "law/a.md")
		assert.Equal(t, catalog.SealOpen, s)
		s, _ = eff(t, c, "law")
		assert.Equal(t, catalog.SealOpen, s)
	})
	t.Run("rules", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, doSeal(c, "law"))
		assert.ErrorContains(t, doSeal(c, "law"), "already sealed")
		assert.ErrorContains(t, doSeal(c, "law/sub"), "already inside a sealed folder")
		assert.ErrorIs(t, doSeal(c, "missing"), catalog.ErrNotFound)
	})
	t.Run("an explicit open inside blocks sealing the parent", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(R, "law/sub")
			require.NoError(t, err)
			e.Seal = catalog.SealOpen
			return tx.UpdateEntry(e)
		}))
		assert.ErrorContains(t, doSeal(c, "law"), "explicitly open")
	})
	t.Run("a file without hash cannot be sealed", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			e := catalog.Entry{Root: R, Path: "law/nohash", Kind: catalog.KindFile}
			require.NoError(t, Inherit(tx, &e))
			return tx.InsertEntry(e)
		}))
		assert.ErrorContains(t, doSeal(c, "law"), "no content hash")
	})
	t.Run("a single file", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, doSeal(c, "src/main.go"))
		s, _ := eff(t, c, "src/main.go")
		assert.Equal(t, catalog.SealSealed, s)
	})
	t.Run("records root, event and file count", func(t *testing.T) {
		c := tree(t)
		var sealed Sealed
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			var err error
			sealed, err = Seal(tx, R, "law", "u")
			return err
		}))
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(R, "law")
			require.NoError(t, err)
			assert.Equal(t, sealed.Root, e.Attrs["seal_root"])
			assert.Equal(t, "2", e.Attrs["seal_files"])
			evs, err := tx.Events(R, catalog.EventFilter{Op: "seal"})
			require.NoError(t, err)
			require.Len(t, evs, 1)
			assert.Equal(t, sealed.Seq, evs[0].Seq)
			return nil
		}))
	})
}

func TestSetPipeline(t *testing.T) {
	c := tree(t)
	require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
		require.NoError(t, SetPipeline(tx, R, "", catalog.PipelineKnowledge, "u"))
		return SetPipeline(tx, R, "src", catalog.PipelineCode, "u")
	}))
	t.Run("refuses an unknown pipeline", func(t *testing.T) {
		err := c.Tx(ctxb, func(tx *catalog.Tx) error { return SetPipeline(tx, R, "src", "bogus", "u") })
		assert.ErrorContains(t, err, "unknown pipeline")
	})
	t.Run("the root's pipeline is inherited", func(t *testing.T) {
		_, p := eff(t, c, "law/a.md")
		assert.Equal(t, catalog.PipelineKnowledge, p)
	})
	t.Run("a folder's own pipeline overrides the root", func(t *testing.T) {
		_, p := eff(t, c, "src/main.go")
		assert.Equal(t, catalog.PipelineCode, p)
	})
	t.Run("the change is journaled", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			evs, err := tx.Events(R, catalog.EventFilter{Op: "pipeline"})
			require.NoError(t, err)
			assert.Len(t, evs, 2)
			return nil
		}))
	})
	t.Run("the value the folder already has is no change and no event", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error { return SetPipeline(tx, R, "src", catalog.PipelineCode, "u") }))
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			evs, err := tx.Events(R, catalog.EventFilter{Op: "pipeline"})
			require.NoError(t, err)
			assert.Len(t, evs, 2)
			return nil
		}))
	})
	t.Run("pipeline and seal are independent", func(t *testing.T) {
		require.NoError(t, doSeal(c, "src"))
		s, p := eff(t, c, "src/main.go")
		assert.Equal(t, catalog.SealSealed, s)
		assert.Equal(t, catalog.PipelineCode, p)
	})
	t.Run("inherit again", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error { return SetPipeline(tx, R, "src", "", "u") }))
		_, p := eff(t, c, "src/main.go")
		assert.Equal(t, catalog.PipelineKnowledge, p)
	})
}

func TestSetSeal(t *testing.T) {
	setSeal := func(c *catalog.Catalog, p, own string) error {
		return c.Tx(ctxb, func(tx *catalog.Tx) error { return SetSeal(tx, R, p, own, "u") })
	}
	t.Run("open lifts a seal of the path itself", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, doSeal(c, "law"))
		require.NoError(t, setSeal(c, "law", catalog.SealOpen))
		s, _ := eff(t, c, "law/sub/b.md")
		assert.Equal(t, catalog.SealOpen, s)
	})
	t.Run("inherit is refused on a sealed path", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, doSeal(c, "law"))
		assert.ErrorContains(t, setSeal(c, "law", ""), "only an explicit open lifts a seal")
		s, _ := eff(t, c, "law/a.md")
		assert.Equal(t, catalog.SealSealed, s)
	})
	t.Run("open inside a sealed folder is refused", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, doSeal(c, "law"))
		assert.ErrorContains(t, setSeal(c, "law/sub", catalog.SealOpen), "no open islands")
	})
	t.Run("inherit drops an explicit open and journals it", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, setSeal(c, "src", catalog.SealOpen))
		require.NoError(t, setSeal(c, "src", ""))
		var evs []catalog.Event
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			var err error
			evs, err = tx.Events(R, catalog.EventFilter{})
			return err
		}))
		require.NotEmpty(t, evs)
		assert.Equal(t, "inherit-seal", evs[len(evs)-1].Op)
	})
	t.Run("sealed is not an own value it sets", func(t *testing.T) {
		assert.ErrorContains(t, setSeal(tree(t), "src", catalog.SealSealed), "sealing goes through Seal")
	})
	t.Run("a missing path is not found", func(t *testing.T) {
		assert.ErrorIs(t, setSeal(tree(t), "missing", catalog.SealOpen), catalog.ErrNotFound)
	})
}

func TestCheckWrite(t *testing.T) {
	c := tree(t)
	require.NoError(t, doSeal(c, "law"))
	t.Run("refuses below a seal and names the folder", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			err := CheckWrite(tx, R, "law/a.md", "update")
			var se *SealedError
			require.ErrorAs(t, err, &se)
			assert.Equal(t, "law", se.By)
			assert.Contains(t, err.Error(), "update")
			return nil
		}))
	})
	t.Run("allows an open path", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			assert.NoError(t, CheckWrite(tx, R, "src/main.go", "update"))
			return nil
		}))
	})
}

func TestCheckSubtree(t *testing.T) {
	c := tree(t)
	require.NoError(t, doSeal(c, "law/sub"))
	t.Run("open parent, sealed child", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			assert.ErrorIs(t, CheckSubtree(tx, R, "law", "delete"), ErrSealed)
			return nil
		}))
	})
	t.Run("the whole root", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			assert.ErrorIs(t, CheckSubtree(tx, R, "", "delete"), ErrSealed)
			return nil
		}))
	})
	t.Run("open subtrees and files pass", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			assert.NoError(t, CheckSubtree(tx, R, "src", "delete"))
			assert.NoError(t, CheckSubtree(tx, R, "law/a.md", "delete"))
			return nil
		}))
	})
}

func TestRecompute(t *testing.T) {
	t.Run("re-derives the subtree parent first", func(t *testing.T) {
		c := tree(t)
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			e, err := tx.GetEntry(R, "law")
			require.NoError(t, err)
			e.Seal, e.Pipeline = catalog.SealSealed, catalog.PipelineCode
			require.NoError(t, tx.UpdateEntry(e))
			require.NoError(t, recompute(tx, R, "law"))
			for _, p := range []string{"law", "law/sub", "law/sub/b.md"} {
				got, err := tx.GetEntry(R, p)
				require.NoError(t, err)
				assert.Equal(t, catalog.SealSealed, got.SealEff, p)
				assert.Equal(t, catalog.PipelineCode, got.PipelineEff, p)
			}
			got, err := tx.GetEntry(R, "src/main.go")
			require.NoError(t, err)
			assert.Equal(t, catalog.SealOpen, got.SealEff, "outside the subtree")
			return nil
		}))
	})
	t.Run("a missing path is an error", func(t *testing.T) {
		c := tree(t)
		err := c.Tx(ctxb, func(tx *catalog.Tx) error { return recompute(tx, R, "missing") })
		assert.ErrorIs(t, err, catalog.ErrNotFound)
	})
}

func TestLeaves(t *testing.T) {
	c := tree(t)
	t.Run("names are relative and sorted", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			l, err := leaves(tx, R, "law")
			require.NoError(t, err)
			require.Len(t, l, 2)
			assert.Equal(t, "a.md", l[0].Name)
			assert.Equal(t, "sub/b.md", l[1].Name)
			return nil
		}))
	})
	t.Run("a file is its own leaf", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			l, err := leaves(tx, R, "src/main.go")
			require.NoError(t, err)
			require.Len(t, l, 1)
			assert.Equal(t, "main.go", l[0].Name)
			return nil
		}))
	})
	t.Run("a missing path is an error", func(t *testing.T) {
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			_, err := leaves(tx, R, "none")
			assert.Error(t, err)
			return nil
		}))
	})
	t.Run("the .seal file is not part of the manifest", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			e := catalog.Entry{Root: R, Path: "law/.seal", Kind: catalog.KindFile, Blob: hexN(9)}
			require.NoError(t, Inherit(tx, &e))
			require.NoError(t, tx.InsertEntry(e))
			l, err := leaves(tx, R, "law")
			require.NoError(t, err)
			assert.Len(t, l, 2)
			return nil
		}))
	})
}

func TestEnsureFolders(t *testing.T) {
	c := tree(t)
	t.Run("creates every missing folder", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			require.NoError(t, EnsureFolders(tx, R, "x/y/z"))
			for _, p := range []string{"x", "x/y", "x/y/z"} {
				e, err := tx.GetEntry(R, p)
				require.NoError(t, err)
				assert.Equal(t, catalog.KindFolder, e.Kind)
			}
			return nil
		}))
	})
	t.Run("existing folders and the root are left alone", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			assert.NoError(t, EnsureFolders(tx, R, "x/y/z"))
			assert.NoError(t, EnsureFolders(tx, R, ""))
			return nil
		}))
	})
	t.Run("new folders inherit a seal", func(t *testing.T) {
		require.NoError(t, doSeal(c, "law"))
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error { return EnsureFolders(tx, R, "law/new") }))
		s, _ := eff(t, c, "law/new")
		assert.Equal(t, catalog.SealSealed, s)
	})
}

func TestVerify(t *testing.T) {
	c := tree(t)
	require.NoError(t, doSeal(c, "law"))
	check := func(t *testing.T) (int, []Problem) {
		var n int
		var ps []Problem
		require.NoError(t, c.View(ctxb, func(tx *catalog.Tx) error {
			var err error
			n, ps, err = Verify(tx, R, "")
			return err
		}))
		return n, ps
	}
	t.Run("an untouched seal checks out", func(t *testing.T) {
		n, ps := check(t)
		assert.Equal(t, 1, n)
		assert.Empty(t, ps)
	})
	t.Run("added file", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error {
			return tx.InsertEntry(catalog.Entry{Root: R, Path: "law/extra.md", Kind: catalog.KindFile, Blob: hexN(8), SealEff: catalog.SealSealed})
		}))
		_, ps := check(t)
		require.Len(t, ps, 1)
		assert.Equal(t, "law", ps[0].Path)
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error { return tx.DeleteEntry(R, "law/extra.md") }))
	})
	t.Run("removed file", func(t *testing.T) {
		require.NoError(t, c.Tx(ctxb, func(tx *catalog.Tx) error { return tx.DeleteEntry(R, "law/a.md") }))
		_, ps := check(t)
		assert.Len(t, ps, 1)
	})
}
