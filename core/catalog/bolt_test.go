package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

// tamper rewrites the stored payload of event seq behind the catalog's back,
// the way an attacker with access to the file would.
func tamper(t *testing.T, c *Catalog, root string, seq int64) {
	require.NoError(t, c.db.Update(func(tx *bolt.Tx) error {
		bk := tx.Bucket(bktEvent)
		k := eventKey(root, seq)
		var e Event
		require.NoError(t, json.Unmarshal(bk.Get(k), &e))
		e.Payload = "forged"
		raw, err := json.Marshal(e)
		require.NoError(t, err)
		return bk.Put(k, raw)
	}))
}

// remove deletes event seq behind the catalog's back.
func remove(t *testing.T, c *Catalog, root string, seq int64) {
	require.NoError(t, c.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bktEvent).Delete(eventKey(root, seq))
	}))
}

// entriesCatalog returns a catalog with the entries the entry cases read: a/x.md and
// ab share blob h1, a/y.md is sealed.
func entriesCatalog(t *testing.T) *Catalog {
	cat := newCatalog(t)
	write(t, cat, func(tx *Tx) error {
		for _, e := range []Entry{
			{Root: testRoot, Path: "", Kind: KindFolder, SealEff: SealOpen},
			{Root: testRoot, Path: "a", Kind: KindFolder, SealEff: SealOpen},
			{Root: testRoot, Path: "a/x.md", Kind: KindFile, Blob: "h1", Size: 3, SealEff: SealOpen, Attrs: map[string]string{"k": "v"}},
			{Root: testRoot, Path: "a/y.md", Kind: KindFile, Blob: "h2", SealEff: SealSealed},
			{Root: testRoot, Path: "ab", Kind: KindFile, Blob: "h1", SealEff: SealOpen},
		} {
			require.NoError(t, tx.InsertEntry(e))
		}
		return nil
	})
	return cat
}

// blobsCatalog returns a catalog with the blob rows the blob cases read: h1 was put
// twice (the second wins), h2 is an orphan.
func blobsCatalog(t *testing.T) *Catalog {
	cat := newCatalog(t)
	write(t, cat, func(tx *Tx) error {
		require.NoError(t, tx.PutBlob(BlobRow{Root: testRoot, Hash: "h1", Size: 10, Refs: 2, Derived: map[string]string{"outline": "v1"}}))
		require.NoError(t, tx.PutBlob(BlobRow{Root: testRoot, Hash: "h2", Size: 5, Refs: 0}))
		return tx.PutBlob(BlobRow{Root: testRoot, Hash: "h1", Size: 10, Refs: 3, Mime: "text/plain",
			Derived: map[string]string{"outline": "v2", "id:doc": "doc.md"}})
	})
	return cat
}

// linksCatalog returns a catalog with the links the link cases read: b1 has two
// cites, one defines and one supersedes, b2 one cites.
func linksCatalog(t *testing.T) *Catalog {
	cat := newCatalog(t)
	write(t, cat, func(tx *Tx) error {
		require.NoError(t, tx.ReplaceLinks(testRoot, "cites", "b1", []Link{
			{Dst: "x", Resolved: true, SrcStart: 1, SrcEnd: 2, Attrs: map[string]string{"a": "1"}},
			{Dst: "y", Resolved: false},
		}))
		require.NoError(t, tx.ReplaceLinks(testRoot, "defines", "b1", []Link{{Dst: "s0", DstKind: "section", Resolved: true}}))
		require.NoError(t, tx.ReplaceLinks(testRoot, "cites", "b2", []Link{{Dst: "x", Resolved: true}}))
		return tx.ReplaceLinks(testRoot, "supersedes", "b1", []Link{{Dst: "b0", Resolved: true}})
	})
	return cat
}

// journalCatalog returns a catalog with the events the event cases read: five adds,
// alternating d0/f and d1/f, then a move of d0/f to z/f.
func journalCatalog(t *testing.T) *Catalog {
	cat := newCatalog(t)
	write(t, cat, func(tx *Tx) error {
		for i := range 5 {
			if _, err := tx.AppendEvent(Event{Root: testRoot, Op: "add", Path: fmt.Sprintf("d%d/f", i%2), Actor: "t", Blob: "b"}); err != nil {
				return err
			}
		}
		_, err := tx.AppendEvent(Event{Root: testRoot, Op: "move", Path: "d0/f", Dest: "z/f"})
		return err
	})
	return cat
}

// rowKeys are the entity keys the row scan cases read, in bytewise order.
var rowKeys = []string{"a", "a:1", "a:2", "ab", "b:1", "c", "norm:bgb/§ 1", "norm:bgb/§ 10", "norm:bgb/§ 2", "ä"}

// rowsCatalog returns a catalog with rowKeys in the entity table of testRoot and
// one row of another root.
func rowsCatalog(t *testing.T) *Catalog {
	cat := newCatalog(t)
	write(t, cat, func(tx *Tx) error {
		for _, k := range rowKeys {
			require.NoError(t, tx.PutRow(testRoot, TableEntity, k, []byte(k)))
		}
		return tx.PutRow("r2", TableEntity, "a:9", []byte("other root"))
	})
	return cat
}

// scanLinks returns the links of f in testRoot.
func scanLinks(t *testing.T, cat *Catalog, f LinkFilter) []Link {
	t.Helper()
	var out []Link
	read(t, cat, func(tx *Tx) error {
		var err error
		out, err = tx.ScanLinks(testRoot, f)
		return err
	})
	return out
}

// fillEvents appends four events with the payload "orig".
func fillEvents(t *testing.T, cat *Catalog) {
	t.Helper()
	write(t, cat, func(tx *Tx) error {
		for range 4 {
			if _, err := tx.AppendEvent(Event{Root: testRoot, Op: "add", Path: "f", Payload: "orig"}); err != nil {
				return err
			}
		}
		return nil
	})
}

// scanKeys returns the keys ScanRows finds for f.
func scanKeys(t *testing.T, cat *Catalog, root string, tb Table, f RowFilter) []string {
	t.Helper()
	var out []string
	read(t, cat, func(tx *Tx) error {
		rs, err := tx.ScanRows(root, tb, f)
		require.NoError(t, err)
		for _, r := range rs {
			out = append(out, r.Key)
		}
		return nil
	})
	return out
}

// boltBucket runs fn on a scratch bucket of a fresh bbolt file.
func boltBucket(t *testing.T, fn func(bk *bolt.Bucket) error) {
	t.Helper()
	db, err := bolt.Open(filepath.Join(t.TempDir(), "x.bolt"), 0o644, nil)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Update(func(tx *bolt.Tx) error {
		bk, err := tx.CreateBucket([]byte("b"))
		require.NoError(t, err)
		return fn(bk)
	}))
}

// readTx runs fn in a view of c that must succeed.
func readTx(t *testing.T, c *Catalog, fn func(tx *Tx)) {
	t.Helper()
	read(t, c, func(tx *Tx) error { fn(tx); return nil })
}

func TestBktRow(t *testing.T) {
	t.Run("the bucket is named after the table", func(t *testing.T) {
		assert.Equal(t, []byte("ent"), bktRow(TableEntity))
	})
}

