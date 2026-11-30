package db

import (
	"bytes"
	"encoding/gob"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/cache"
)

func TestIndexer_Create(t *testing.T) {
	// A rebuild publishes a NEW data file and never replaces the one a reader has
	// mapped, so it succeeds at once while that reader is still open -- the case that
	// made replacing a fixed-name file fail with "Access is denied" on Windows.
	t.Run("RebuildDoesNotNeedTheOldDataFileFree", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		buildGeneration(t, st, dir, "one", "two")

		reader, got := readGeneration(t, st, dir)
		defer reader.Close()
		require.Equal(t, "one,two", strings.Join(got, ","), "first generation reads %v", got)

		start := time.Now()
		buildGeneration(t, st, dir, "three", "four", "five")
		assert.LessOrEqual(t, time.Since(start), 2*time.Second, "the rebuild waited on a file it should not need")

		fresh, got := readGeneration(t, st, dir)
		defer fresh.Close()
		assert.Equal(t, "three,four,five", strings.Join(got, ","), "after the rebuild a new reader sees %v", got)
	})
	t.Run("AppendLoadDecode", func(t *testing.T) {
		st := newStore(t)
		ix := ixOf[testMeta, testRecord](t, st, t.TempDir())
		require.NoError(t, ix.Create())

		offA, err := ix.Append(testRecord{Name: "a", Value: 1})
		require.NoError(t, err)
		offB, err := ix.Append(testRecord{Name: "b", Value: 2})
		require.NoError(t, err)

		ix.Meta = testMeta{Offsets: map[string]int64{"a": offA, "b": offB}}
		require.NoError(t, ix.SaveMeta(t.Context()))

		loaded := ixOf[testMeta, testRecord](t, st, t.TempDir())
		require.NoError(t, loaded.Load(t.Context()))
		defer loaded.Close()

		recA, err := loaded.Decode(loaded.Meta.Offsets["a"])
		require.NoError(t, err)
		assert.Equal(t, testRecord{Name: "a", Value: 1}, recA)

		recB, err := loaded.Decode(loaded.Meta.Offsets["b"])
		require.NoError(t, err)
		assert.Equal(t, testRecord{Name: "b", Value: 2}, recB)
	})
}

func TestIndexer_removeStaleData(t *testing.T) {
	t.Run("stale data files are removed from the store and the cache", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		require.NoError(t, st.Write(t.Context(), "data/idx.mmap.data.abandoned", []byte("x")))
		buildGeneration(t, st, dir, "a")
		buildGeneration(t, st, dir, "b")

		var data []string
		entries, err := st.List(t.Context(), "data", false)
		require.NoError(t, err)
		for _, e := range entries {
			if strings.Contains(e.Name(), ".mmap.data") {
				data = append(data, e.Name())
			}
		}
		assert.Len(t, data, 1, "data files left after two rebuilds: %v, want exactly the current one", data)
		local, err := filepath.Glob(filepath.Join(dir, "idx.mmap.data.*[0-9a-f]"))
		require.NoError(t, err)
		assert.Len(t, local, 1, "the cache keeps only the current one too")
	})
}