func TestOpen(t *testing.T) {
	t.Run("creates parent folders", func(t *testing.T) {
		c, err := Open(filepath.Join(t.TempDir(), "a", "b"), 0)
		require.NoError(t, err)
		assert.NoError(t, c.Close())
	})
	t.Run("is one file, nothing else", func(t *testing.T) {
		dir := t.TempDir()
		c, err := Open(dir, time.Second)
		require.NoError(t, err)
		defer c.Close()
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, FileName, entries[0].Name())
	})
	t.Run("creates every bucket", func(t *testing.T) {
		c, err := Open(t.TempDir(), time.Second)
		require.NoError(t, err)
		defer c.Close()
		require.NoError(t, c.db.View(func(tx *bolt.Tx) error {
			for _, bk := range [][]byte{bktEntry, bktBlob, bktLink, bktLinkSrc, bktEvent} {
				assert.NotNil(t, tx.Bucket(bk), string(bk))
			}
			for _, tb := range tables {
				assert.NotNil(t, tx.Bucket(bktRow(tb)), string(tb))
			}
			return nil
		}))
	})
	t.Run("persists across reopen", func(t *testing.T) {
		dir := t.TempDir()
		c, err := Open(dir, time.Second)
		require.NoError(t, err)
		require.NoError(t, c.Tx(t.Context(), func(tx *Tx) error {
			_, err := tx.AppendEvent(Event{Root: "r", Op: "add"})
			return err
		}))
		require.NoError(t, c.Close())
		c, err = Open(dir, time.Second)
		require.NoError(t, err)
		defer c.Close()
		n, err := Verify(t.Context(), c, "r")
		require.NoError(t, err)
		assert.Equal(t, 1, n)
	})
	t.Run("a second open waits then fails", func(t *testing.T) {
		dir := t.TempDir()
		c, err := Open(dir, time.Second)
		require.NoError(t, err)
		defer c.Close()
		_, err = Open(dir, 100*time.Millisecond)
		assert.Error(t, err, "bbolt allows one process at a time")
	})
	t.Run("a file that is no catalog is an error", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, FileName), []byte(strings.Repeat("x", 8192)), 0o644))
		_, err := Open(dir, time.Second)
		assert.Error(t, err)
	})
}

func BenchmarkOpen(b *testing.B) {
	dir := b.TempDir()
	c, err := Open(dir, 0)
	require.NoError(b, err)
	benchCorpus(b, c)
	require.NoError(b, c.Close())
	b.ReportAllocs()
	for b.Loop() {
		c, err := Open(dir, 0)
		require.NoError(b, err)
		require.NoError(b, c.Close())
	}
}

func TestBuckets(t *testing.T) {
	t.Run("the four tables, the link index and every row table", func(t *testing.T) {
		assert.Len(t, buckets(), 5+len(tables))
	})
}

func TestEnsureBuckets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.bolt")
	db, err := bolt.Open(path, 0o644, nil)
	require.NoError(t, err)
	defer db.Close()
	t.Run("creates the missing buckets", func(t *testing.T) {
		require.NoError(t, ensureBuckets(db))
		require.NoError(t, db.View(func(tx *bolt.Tx) error {
			for _, bk := range buckets() {
				assert.NotNil(t, tx.Bucket(bk), string(bk))
			}
			return nil
		}))
	})
	t.Run("writes nothing when every bucket is there", func(t *testing.T) {
		txid := func() int {
			var id int
			require.NoError(t, db.View(func(tx *bolt.Tx) error { id = tx.ID(); return nil }))
			return id
		}
		before := txid()
		require.NoError(t, ensureBuckets(db))
		assert.Equal(t, before, txid(), "no write transaction was committed")
	})
}

func TestCatalog_Close(t *testing.T) {
	t.Run("a closed catalog refuses transactions", func(t *testing.T) {
		cat := newCatalog(t)
		require.NoError(t, cat.Close())
		assert.Error(t, cat.Tx(t.Context(), func(*Tx) error { return nil }))
	})
}

func TestCatalog_Tx(t *testing.T) {
	t.Run("a failed transaction leaves nothing behind", func(t *testing.T) {
		cat := newCatalog(t)
		boom := errors.New("boom")
		err := cat.Tx(t.Context(), func(tx *Tx) error {
			require.NoError(t, tx.InsertEntry(Entry{Root: testRoot, Path: "gone", Kind: KindFile}))
			require.NoError(t, tx.PutBlob(BlobRow{Root: testRoot, Hash: "h", Refs: 1}))
			require.NoError(t, tx.ReplaceLinks(testRoot, "cites", "h", []Link{{Dst: "x"}}))
			require.NoError(t, tx.PutRow(testRoot, TableMention, "h", []byte("m")))
			_, err := tx.AppendEvent(Event{Root: testRoot, Op: "add", Path: "gone"})
			require.NoError(t, err)
			return boom
		})
		assert.ErrorIs(t, err, boom)
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetEntry(testRoot, "gone")
			assert.ErrorIs(t, err, ErrNotFound)
			_, err = tx.GetBlob(testRoot, "h")
			assert.ErrorIs(t, err, ErrNotFound)
			ls, err := tx.ScanLinks(testRoot, LinkFilter{})
			require.NoError(t, err)
			assert.Empty(t, ls)
			_, err = tx.GetRow(testRoot, TableMention, "h")
			assert.ErrorIs(t, err, ErrNotFound)
			evs, err := tx.Events(testRoot, EventFilter{})
			require.NoError(t, err)
			assert.Empty(t, evs)
			return nil
		})
	})
	t.Run("a committed transaction is whole", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			require.NoError(t, tx.PutEntry(Entry{Root: testRoot, Path: "kept", Kind: KindFile, Blob: "b"}))
			require.NoError(t, tx.ReplaceLinks(testRoot, "cites", "b", []Link{{Dst: "y"}}))
			_, err := tx.AppendEvent(Event{Root: testRoot, Op: "add", Path: "kept"})
			return err
		})
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetEntry(testRoot, "kept")
			assert.NoError(t, err)
			ls, err := tx.ScanLinks(testRoot, LinkFilter{})
			require.NoError(t, err)
			assert.Len(t, ls, 1)
			return nil
		})
	})

	t.Run("a done context runs nothing", func(t *testing.T) {
		c := newCatalog(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		ran := false
		assert.Error(t, c.Tx(ctx, func(*Tx) error { ran = true; return nil }))
		assert.False(t, ran)
	})

	t.Run("a panic inside a transaction is a rolled-back crash", func(t *testing.T) {
		c := newCatalog(t)
		func() {
			defer func() { _ = recover() }()
			_ = c.Tx(t.Context(), func(tx *Tx) error {
				_ = tx.PutEntry(Entry{Root: "r", Path: "p", Kind: KindFile})
				_, _ = tx.AppendEvent(Event{Root: "r", Op: "add"})
				panic("simulated crash mid-transaction")
			})
		}()
		read(t, c, func(tx *Tx) error {
			_, err := tx.GetEntry("r", "p")
			assert.ErrorIs(t, err, ErrNotFound)
			evs, err := tx.Events("r", EventFilter{})
			require.NoError(t, err)
			assert.Empty(t, evs)
			return nil
		})
		write(t, c, func(tx *Tx) error {
			e, err := tx.AppendEvent(Event{Root: "r", Op: "add"})
			assert.Equal(t, int64(1), e.Seq, "the next transaction continues the chain from nothing")
			return err
		})
	})

	t.Run("a committed transaction is whole after reopening", func(t *testing.T) {
		dir := t.TempDir()
		c, err := Open(dir, time.Second)
		require.NoError(t, err)
		write(t, c, func(tx *Tx) error {
			require.NoError(t, tx.PutEntry(Entry{Root: "r", Path: "kept", Kind: KindFile, Blob: "b"}))
			require.NoError(t, tx.ReplaceLinks("r", "cites", "b", []Link{{Dst: "y"}}))
			_, err := tx.AppendEvent(Event{Root: "r", Op: "add", Path: "kept"})
			return err
		})
		require.NoError(t, c.Close())
		c2, err := Open(dir, time.Second)
		require.NoError(t, err)
		defer c2.Close()
		read(t, c2, func(tx *Tx) error {
			_, err := tx.GetEntry("r", "kept")
			assert.NoError(t, err)
			ls, err := tx.ScanLinks("r", LinkFilter{})
			require.NoError(t, err)
			assert.Len(t, ls, 1)
			evs, err := tx.Events("r", EventFilter{})
			require.NoError(t, err)
			assert.Len(t, evs, 1)
			return nil
		})
	})
}

func TestCatalog_View(t *testing.T) {
	cat := newCatalog(t)
	writes := map[string]func(tx *Tx) error{
		"insert entry": func(tx *Tx) error { return tx.InsertEntry(Entry{Root: testRoot, Path: "ro", Kind: KindFile}) },
		"put row":      func(tx *Tx) error { return tx.PutRow(testRoot, TableMeta, "k", []byte("v")) },
		"delete row":   func(tx *Tx) error { return tx.DeleteRow(testRoot, TableMeta, "k") },
		"append event": func(tx *Tx) error { _, err := tx.AppendEvent(Event{Root: testRoot, Op: "add"}); return err },
	}
	for name, fn := range writes {
		t.Run(name+" fails in a read-only view", func(t *testing.T) {
			assert.Error(t, cat.View(t.Context(), fn))
		})
	}
	t.Run("reads what was committed", func(t *testing.T) {
		write(t, cat, func(tx *Tx) error { return tx.PutEntry(Entry{Root: testRoot, Path: "f", Kind: KindFile}) })
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetEntry(testRoot, "f")
			assert.NoError(t, err)
			return nil
		})
	})
	t.Run("returns the error of fn", func(t *testing.T) {
		boom := errors.New("boom")
		assert.ErrorIs(t, cat.View(t.Context(), func(*Tx) error { return boom }), boom)
	})

	t.Run("a done context runs nothing", func(t *testing.T) {
		c := newCatalog(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		ran := false
		assert.Error(t, c.View(ctx, func(*Tx) error { ran = true; return nil }))
		assert.False(t, ran)
	})
}

func TestTx_wbk(t *testing.T) {
	c := newCatalog(t)
	t.Run("a view refuses to write", func(t *testing.T) {
		readTx(t, c, func(tx *Tx) {
			_, err := tx.wbk(bktEntry)
			assert.ErrorIs(t, err, errReadOnly)
		})
	})
	t.Run("links and events fill their pages", func(t *testing.T) {
		write(t, c, func(tx *Tx) error {
			for _, name := range [][]byte{bktLink, bktEvent} {
				bk, err := tx.wbk(name)
				require.NoError(t, err)
				assert.InDelta(t, 0.9, bk.FillPercent, 1e-9, string(name))
			}
			bk, err := tx.wbk(bktEntry)
			require.NoError(t, err)
			assert.InDelta(t, bolt.DefaultFillPercent, bk.FillPercent, 1e-9, "other buckets keep the default")
			return nil
		})
	})
}

func TestKey(t *testing.T) {
	t.Run("joins the parts with NUL", func(t *testing.T) {
		assert.Equal(t, []byte("r\x00a\x00b"), key("r", "a", "b"))
	})
	t.Run("the root alone is the root", func(t *testing.T) { assert.Equal(t, []byte("r"), key("r")) })
}

func TestPrefixOf(t *testing.T) {
	t.Run("ends in NUL", func(t *testing.T) { assert.Equal(t, []byte("r\x00a\x00"), prefixOf("r", "a")) })
	t.Run("one root is not the prefix of another", func(t *testing.T) {
		assert.False(t, strings.HasPrefix(string(key("r2", "x")), string(prefixOf("r"))))
	})
}

func TestGet(t *testing.T) {
	t.Run("decodes the value", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			require.NoError(t, put(bk, []byte("k"), Entry{Path: "p"}))
			e, err := get[Entry](bk, []byte("k"))
			require.NoError(t, err)
			assert.Equal(t, "p", e.Path)
			return nil
		})
	})
	t.Run("a missing key is not found", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			_, err := get[Entry](bk, []byte("k"))
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
	t.Run("a broken value is an error and the zero value", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			require.NoError(t, bk.Put([]byte("k"), []byte(`{"Path":"p","Size":"x"}`)))
			e, err := get[Entry](bk, []byte("k"))
			assert.Error(t, err)
			assert.Equal(t, Entry{}, e)
			return nil
		})
	})
}

func FuzzGet(f *testing.F) {
	db, err := bolt.Open(filepath.Join(f.TempDir(), "x.bolt"), 0o644, nil)
	require.NoError(f, err)
	f.Cleanup(func() { db.Close() })
	f.Add([]byte(`{"Root":"r","Path":"a","Attrs":{"k":"v"}}`))
	f.Add([]byte(`{"Size":"x"}`))
	f.Add([]byte(`[]`))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		require.NoError(t, db.Update(func(tx *bolt.Tx) error {
			bk, err := tx.CreateBucketIfNotExists([]byte("b"))
			require.NoError(t, err)
			require.NoError(t, bk.Put([]byte("k"), raw))
			e, err := get[Entry](bk, []byte("k"))
			if err == nil {
				assert.LessOrEqual(t, len(e.Path)+len(e.Root)+len(e.Attrs), len(raw))
			}
			return nil
		}))
	})
}

func TestPut(t *testing.T) {
	t.Run("stores the value as JSON", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			require.NoError(t, put(bk, []byte("k"), map[string]int{"a": 1}))
			assert.JSONEq(t, `{"a":1}`, string(bk.Get([]byte("k"))))
			return nil
		})
	})
	t.Run("a value JSON cannot encode is an error", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			assert.Error(t, put(bk, []byte("k"), func() {}))
			assert.Nil(t, bk.Get([]byte("k")))
			return nil
		})
	})
}

func TestScan(t *testing.T) {
	fill := func(bk *bolt.Bucket) {
		for _, k := range []string{"a\x001", "a\x002", "a\x003", "b\x001"} {
			require.NoError(t, put(bk, []byte(k), k))
		}
	}
	t.Run("walks the prefix in key order", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			fill(bk)
			got, err := scan(bk, []byte("a\x00"), func(string) (bool, bool) { return true, false })
			require.NoError(t, err)
			assert.Equal(t, []string{"a\x001", "a\x002", "a\x003"}, got)
			return nil
		})
	})
	t.Run("keeps what fn keeps and stops when it says so", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			fill(bk)
			got, err := scan(bk, []byte("a\x00"), func(s string) (bool, bool) { return s != "a\x001", s == "a\x002" })
			require.NoError(t, err)
			assert.Equal(t, []string{"a\x002"}, got)
			return nil
		})
	})
	t.Run("a broken value is an error", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			require.NoError(t, bk.Put([]byte("a\x001"), []byte("{")))
			_, err := scan(bk, []byte("a\x00"), func(string) (bool, bool) { return true, false })
			assert.Error(t, err)
			return nil
		})
	})
}