func TestIndexer_Load(t *testing.T) {
	// A rebuild that never reached SaveMeta (a crash) leaves the published index
	// exactly as it was.
	t.Run("UnpublishedRebuildIsInvisible", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		buildGeneration(t, st, dir, "good")
		crashed := ixOf[genMeta, string](t, st, dir)
		require.NoError(t, crashed.Create())
		_, err := crashed.Append("never published")
		require.NoError(t, err)
		require.NoError(t, crashed.Close())
		r, got := readGeneration(t, st, dir)
		defer r.Close()
		assert.Equal(t, []string{"good"}, got)
	})
	t.Run("MissingSidecarIsNotFound", func(t *testing.T) {
		err := ixOf[genMeta, string](t, newStore(t), t.TempDir()).Load(t.Context())
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("MissingDataFileIsNotFound", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		buildGeneration(t, st, dir, "a")
		entries, err := st.List(t.Context(), "data", false)
		require.NoError(t, err)
		for _, e := range entries {
			if strings.Contains(e.Name(), ".mmap.data.") {
				require.NoError(t, st.Delete(t.Context(), e.Path))
			}
		}
		assert.ErrorIs(t, ixOf[genMeta, string](t, st, t.TempDir()).Load(t.Context()), store.ErrNotFound)
	})
	for name, dataName := range map[string]string{"no data name": "", "a path": "../../etc/passwd", "another index's file": "other.mmap.data.1"} {
		t.Run("a sidecar naming "+name+" is refused", func(t *testing.T) {
			st := newStore(t)
			var buf bytes.Buffer
			require.NoError(t, gob.NewEncoder(&buf).Encode(indexEnvelope[genMeta]{DataName: dataName}))
			require.NoError(t, st.Write(t.Context(), "data/idx.gob.index", buf.Bytes()))
			assert.ErrorContains(t, ixOf[genMeta, string](t, st, t.TempDir()).Load(t.Context()), "names no data file")
		})
	}
	t.Run("a second cache pulls what another writer published", func(t *testing.T) {
		st := newStore(t)
		reader := t.TempDir()
		buildGeneration(t, st, t.TempDir(), "one")
		r, got := readGeneration(t, st, reader)
		require.NoError(t, r.Close())
		require.Equal(t, []string{"one"}, got)
		buildGeneration(t, st, t.TempDir(), "two")
		r, got = readGeneration(t, st, reader)
		defer r.Close()
		assert.Equal(t, []string{"two"}, got)
	})
}

func TestNewIndexer(t *testing.T) {
	t.Run("StartsClosedAndEmpty", func(t *testing.T) {
		ix := ixOf[genMeta, string](t, newStore(t), t.TempDir())
		assert.Nil(t, ix.dataFile)
		assert.Nil(t, ix.mmapData)
		assert.Zero(t, ix.offset)
	})
}

func TestIndexerOf(t *testing.T) {
	t.Run("is the index of the layout's data folder", func(t *testing.T) {
		l := newLayout(t, newStore(t))
		l.Dir = "state"
		ix, err := indexerOf(l)
		require.NoError(t, err)
		assert.Equal(t, "state/index.gob.index", ix.metaKey())
	})
	t.Run("an incomplete layout is refused", func(t *testing.T) {
		_, err := indexerOf(Layout{})
		assert.Error(t, err)
	})
}

func TestIndexer_metaKey(t *testing.T) {
	t.Run("the sidecar is a file of the store folder", func(t *testing.T) {
		assert.Equal(t, "data/idx.gob.index", ixOf[genMeta, string](t, newStore(t), t.TempDir()).metaKey())
	})
}

func TestIndexer_dataPrefix(t *testing.T) {
	t.Run("starts every data file name", func(t *testing.T) {
		assert.Equal(t, "idx.mmap.data.", ixOf[genMeta, string](t, newStore(t), t.TempDir()).dataPrefix())
	})
}

func TestIndexer_newDataName(t *testing.T) {
	ix := ixOf[genMeta, string](t, newStore(t), t.TempDir())

	t.Run("UsesThePrefixBaseName", func(t *testing.T) {
		assert.True(t, strings.HasPrefix(ix.newDataName(), "idx.mmap.data."))
	})
	t.Run("IsUniquePerCall", func(t *testing.T) {
		seen := map[string]bool{}
		for i := 0; i < 20; i++ {
			time.Sleep(time.Millisecond) // names derive from the clock; let it advance (coarse on Windows)
			name := ix.newDataName()
			assert.False(t, seen[name], name)
			seen[name] = true
		}
	})
	t.Run("HasNoDirectoryPart", func(t *testing.T) {
		assert.Equal(t, ".", filepath.Dir(ix.newDataName()))
	})
}