func TestContains(t *testing.T) {
	t.Run("finds a member", func(t *testing.T) { assert.True(t, contains([]string{"a", "b"}, "b")) })
	t.Run("misses a non-member", func(t *testing.T) { assert.False(t, contains([]string{"a"}, "b")) })
	t.Run("nothing is in nil", func(t *testing.T) { assert.False(t, contains(nil, "")) })
}

func TestTx_GetEntry(t *testing.T) {
	t.Run("returns every field", func(t *testing.T) {
		read(t, entriesCatalog(t), func(tx *Tx) error {
			e, err := tx.GetEntry(testRoot, "a/x.md")
			require.NoError(t, err)
			assert.Equal(t, Entry{Root: testRoot, Path: "a/x.md", Kind: KindFile, Blob: "h1", Size: 3,
				SealEff: SealOpen, Attrs: map[string]string{"k": "v"}}, e)
			return nil
		})
	})
	t.Run("a missing entry is not found", func(t *testing.T) {
		read(t, entriesCatalog(t), func(tx *Tx) error {
			_, err := tx.GetEntry(testRoot, "nope")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
	t.Run("an entry belongs to its root", func(t *testing.T) {
		read(t, entriesCatalog(t), func(tx *Tx) error {
			_, err := tx.GetEntry("r2", "a/x.md")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
}

func BenchmarkTx_GetEntry(b *testing.B) {
	c := benchCatalog(b)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		require.NoError(b, c.View(b.Context(), func(tx *Tx) error {
			_, err := tx.GetEntry("r", benchPath(i*7))
			return err
		}))
	}
}

func TestTx_InsertEntry(t *testing.T) {
	t.Run("stores a new entry", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			return tx.InsertEntry(Entry{Root: testRoot, Path: "f", Kind: KindFile, Blob: "b"})
		})
		read(t, cat, func(tx *Tx) error {
			e, err := tx.GetEntry(testRoot, "f")
			require.NoError(t, err)
			assert.Equal(t, "b", e.Blob)
			return nil
		})
	})
	t.Run("a present entry is an error that keeps the transaction usable", func(t *testing.T) {
		write(t, entriesCatalog(t), func(tx *Tx) error {
			assert.ErrorIs(t, tx.InsertEntry(Entry{Root: testRoot, Path: "a", Kind: KindFolder}), errExists)
			assert.NoError(t, tx.InsertEntry(Entry{Root: testRoot, Path: "later", Kind: KindFile}))
			return nil
		})
	})
}

func TestTx_UpdateEntry(t *testing.T) {
	t.Run("replaces a present entry", func(t *testing.T) {
		cat := entriesCatalog(t)
		write(t, cat, func(tx *Tx) error {
			return tx.UpdateEntry(Entry{Root: testRoot, Path: "a/x.md", Kind: KindFile, Blob: "h9"})
		})
		read(t, cat, func(tx *Tx) error {
			e, err := tx.GetEntry(testRoot, "a/x.md")
			require.NoError(t, err)
			assert.Equal(t, "h9", e.Blob)
			assert.Nil(t, e.Attrs, "every field is replaced")
			return nil
		})
	})
	t.Run("an absent entry is not found", func(t *testing.T) {
		write(t, entriesCatalog(t), func(tx *Tx) error {
			assert.ErrorIs(t, tx.UpdateEntry(Entry{Root: testRoot, Path: "zzz", Kind: KindFile}), ErrNotFound)
			return nil
		})
	})
}

func TestTx_PutEntry(t *testing.T) {
	t.Run("inserts and then replaces", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			require.NoError(t, tx.PutEntry(Entry{Root: testRoot, Path: "new", Kind: KindFile, Blob: "h5"}))
			return tx.PutEntry(Entry{Root: testRoot, Path: "new", Kind: KindFile, Blob: "h6"})
		})
		read(t, cat, func(tx *Tx) error {
			e, err := tx.GetEntry(testRoot, "new")
			require.NoError(t, err)
			assert.Equal(t, "h6", e.Blob)
			return nil
		})
	})
}

func BenchmarkTx_PutEntry(b *testing.B) {
	c, err := Open(b.TempDir(), 0)
	require.NoError(b, err)
	b.Cleanup(func() { c.Close() })
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		require.NoError(b, c.Tx(b.Context(), func(tx *Tx) error {
			for range 1000 {
				i++
				if err := tx.PutEntry(Entry{Root: "r", Path: benchPath(i), Kind: KindFile, Blob: fmt.Sprintf("%064x", i), Size: 4000}); err != nil {
					return err
				}
			}
			return nil
		}))
	}
}