func TestIndexer_Append(t *testing.T) {
	t.Run("ReturnsAscendingOffsetsAndDecodesBack", func(t *testing.T) {
		ix := ixOf[genMeta, string](t, newStore(t), t.TempDir())
		require.NoError(t, ix.Create())
		defer ix.Close()

		off1, err := ix.Append("first")
		require.NoError(t, err)
		off2, err := ix.Append("second")
		require.NoError(t, err)
		assert.Zero(t, off1)
		assert.Greater(t, off2, off1)

		got, err := ix.Decode(off2)
		require.NoError(t, err)
		assert.Equal(t, "second", got)
	})
	t.Run("NotOpenIsAnError", func(t *testing.T) {
		ix := ixOf[genMeta, string](t, newStore(t), t.TempDir())
		_, err := ix.Append("x")
		assert.ErrorContains(t, err, "not open for writing")
	})
	t.Run("UnencodableRecordIsAnError", func(t *testing.T) {
		ix := ixOf[genMeta, chan int](t, newStore(t), t.TempDir())
		require.NoError(t, ix.Create())
		defer ix.Close()
		_, err := ix.Append(make(chan int))
		assert.ErrorContains(t, err, "failed to encode record")
		assert.Zero(t, ix.offset, "a failed append does not advance the cursor")
	})
	t.Run("RecordsOfAnyGobTypeRoundTrip", func(t *testing.T) {
		ix := ixOf[testMeta, testRecord](t, newStore(t), t.TempDir())
		require.NoError(t, ix.Create())
		defer ix.Close()
		off, err := ix.Append(testRecord{Name: "n", Value: 7})
		require.NoError(t, err)
		got, err := ix.Decode(off)
		require.NoError(t, err)
		assert.Equal(t, testRecord{Name: "n", Value: 7}, got)
	})
}

func TestRecordLen(t *testing.T) {
	for _, n := range []int{0, 9, math.MaxUint32} {
		t.Run("converts "+strconv.Itoa(n), func(t *testing.T) {
			got, err := recordLen(n)
			require.NoError(t, err)
			assert.Equal(t, uint64(n), uint64(got))
		})
	}
	for _, n := range []int{-1, math.MaxUint32 + 1} {
		t.Run("refuses "+strconv.Itoa(n)+" instead of wrapping", func(t *testing.T) {
			_, err := recordLen(n)
			assert.ErrorIs(t, err, model.ErrInvalid)
		})
	}
}

func TestIndexer_SaveMeta(t *testing.T) {
	t.Run("CreateModePublishesAndClosesTheDataFile", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		buildGeneration(t, st, dir, "a", "b")
		_, err := st.Stat(t.Context(), "data/idx.gob.index")
		assert.NoError(t, err)

		ix, got := readGeneration(t, st, dir)
		defer ix.Close()
		assert.Equal(t, []string{"a", "b"}, got)
	})
	t.Run("RebuildSupersedesTheOldGeneration", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		buildGeneration(t, st, dir, "old")
		buildGeneration(t, st, dir, "new")
		entries, err := st.List(t.Context(), "data", false)
		require.NoError(t, err)
		assert.Len(t, entries, 2, "only the sidecar and the current generation remain")
		ix, got := readGeneration(t, st, dir)
		defer ix.Close()
		assert.Equal(t, []string{"new"}, got)
	})
	t.Run("WithoutCreateIsAnError", func(t *testing.T) {
		ix := ixOf[genMeta, string](t, newStore(t), t.TempDir())
		assert.ErrorContains(t, ix.SaveMeta(t.Context()), "nothing to publish")
	})
}

func TestIndexer_Decode(t *testing.T) {
	st, dir := newStore(t), t.TempDir()
	buildGeneration(t, st, dir, "alpha", "beta")
	ix, _ := readGeneration(t, st, dir)
	defer ix.Close()

	t.Run("ReadsThroughTheMmapSnapshot", func(t *testing.T) {
		require.NotNil(t, ix.mmapData)
		got, err := ix.Decode(ix.Meta.Offsets[1])
		require.NoError(t, err)
		assert.Equal(t, "beta", got)
	})
	t.Run("PublishedRebuildWithoutMappingReadsFromDisk", func(t *testing.T) {
		fresh := ixOf[genMeta, string](t, newStore(t), t.TempDir())
		require.NoError(t, fresh.Create())
		off, err := fresh.Append("gamma")
		require.NoError(t, err)
		require.NoError(t, fresh.SaveMeta(t.Context()))
		got, err := fresh.Decode(off)
		require.NoError(t, err)
		assert.Equal(t, "gamma", got)
	})
	t.Run("NegativeOffsetIsAnError", func(t *testing.T) {
		_, err := ix.Decode(-1)
		assert.Error(t, err)
	})
	t.Run("OffsetPastTheEndIsAnError", func(t *testing.T) {
		_, err := ix.Decode(1 << 30)
		assert.ErrorContains(t, err, "out of bounds")
	})
	t.Run("OffsetInTheMiddleOfARecordIsAnError", func(t *testing.T) {
		_, err := ix.Decode(ix.Meta.Offsets[0] + 1)
		assert.Error(t, err)
	})
}

func TestIndexer_decodeFromDisk(t *testing.T) {
	st, dir := newStore(t), t.TempDir()
	buildGeneration(t, st, dir, "alpha", "beta")
	ix, _ := readGeneration(t, st, dir)
	defer ix.Close()

	t.Run("ReadsAPositionedRecord", func(t *testing.T) {
		got, err := ix.decodeFromDisk(ix.Meta.Offsets[0])
		require.NoError(t, err)
		assert.Equal(t, "alpha", got)
	})
	t.Run("OffsetPastTheEndIsAnError", func(t *testing.T) {
		_, err := ix.decodeFromDisk(1 << 20)
		assert.ErrorContains(t, err, "out of bounds")
	})
	t.Run("MissingDataFileIsAnError", func(t *testing.T) {
		missing := ixOf[genMeta, string](t, st, t.TempDir())
		missing.dataName = "idx.mmap.data.x"
		_, err := missing.decodeFromDisk(0)
		assert.ErrorContains(t, err, "failed to open data file")
	})
	t.Run("TruncatedRecordBodyIsAnError", func(t *testing.T) {
		torn := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(torn, "idx.mmap.data.t"), []byte{50, 0, 0, 0, 1, 2, 3}, 0644))
		ix := ixOf[genMeta, string](t, st, torn)
		ix.dataName = "idx.mmap.data.t"
		_, err := ix.decodeFromDisk(0)
		assert.ErrorContains(t, err, "out of bounds")
	})
}

func TestDecodeGob(t *testing.T) {
	encode := func(v any) []byte {
		var buf bytes.Buffer
		require.NoError(t, gob.NewEncoder(&buf).Encode(v))
		return buf.Bytes()
	}
	t.Run("RoundTripsAStruct", func(t *testing.T) {
		got, err := decodeGob[testRecord](encode(testRecord{Name: "n", Value: 3}))
		require.NoError(t, err)
		assert.Equal(t, testRecord{Name: "n", Value: 3}, got)
	})
	t.Run("GarbageIsAnErrorAndAZeroValue", func(t *testing.T) {
		got, err := decodeGob[testRecord]([]byte("not gob"))
		assert.Error(t, err)
		assert.Zero(t, got)
	})
	t.Run("EmptyInputIsAnError", func(t *testing.T) {
		_, err := decodeGob[testRecord](nil)
		assert.Error(t, err)
	})
	t.Run("MismatchedTypeIsAnError", func(t *testing.T) {
		_, err := decodeGob[testRecord](encode("a string"))
		assert.Error(t, err)
	})
}