func TestTx_DeleteEntry(t *testing.T) {
	t.Run("removes the entry", func(t *testing.T) {
		cat := entriesCatalog(t)
		write(t, cat, func(tx *Tx) error { return tx.DeleteEntry(testRoot, "ab") })
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetEntry(testRoot, "ab")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
	t.Run("an absent entry is not found", func(t *testing.T) {
		write(t, entriesCatalog(t), func(tx *Tx) error {
			assert.ErrorIs(t, tx.DeleteEntry(testRoot, "nope"), ErrNotFound)
			return nil
		})
	})
}

func TestTx_ScanEntries(t *testing.T) {
	cat := entriesCatalog(t)
	scan := func(t *testing.T, prefix string, f EntryFilter) []string {
		var out []string
		read(t, cat, func(tx *Tx) error {
			es, err := tx.ScanEntries(testRoot, prefix, f)
			require.NoError(t, err)
			for _, e := range es {
				out = append(out, e.Path)
			}
			return nil
		})
		return out
	}
	t.Run("prefix a/ does not match ab", func(t *testing.T) {
		assert.Equal(t, []string{"a/x.md", "a/y.md"}, scan(t, "a/", EntryFilter{}))
	})
	t.Run("the empty prefix returns the root in path order", func(t *testing.T) {
		assert.Equal(t, []string{"", "a", "a/x.md", "a/y.md", "ab"}, scan(t, "", EntryFilter{}))
	})
	t.Run("filters by effective seal", func(t *testing.T) {
		assert.Equal(t, []string{"a/y.md"}, scan(t, "", EntryFilter{SealEff: SealSealed}))
	})
	t.Run("filters by blob", func(t *testing.T) {
		assert.Equal(t, []string{"a/x.md", "ab"}, scan(t, "", EntryFilter{Blob: "h1"}))
	})
	t.Run("filters by kind up to the limit", func(t *testing.T) {
		assert.Equal(t, []string{"a/x.md", "a/y.md"}, scan(t, "", EntryFilter{Kind: KindFile, Limit: 2}))
	})
	t.Run("roots are isolated", func(t *testing.T) {
		other := newCatalog(t)
		write(t, other, func(tx *Tx) error {
			require.NoError(t, tx.InsertEntry(Entry{Root: "r1", Path: "f", Kind: KindFile, Blob: "a"}))
			return tx.InsertEntry(Entry{Root: "r2", Path: "f", Kind: KindFile, Blob: "b"})
		})
		read(t, other, func(tx *Tx) error {
			a, err := tx.ScanEntries("r1", "", EntryFilter{})
			require.NoError(t, err)
			require.Len(t, a, 1)
			assert.Equal(t, "a", a[0].Blob)
			b, err := tx.ScanEntries("r2", "", EntryFilter{})
			require.NoError(t, err)
			assert.Len(t, b, 1)
			return nil
		})
	})
}

func BenchmarkTx_ScanEntries(b *testing.B) {
	c := benchCatalog(b)
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		require.NoError(b, c.View(b.Context(), func(tx *Tx) error {
			_, err := tx.ScanEntries("r", fmt.Sprintf("d%04d/", i%2027), EntryFilter{})
			return err
		}))
	}
}

func TestTx_GetBlob(t *testing.T) {
	t.Run("returns every field", func(t *testing.T) {
		read(t, blobsCatalog(t), func(tx *Tx) error {
			b, err := tx.GetBlob(testRoot, "h1")
			require.NoError(t, err)
			assert.Equal(t, BlobRow{Root: testRoot, Hash: "h1", Size: 10, Refs: 3, Mime: "text/plain",
				Derived: map[string]string{"outline": "v2", "id:doc": "doc.md"}}, b)
			return nil
		})
	})
	t.Run("a missing blob is not found", func(t *testing.T) {
		read(t, blobsCatalog(t), func(tx *Tx) error {
			_, err := tx.GetBlob(testRoot, "zz")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
}

func TestTx_PutBlob(t *testing.T) {
	t.Run("a second put replaces the row", func(t *testing.T) {
		read(t, blobsCatalog(t), func(tx *Tx) error {
			b, err := tx.GetBlob(testRoot, "h1")
			require.NoError(t, err)
			assert.Equal(t, 3, b.Refs)
			assert.Equal(t, "v2", b.Derived["outline"])
			return nil
		})
	})
	t.Run("an empty derived map reads back as nil", func(t *testing.T) {
		read(t, blobsCatalog(t), func(tx *Tx) error {
			b, err := tx.GetBlob(testRoot, "h2")
			require.NoError(t, err)
			assert.Empty(t, b.Derived)
			return nil
		})
	})
}

func TestTx_ScanBlobs(t *testing.T) {
	cat := blobsCatalog(t)
	scan := func(t *testing.T, root string, f BlobFilter) []string {
		var out []string
		read(t, cat, func(tx *Tx) error {
			bs, err := tx.ScanBlobs(root, f)
			require.NoError(t, err)
			for _, b := range bs {
				out = append(out, b.Hash)
			}
			return nil
		})
		return out
	}
	t.Run("returns every row in hash order", func(t *testing.T) {
		assert.Equal(t, []string{"h1", "h2"}, scan(t, testRoot, BlobFilter{}))
	})
	t.Run("keeps only orphans", func(t *testing.T) {
		assert.Equal(t, []string{"h2"}, scan(t, testRoot, BlobFilter{Orphans: true}))
	})
	t.Run("keeps rows with a derived key", func(t *testing.T) {
		assert.Equal(t, []string{"h1"}, scan(t, testRoot, BlobFilter{DerivedKey: "id:doc"}))
	})
	t.Run("keeps rows with a derived value", func(t *testing.T) {
		assert.Equal(t, []string{"h1"}, scan(t, testRoot, BlobFilter{DerivedKey: "outline", DerivedVal: "v2"}))
		assert.Empty(t, scan(t, testRoot, BlobFilter{DerivedKey: "outline", DerivedVal: "v1"}))
	})
	t.Run("a quote in the derived key is data", func(t *testing.T) {
		assert.Empty(t, scan(t, testRoot, BlobFilter{DerivedKey: "o'utline", DerivedVal: "v2"}))
	})
	t.Run("stops at the limit", func(t *testing.T) {
		assert.Equal(t, []string{"h1"}, scan(t, testRoot, BlobFilter{Limit: 1}))
	})
	t.Run("no dedup across roots", func(t *testing.T) {
		assert.Empty(t, scan(t, "r2", BlobFilter{}))
	})
}

func TestLinkKey(t *testing.T) {
	t.Run("pads the ord so keys sort like numbers", func(t *testing.T) {
		assert.Less(t, string(linkKey("r", "t", "s", 9)), string(linkKey("r", "t", "s", 10)))
		assert.Equal(t, []byte("r\x00t\x00s\x000000000009"), linkKey("r", "t", "s", 9))
	})
}

func TestTx_ReplaceLinks(t *testing.T) {
	t.Run("assigns ord and forces the group", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			return tx.ReplaceLinks(testRoot, "cites", "b1", []Link{{Root: "x", Typ: "x", SrcBlob: "x", Ord: 7, Dst: "d"}, {Dst: "e"}})
		})
		ls := scanLinks(t, cat, LinkFilter{})
		require.Len(t, ls, 2)
		assert.Equal(t, Link{Root: testRoot, Typ: "cites", SrcBlob: "b1", Ord: 0, Dst: "d"}, ls[0])
		assert.Equal(t, 1, ls[1].Ord)
	})
	t.Run("keeps every field of a link", func(t *testing.T) {
		ls := scanLinks(t, linksCatalog(t), LinkFilter{Typ: "cites", SrcBlob: "b1"})
		require.Len(t, ls, 2)
		assert.Equal(t, Link{Root: testRoot, Typ: "cites", SrcBlob: "b1", Dst: "x", Resolved: true, SrcStart: 1, SrcEnd: 2,
			Attrs: map[string]string{"a": "1"}}, ls[0])
	})
	t.Run("replacing shrinks the group", func(t *testing.T) {
		cat := linksCatalog(t)
		write(t, cat, func(tx *Tx) error { return tx.ReplaceLinks(testRoot, "cites", "b1", []Link{{Dst: "z"}}) })
		ls := scanLinks(t, cat, LinkFilter{Typ: "cites", SrcBlob: "b1"})
		require.Len(t, ls, 1)
		assert.Equal(t, "z", ls[0].Dst)
	})
	t.Run("an empty slice deletes the group", func(t *testing.T) {
		cat := linksCatalog(t)
		write(t, cat, func(tx *Tx) error { return tx.ReplaceLinks(testRoot, "cites", "b2", nil) })
		assert.Len(t, scanLinks(t, cat, LinkFilter{Typ: "cites"}), 2, "only the cites of b1 are left")
		write(t, cat, func(tx *Tx) error { return tx.ReplaceLinks(testRoot, "cites", "b1", nil) })
		assert.Empty(t, scanLinks(t, cat, LinkFilter{Typ: "cites"}))
	})

	t.Run("keeps the source index in step", func(t *testing.T) {
		c := newCatalog(t)
		indexed := func() bool {
			var ok bool
			require.NoError(t, c.db.View(func(tx *bolt.Tx) error {
				ok = tx.Bucket(bktLinkSrc).Get(key("r", "b", "cites")) != nil
				return nil
			}))
			return ok
		}
		write(t, c, func(tx *Tx) error { return tx.ReplaceLinks("r", "cites", "b", []Link{{Dst: "x"}}) })
		assert.True(t, indexed())
		write(t, c, func(tx *Tx) error { return tx.ReplaceLinks("r", "cites", "b", nil) })
		assert.False(t, indexed())
	})
}

func BenchmarkTx_ReplaceLinks(b *testing.B) {
	c, err := Open(b.TempDir(), 0)
	require.NoError(b, err)
	b.Cleanup(func() { c.Close() })
	ls := benchLinks()
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		require.NoError(b, c.Tx(b.Context(), func(tx *Tx) error {
			return tx.ReplaceLinks("r", "cites", fmt.Sprintf("b%08d", i), ls)
		}))
	}
}

func TestDeleteRange(t *testing.T) {
	t.Run("deletes every key with the prefix and counts them", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			for _, k := range []string{"a1", "a2", "b1"} {
				require.NoError(t, bk.Put([]byte(k), []byte("x")))
			}
			n, err := deleteRange(bk, []byte("a"))
			require.NoError(t, err)
			assert.Equal(t, 2, n)
			assert.Nil(t, bk.Get([]byte("a1")))
			assert.NotNil(t, bk.Get([]byte("b1")))
			return nil
		})
	})
	t.Run("nothing to delete is zero", func(t *testing.T) {
		boltBucket(t, func(bk *bolt.Bucket) error {
			n, err := deleteRange(bk, []byte("a"))
			require.NoError(t, err)
			assert.Zero(t, n)
			return nil
		})
	})
}