func TestIndexer_Close(t *testing.T) {
	t.Run("ReleasesTheWriteHandle", func(t *testing.T) {
		ix := ixOf[genMeta, string](t, newStore(t), t.TempDir())
		require.NoError(t, ix.Create())
		require.NoError(t, ix.Close())
		assert.Nil(t, ix.dataFile)
	})
	t.Run("ReleasesTheMmap", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		buildGeneration(t, st, dir, "a")
		ix, _ := readGeneration(t, st, dir)
		require.NotNil(t, ix.mmapData)
		require.NoError(t, ix.Close())
		assert.Nil(t, ix.mmapData)
	})
	t.Run("IsIdempotent", func(t *testing.T) {
		ix := ixOf[genMeta, string](t, newStore(t), t.TempDir())
		assert.NoError(t, ix.Close())
		assert.NoError(t, ix.Close())
	})
	t.Run("DecodeStillWorksAfterCloseViaDisk", func(t *testing.T) {
		st, dir := newStore(t), t.TempDir()
		buildGeneration(t, st, dir, "a")
		ix, _ := readGeneration(t, st, dir)
		require.NoError(t, ix.Close())
		got, err := ix.Decode(ix.Meta.Offsets[0])
		require.NoError(t, err)
		assert.Equal(t, "a", got)
	})
}

type genMeta struct{ Offsets []int64 }

// ixOf is an indexer of the files idx.* in the store folder "data" of st,
// cached in the local folder dir.
func ixOf[Meta any, Record any](t testing.TB, st store.Store, dir string) *indexer[Meta, Record] {
	t.Helper()
	c, err := cache.New(st, "data", dir)
	require.NoError(t, err)
	return newIndexer[Meta, Record](st, c, "data", "idx")
}

// buildGeneration publishes an index of records in st through the cache dir.
func buildGeneration(t testing.TB, st store.Store, dir string, records ...string) {
	t.Helper()
	ix := ixOf[genMeta, string](t, st, dir)
	require.NoError(t, ix.Create())
	for _, r := range records {
		off, err := ix.Append(r)
		require.NoError(t, err)
		ix.Meta.Offsets = append(ix.Meta.Offsets, off)
	}
	require.NoError(t, ix.SaveMeta(t.Context()))
}

// readGeneration loads the index of st through the cache dir and decodes
// every record.
func readGeneration(t *testing.T, st store.Store, dir string) (*indexer[genMeta, string], []string) {
	t.Helper()
	ix := ixOf[genMeta, string](t, st, dir)
	require.NoError(t, ix.Load(t.Context()))
	var out []string
	for _, off := range ix.Meta.Offsets {
		r, err := ix.Decode(off)
		require.NoError(t, err)
		out = append(out, r)
	}
	return ix, out
}

// A tiny record type distinct from model.Node, to prove the indexer is
// generic and not secretly coupled to the code graph's types.
type testRecord struct {
	Name  string
	Value int
}

type testMeta struct {
	Offsets map[string]int64
}

// FuzzIndexer_Load reads an arbitrary meta file and data file and decodes
// arbitrary offsets: it may be refused, never panic or allocate past the data.
func FuzzIndexer_Load(f *testing.F) {
	st, dir := newStore(f), f.TempDir()
	buildGeneration(f, st, dir, "alpha", "beta")
	ix := ixOf[genMeta, string](f, st, dir)
	require.NoError(f, ix.Load(f.Context()))
	meta, err := st.Read(f.Context(), ix.metaKey())
	require.NoError(f, err)
	local, err := ix.c.Path(ix.dataName)
	require.NoError(f, err)
	data, err := os.ReadFile(local)
	require.NoError(f, err)
	require.NoError(f, ix.Close())

	f.Add(meta, data, int64(0))
	f.Add(meta, data[:len(data)/2], int64(4))
	f.Add(meta, []byte{0xff, 0xff, 0xff, 0x7f}, int64(0))
	f.Add([]byte("not gob"), data, int64(0))
	f.Fuzz(func(t *testing.T, meta, data []byte, offset int64) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "data/idx.gob.index", meta))
		ix := ixOf[genMeta, string](t, st, t.TempDir())
		if err := ix.Load(t.Context()); err == nil {
			defer ix.Close()
			for _, off := range append(ix.Meta.Offsets, offset) {
				_, _ = ix.Decode(off)
			}
		}
		// the same data read without a mapping
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "idx.mmap.data.f"), data, 0o644))
		disk := ixOf[genMeta, string](t, st, dir)
		disk.dataName = "idx.mmap.data.f"
		_, _ = disk.decodeFromDisk(offset)
	})
}