func TestTx_DeleteLinksBySrc(t *testing.T) {
	t.Run("retracts every type except the listed ones", func(t *testing.T) {
		cat := linksCatalog(t)
		write(t, cat, func(tx *Tx) error {
			n, err := tx.DeleteLinksBySrc(testRoot, "b1", "supersedes")
			require.NoError(t, err)
			assert.Equal(t, 3, n, "cites and defines of b1")
			return nil
		})
		ls := scanLinks(t, cat, LinkFilter{SrcBlob: "b1"})
		require.Len(t, ls, 1)
		assert.Equal(t, "supersedes", ls[0].Typ)
		assert.Len(t, scanLinks(t, cat, LinkFilter{SrcBlob: "b2"}), 1, "another source is untouched")
	})
	t.Run("without exceptions retracts everything", func(t *testing.T) {
		cat := linksCatalog(t)
		write(t, cat, func(tx *Tx) error {
			n, err := tx.DeleteLinksBySrc(testRoot, "b1")
			require.NoError(t, err)
			assert.Equal(t, 4, n)
			return nil
		})
		assert.Empty(t, scanLinks(t, cat, LinkFilter{SrcBlob: "b1"}))
	})
	t.Run("a source without links retracts nothing", func(t *testing.T) {
		write(t, linksCatalog(t), func(tx *Tx) error {
			n, err := tx.DeleteLinksBySrc(testRoot, "none")
			require.NoError(t, err)
			assert.Zero(t, n)
			return nil
		})
	})
}

func TestTx_ScanLinks(t *testing.T) {
	cat := linksCatalog(t)
	t.Run("by type and source in ord order", func(t *testing.T) {
		ls := scanLinks(t, cat, LinkFilter{Typ: "cites", SrcBlob: "b1"})
		require.Len(t, ls, 2)
		assert.Equal(t, []string{"x", "y"}, []string{ls[0].Dst, ls[1].Dst})
	})
	t.Run("by type and destination", func(t *testing.T) {
		assert.Len(t, scanLinks(t, cat, LinkFilter{Typ: "cites", Dst: "x"}), 2)
	})
	t.Run("by source over every type", func(t *testing.T) {
		assert.Len(t, scanLinks(t, cat, LinkFilter{SrcBlob: "b1"}), 4)
	})
	t.Run("by resolution", func(t *testing.T) {
		f := false
		assert.Len(t, scanLinks(t, cat, LinkFilter{Resolved: &f}), 1)
	})
	t.Run("everything", func(t *testing.T) {
		assert.Len(t, scanLinks(t, cat, LinkFilter{}), 5)
	})
	t.Run("stops at the limit", func(t *testing.T) {
		assert.Len(t, scanLinks(t, cat, LinkFilter{Limit: 3}), 3)
	})
}

func BenchmarkTx_ScanLinks(b *testing.B) {
	c, err := Open(b.TempDir(), 0)
	require.NoError(b, err)
	b.Cleanup(func() { c.Close() })
	ls := benchLinks()
	for start := 0; start < 1000; start += 10 {
		require.NoError(b, c.Tx(b.Context(), func(tx *Tx) error {
			for j := start; j < start+10; j++ {
				if err := tx.ReplaceLinks("r", "cites", fmt.Sprintf("b%08d", j), ls); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		i++
		require.NoError(b, c.View(b.Context(), func(tx *Tx) error {
			_, err := tx.ScanLinks("r", LinkFilter{Typ: "cites", SrcBlob: fmt.Sprintf("b%08d", i%1000)})
			return err
		}))
	}
}

func TestEventKey(t *testing.T) {
	t.Run("pads the seq so keys sort like numbers", func(t *testing.T) {
		assert.Less(t, string(eventKey("r", 9)), string(eventKey("r", 10)))
		assert.Equal(t, []byte("r\x0000000000000000000009"), eventKey("r", 9))
	})
}

func TestTx_lastEvent(t *testing.T) {
	c := newCatalog(t)
	write(t, c, func(tx *Tx) error {
		for _, root := range []string{"a", "b", "b", "c"} {
			if _, err := tx.AppendEvent(Event{Root: root, Op: "add"}); err != nil {
				return err
			}
		}
		return nil
	})
	for root, want := range map[string]int64{"a": 1, "b": 2, "c": 1, "none": 0, "0": 0, "z": 0} {
		t.Run("of root "+root+" is #"+fmt.Sprint(want), func(t *testing.T) {
			readTx(t, c, func(tx *Tx) {
				e, err := tx.lastEvent(root)
				require.NoError(t, err)
				assert.Equal(t, want, e.Seq)
			})
		})
	}
}

func TestTx_AppendEvent(t *testing.T) {
	t.Run("assigns seq, ts and hash", func(t *testing.T) {
		write(t, newCatalog(t), func(tx *Tx) error {
			for i := range 3 {
				e, err := tx.AppendEvent(Event{Root: testRoot, Op: "add"})
				require.NoError(t, err)
				assert.Equal(t, int64(i+1), e.Seq)
				assert.NotZero(t, e.TS)
				assert.Equal(t, computeHash(e), e.Hash)
			}
			return nil
		})
	})
	t.Run("keeps an explicit timestamp", func(t *testing.T) {
		write(t, newCatalog(t), func(tx *Tx) error {
			e, err := tx.AppendEvent(Event{Root: testRoot, Op: "add", TS: 42})
			require.NoError(t, err)
			assert.Equal(t, int64(42), e.TS)
			return nil
		})
	})
	t.Run("chains each event to the one before", func(t *testing.T) {
		read(t, journalCatalog(t), func(tx *Tx) error {
			all, err := tx.Events(testRoot, EventFilter{})
			require.NoError(t, err)
			require.Len(t, all, 6)
			assert.Equal(t, "", all[0].PrevHash)
			assert.Equal(t, all[0].Hash, all[1].PrevHash)
			assert.NoError(t, verifyChain(all))
			return nil
		})
	})
	t.Run("each root has its own sequence", func(t *testing.T) {
		write(t, newCatalog(t), func(tx *Tx) error {
			_, err := tx.AppendEvent(Event{Root: "r1", Op: "add", Path: "f"})
			require.NoError(t, err)
			e2, err := tx.AppendEvent(Event{Root: "r2", Op: "add", Path: "f"})
			require.NoError(t, err)
			assert.Equal(t, int64(1), e2.Seq)
			return nil
		})
	})
	t.Run("a forged stored event is detected", func(t *testing.T) {
		cat := newCatalog(t)
		fillEvents(t, cat)
		tamper(t, cat, testRoot, 2)
		_, err := Verify(t.Context(), cat, testRoot)
		require.ErrorIs(t, err, errChain)
		assert.Contains(t, err.Error(), "#2")
	})
	t.Run("a removed event is detected", func(t *testing.T) {
		cat := newCatalog(t)
		fillEvents(t, cat)
		remove(t, cat, testRoot, 2)
		_, err := Verify(t.Context(), cat, testRoot)
		assert.ErrorIs(t, err, errChain)
	})
	t.Run("a journal that no longer starts at #1 is detected", func(t *testing.T) {
		cat := newCatalog(t)
		fillEvents(t, cat)
		remove(t, cat, testRoot, 1)
		_, err := Verify(t.Context(), cat, testRoot)
		assert.ErrorIs(t, err, errChain)
	})
}

func BenchmarkTx_AppendEvent(b *testing.B) {
	c, err := Open(b.TempDir(), 0)
	require.NoError(b, err)
	b.Cleanup(func() { c.Close() })
	b.ReportAllocs()
	for b.Loop() {
		require.NoError(b, c.Tx(b.Context(), func(tx *Tx) error {
			_, err := tx.AppendEvent(Event{Root: "r", Op: "update", Path: "x", Blob: "b"})
			return err
		}))
	}
}

func TestTx_Events(t *testing.T) {
	cat := journalCatalog(t)
	events := func(t *testing.T, f EventFilter) []Event {
		var out []Event
		read(t, cat, func(tx *Tx) error {
			var err error
			out, err = tx.Events(testRoot, f)
			return err
		})
		return out
	}
	t.Run("returns the whole journal in seq order", func(t *testing.T) {
		all := events(t, EventFilter{})
		require.Len(t, all, 6)
		for i, e := range all {
			assert.Equal(t, int64(i+1), e.Seq)
		}
		n, err := Verify(t.Context(), cat, testRoot)
		require.NoError(t, err)
		assert.Equal(t, 6, n)
	})
	t.Run("starts at FromSeq", func(t *testing.T) {
		from := events(t, EventFilter{FromSeq: 4})
		require.Len(t, from, 3)
		assert.Equal(t, int64(4), from[0].Seq)
	})
	t.Run("stops at the limit", func(t *testing.T) {
		assert.Len(t, events(t, EventFilter{Limit: 2}), 2)
	})
	t.Run("the log of a folder", func(t *testing.T) {
		assert.Len(t, events(t, EventFilter{PathPrefix: "d1/"}), 2)
	})
	t.Run("the log of a folder includes moves into it", func(t *testing.T) {
		assert.Len(t, events(t, EventFilter{PathPrefix: "z/"}), 1)
	})
	t.Run("filters by op", func(t *testing.T) {
		assert.Len(t, events(t, EventFilter{Op: "move"}), 1)
	})
	t.Run("another root has none", func(t *testing.T) {
		read(t, cat, func(tx *Tx) error {
			evs, err := tx.Events("r2", EventFilter{})
			require.NoError(t, err)
			assert.Empty(t, evs)
			return nil
		})
	})
}

func TestTx_rowBucket(t *testing.T) {
	c := newCatalog(t)
	t.Run("returns the bucket of a table", func(t *testing.T) {
		readTx(t, c, func(tx *Tx) {
			bk, err := tx.rowBucket(TableEntity, false)
			require.NoError(t, err)
			assert.NotNil(t, bk)
		})
	})
	t.Run("an unknown table is an error", func(t *testing.T) {
		readTx(t, c, func(tx *Tx) {
			_, err := tx.rowBucket(Table("nope"), false)
			assert.Error(t, err)
		})
	})
	t.Run("a view refuses to write", func(t *testing.T) {
		readTx(t, c, func(tx *Tx) {
			_, err := tx.rowBucket(TableEntity, true)
			assert.ErrorIs(t, err, errReadOnly)
		})
	})
}

func TestTx_GetRow(t *testing.T) {
	cat := newCatalog(t)
	write(t, cat, func(tx *Tx) error {
		for _, tb := range tables {
			require.NoError(t, tx.PutRow(testRoot, tb, "k1", []byte("v1")))
		}
		return nil
	})
	t.Run("reads the row of every table", func(t *testing.T) {
		read(t, cat, func(tx *Tx) error {
			for _, tb := range tables {
				v, err := tx.GetRow(testRoot, tb, "k1")
				require.NoError(t, err, tb)
				assert.Equal(t, "v1", string(v), tb)
			}
			return nil
		})
	})
	t.Run("a missing key is not found", func(t *testing.T) {
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetRow(testRoot, TableEntity, "nope")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
	t.Run("rows belong to a root", func(t *testing.T) {
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetRow("other", TableEntity, "k1")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
	t.Run("an unknown table is an error", func(t *testing.T) {
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetRow(testRoot, Table("nope"), "k")
			assert.Error(t, err)
			assert.NotErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
}

func TestTx_PutRow(t *testing.T) {
	get := func(t *testing.T, cat *Catalog, tb Table, k string) []byte {
		var v []byte
		read(t, cat, func(tx *Tx) error {
			var err error
			v, err = tx.GetRow(testRoot, tb, k)
			return err
		})
		return v
	}
	t.Run("replaces a present row", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			require.NoError(t, tx.PutRow(testRoot, TableAtom, "k1", []byte("v1")))
			return tx.PutRow(testRoot, TableAtom, "k1", []byte("v1b"))
		})
		assert.Equal(t, "v1b", string(get(t, cat, TableAtom, "k1")))
	})
	t.Run("keeps binary values", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error { return tx.PutRow(testRoot, TableVec, "k2", []byte{0, 1, 2, 255}) })
		assert.Equal(t, []byte{0, 1, 2, 255}, get(t, cat, TableVec, "k2"))
	})
	t.Run("an empty value is a row", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error { return tx.PutRow(testRoot, TableMeta, "empty", nil) })
		assert.Empty(t, get(t, cat, TableMeta, "empty"))
	})
	t.Run("tables are separate", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			require.NoError(t, tx.PutRow(testRoot, TableEntity, "x", []byte("ent")))
			return tx.PutRow(testRoot, TableAlias, "x", []byte("alias"))
		})
		assert.Equal(t, "ent", string(get(t, cat, TableEntity, "x")))
		assert.Equal(t, "alias", string(get(t, cat, TableAlias, "x")))
	})
	t.Run("an unknown table is an error", func(t *testing.T) {
		assert.Error(t, newCatalog(t).Tx(t.Context(), func(tx *Tx) error { return tx.PutRow(testRoot, Table("nope"), "k", nil) }))
	})
}

func TestTx_DeleteRow(t *testing.T) {
	t.Run("removes the row, a missing key is no error", func(t *testing.T) {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			require.NoError(t, tx.PutRow(testRoot, TableMeta, "k1", []byte("v")))
			require.NoError(t, tx.DeleteRow(testRoot, TableMeta, "k1"))
			return tx.DeleteRow(testRoot, TableMeta, "k1")
		})
		read(t, cat, func(tx *Tx) error {
			_, err := tx.GetRow(testRoot, TableMeta, "k1")
			assert.ErrorIs(t, err, ErrNotFound)
			return nil
		})
	})
	t.Run("an unknown table is an error", func(t *testing.T) {
		assert.Error(t, newCatalog(t).Tx(t.Context(), func(tx *Tx) error { return tx.DeleteRow(testRoot, Table("nope"), "k") }))
	})
}

func TestTx_ScanRows(t *testing.T) {
	cat := rowsCatalog(t)
	t.Run("returns the rows of the root in bytewise key order", func(t *testing.T) {
		assert.Equal(t, rowKeys, scanKeys(t, cat, testRoot, TableEntity, RowFilter{}), "UTF-8 sorts after ASCII")
	})
	t.Run("returns the values", func(t *testing.T) {
		read(t, cat, func(tx *Tx) error {
			rs, err := tx.ScanRows(testRoot, TableEntity, RowFilter{Prefix: "a:"})
			require.NoError(t, err)
			require.Len(t, rs, 2)
			assert.Equal(t, Row{Key: "a:1", Val: []byte("a:1")}, rs[0])
			return nil
		})
	})
	t.Run("keeps only the prefix", func(t *testing.T) {
		assert.Equal(t, []string{"norm:bgb/§ 1", "norm:bgb/§ 10", "norm:bgb/§ 2"},
			scanKeys(t, cat, testRoot, TableEntity, RowFilter{Prefix: "norm:bgb/"}), "bytewise: 1 < 10 < 2")
	})
	t.Run("pages with After and Limit", func(t *testing.T) {
		var got []string
		after := ""
		for {
			page := scanKeys(t, cat, testRoot, TableEntity, RowFilter{After: after, Limit: 3})
			if len(page) == 0 {
				break
			}
			assert.LessOrEqual(t, len(page), 3)
			got = append(got, page...)
			after = page[len(page)-1]
		}
		assert.Equal(t, rowKeys, got)
	})
	t.Run("prefix and After together", func(t *testing.T) {
		assert.Equal(t, []string{"a:2", "ab"}, scanKeys(t, cat, testRoot, TableEntity, RowFilter{Prefix: "a", After: "a:1"}))
	})
	t.Run("After before the prefix starts at the prefix", func(t *testing.T) {
		assert.Equal(t, []string{"b:1"}, scanKeys(t, cat, testRoot, TableEntity, RowFilter{Prefix: "b", After: "a"}))
	})
	t.Run("another root sees only its own", func(t *testing.T) {
		assert.Equal(t, []string{"a:9"}, scanKeys(t, cat, "r2", TableEntity, RowFilter{}))
	})
	t.Run("an unknown table is an error", func(t *testing.T) {
		assert.Error(t, cat.View(t.Context(), func(tx *Tx) error {
			_, err := tx.ScanRows(testRoot, Table("nope"), RowFilter{})
			return err
		}))
	})
}

func FuzzTx_ScanRows(f *testing.F) {
	c, err := Open(f.TempDir(), 0)
	require.NoError(f, err)
	f.Cleanup(func() { c.Close() })
	require.NoError(f, c.Tx(f.Context(), func(tx *Tx) error {
		for _, k := range rowKeys {
			if err := tx.PutRow("r", TableEntity, k, []byte(k)); err != nil {
				return err
			}
		}
		return tx.PutRow("r2", TableEntity, "a:9", nil)
	}))
	f.Add("", "", 0)
	f.Add("a:", "a:1", 1)
	f.Add("norm:bgb/", "", 2)
	f.Add("\x00", "\xff", -1)
	f.Fuzz(func(t *testing.T, prefix, after string, limit int) {
		require.NoError(t, c.View(t.Context(), func(tx *Tx) error {
			rs, err := tx.ScanRows("r", TableEntity, RowFilter{Prefix: prefix, After: after, Limit: limit})
			require.NoError(t, err)
			assert.LessOrEqual(t, len(rs), len(rowKeys), "only rows of the root")
			if limit > 0 {
				assert.LessOrEqual(t, len(rs), limit)
			}
			for _, r := range rs {
				assert.True(t, strings.HasPrefix(r.Key, prefix), r.Key)
				if after != "" {
					assert.Greater(t, r.Key, after)
				}
			}
			return nil
		}))
	})
}

func TestTx_DeleteRows(t *testing.T) {
	filled := func(t *testing.T) *Catalog {
		cat := newCatalog(t)
		write(t, cat, func(tx *Tx) error {
			for _, k := range []string{"p:1", "p:2", "q:1"} {
				require.NoError(t, tx.PutRow(testRoot, TableAtom, k, []byte("x")))
			}
			return tx.PutRow("r2", TableAtom, "p:1", []byte("x"))
		})
		return cat
	}
	deleteRows := func(t *testing.T, cat *Catalog, prefix string) int {
		var n int
		write(t, cat, func(tx *Tx) error {
			var err error
			n, err = tx.DeleteRows(testRoot, TableAtom, prefix)
			return err
		})
		return n
	}
	t.Run("removes the keys with the prefix and counts them", func(t *testing.T) {
		cat := filled(t)
		assert.Equal(t, 2, deleteRows(t, cat, "p:"))
		assert.Equal(t, []string{"q:1"}, scanKeys(t, cat, testRoot, TableAtom, RowFilter{}))
	})
	t.Run("nothing left to delete is zero", func(t *testing.T) {
		cat := filled(t)
		deleteRows(t, cat, "p:")
		assert.Equal(t, 0, deleteRows(t, cat, "p:"))
	})
	t.Run("another root is untouched", func(t *testing.T) {
		cat := filled(t)
		deleteRows(t, cat, "p:")
		assert.Equal(t, []string{"p:1"}, scanKeys(t, cat, "r2", TableAtom, RowFilter{}))
	})
	t.Run("the empty prefix clears the table of the root", func(t *testing.T) {
		cat := filled(t)
		assert.Equal(t, 3, deleteRows(t, cat, ""))
		assert.Empty(t, scanKeys(t, cat, testRoot, TableAtom, RowFilter{}))
	})
	t.Run("an unknown table is an error", func(t *testing.T) {
		assert.Error(t, newCatalog(t).Tx(t.Context(), func(tx *Tx) error {
			_, err := tx.DeleteRows(testRoot, Table("nope"), "")
			return err
		}))
	})
}

// benchPath is the path of entry i of benchCorpus.
func benchPath(i int) string {
	i %= 8663
	return fmt.Sprintf("d%04d/f%05d.md", i%2027, i)
}

// benchCorpus fills c with a corpus of the size the catalog was measured at:
// 8663 entries with their blobs and 10000 events, written in transactions of
// 1000 puts.
func benchCorpus(b *testing.B, c *Catalog) {
	b.Helper()
	for start := 0; start < 8663; start += 1000 {
		require.NoError(b, c.Tx(b.Context(), func(tx *Tx) error {
			for i := start; i < start+1000 && i < 8663; i++ {
				h := fmt.Sprintf("%064x", i)
				if err := tx.PutEntry(Entry{Root: "r", Path: benchPath(i), Kind: KindFile, Blob: h, Size: 4000}); err != nil {
					return err
				}
				if err := tx.PutBlob(BlobRow{Root: "r", Hash: h, Size: 4000, Refs: 1}); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	for range 10 {
		require.NoError(b, c.Tx(b.Context(), func(tx *Tx) error {
			for range 1000 {
				if _, err := tx.AppendEvent(Event{Root: "r", Op: "add", Path: "x", Blob: "b"}); err != nil {
					return err
				}
			}
			return nil
		}))
	}
}

// benchCatalog returns a catalog holding benchCorpus.
func benchCatalog(b *testing.B) *Catalog {
	b.Helper()
	c, err := Open(b.TempDir(), 0)
	require.NoError(b, err)
	b.Cleanup(func() { c.Close() })
	benchCorpus(b, c)
	return c
}

// benchLinks are the 100 links of one source in the measured link import.
func benchLinks() []Link {
	ls := make([]Link, 100)
	for k := range ls {
		ls[k] = Link{Dst: fmt.Sprintf("s%d", k), DstKind: "section", Qualifier: "§ 1", Resolved: true,
			Attrs: map[string]string{"kind": "paragraph", "level": "5"}}
	}
	return ls
}
