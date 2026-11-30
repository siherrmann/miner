package blob

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
)

// newStore is a store/local store of a fresh temporary folder, closed when
// the test ends.
func newStore(t testing.TB) store.Store {
	t.Helper()
	return folderStore(t, t.TempDir())
}

// folderStore is the store/local store of the folder dir, closed when the
// test ends.
func folderStore(t testing.TB, dir string) store.Store {
	t.Helper()
	st, err := local.New(dir)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	return st
}

// first is the blob store of a newBlobs result.
func first(s *Store, _ store.Store) *Store { return s }

// newBlobs is a blob store on a fresh store/local store, and that store.
func newBlobs(t *testing.T) (*Store, store.Store) {
	st := newStore(t)
	return New(st, ".miner/knowledge/blobs"), st
}

func TestNew(t *testing.T) {
	t.Run("keeps the folder", func(t *testing.T) {
		assert.Equal(t, "k/blobs", New(nil, "k/blobs").dir)
	})
}

func TestStore_key(t *testing.T) {
	t.Run("is the shard path below the folder", func(t *testing.T) {
		h := Sum([]byte("x"))
		assert.Equal(t, "k/blobs/"+h[:2]+"/"+h, New(nil, "k/blobs").key(h))
	})
}

func TestStore_Put(t *testing.T) {
	t.Run("returns the hash of the bytes", func(t *testing.T) {
		h, err := first(newBlobs(t)).Put(t.Context(), []byte("hello"))
		require.NoError(t, err)
		assert.Equal(t, Sum([]byte("hello")), h)
	})

	t.Run("storing present bytes again is a no-op", func(t *testing.T) {
		s, _ := newBlobs(t)
		h1, err := s.Put(t.Context(), []byte("same"))
		require.NoError(t, err)
		h2, err := s.Put(t.Context(), []byte("same"))
		require.NoError(t, err)
		assert.Equal(t, h1, h2)
		l, err := s.List(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []string{h1}, l)
	})

	t.Run("empty content is a blob", func(t *testing.T) {
		s, _ := newBlobs(t)
		h, err := s.Put(t.Context(), nil)
		require.NoError(t, err)
		got, err := s.Get(t.Context(), h)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("large content round trips", func(t *testing.T) {
		s, _ := newBlobs(t)
		data := make([]byte, 3<<20)
		for i := range data {
			data[i] = byte(i * 7)
		}
		h, err := s.Put(t.Context(), data)
		require.NoError(t, err)
		got, err := s.Get(t.Context(), h)
		require.NoError(t, err)
		assert.Equal(t, data, got)
	})
}

func TestStore_Get(t *testing.T) {
	t.Run("returns the stored bytes", func(t *testing.T) {
		s, _ := newBlobs(t)
		h, err := s.Put(t.Context(), []byte("hello"))
		require.NoError(t, err)
		got, err := s.Get(t.Context(), h)
		require.NoError(t, err)
		assert.Equal(t, "hello", string(got))
	})

	t.Run("an unknown hash is not found", func(t *testing.T) {
		_, err := first(newBlobs(t)).Get(t.Context(), Sum([]byte("nothing")))
		assert.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("a path is a malformed hash", func(t *testing.T) {
		_, err := first(newBlobs(t)).Get(t.Context(), "../../etc/passwd")
		assert.ErrorIs(t, err, ErrBadHash)
	})

	t.Run("corruption is detected on read", func(t *testing.T) {
		s, st := newBlobs(t)
		h, err := s.Put(t.Context(), []byte("precious"))
		require.NoError(t, err)
		corrupt(t, s, st, h, []byte("forged!!"))
		_, err = s.Get(t.Context(), h)
		assert.ErrorIs(t, err, ErrCorrupt)
	})
}

func FuzzStore_Get(f *testing.F) {
	st := folderStore(f, f.TempDir())
	s := New(st, "blobs")
	h, err := s.Put(f.Context(), []byte("x"))
	require.NoError(f, err)
	for _, k := range []string{h, "", "../x", strings.Repeat("a", 64)} {
		f.Add(k)
	}
	f.Fuzz(func(t *testing.T, hash string) {
		data, err := s.Get(t.Context(), hash)
		if err == nil {
			assert.Equal(t, hash, Sum(data))
		}
	})
}

func TestStore_Has(t *testing.T) {
	t.Run("reports a stored hash", func(t *testing.T) {
		s, _ := newBlobs(t)
		h, err := s.Put(t.Context(), []byte("hello"))
		require.NoError(t, err)
		ok, err := s.Has(t.Context(), h)
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("reports a missing hash as absent", func(t *testing.T) {
		ok, err := first(newBlobs(t)).Has(t.Context(), Sum([]byte("other")))
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("a malformed hash is an error", func(t *testing.T) {
		_, err := first(newBlobs(t)).Has(t.Context(), "XYZ")
		assert.ErrorIs(t, err, ErrBadHash)
	})
}

func TestStore_Delete(t *testing.T) {
	t.Run("removes only the given blob", func(t *testing.T) {
		s, _ := newBlobs(t)
		var hs []string
		for _, d := range []string{"a", "b", "c"} {
			h, err := s.Put(t.Context(), []byte(d))
			require.NoError(t, err)
			hs = append(hs, h)
		}
		require.NoError(t, s.Delete(t.Context(), hs[1]))
		l, err := s.List(t.Context())
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{hs[0], hs[2]}, l)
		_, err = s.Get(t.Context(), hs[1])
		assert.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("an unknown hash is not found", func(t *testing.T) {
		assert.ErrorIs(t, first(newBlobs(t)).Delete(t.Context(), Sum([]byte("nothing"))), ErrNotFound)
	})

	t.Run("a malformed hash is an error", func(t *testing.T) {
		assert.ErrorIs(t, first(newBlobs(t)).Delete(t.Context(), "../x"), ErrBadHash)
	})
}

func TestStore_List(t *testing.T) {
	t.Run("returns every hash sorted", func(t *testing.T) {
		s, _ := newBlobs(t)
		var want []string
		for _, d := range []string{"a", "b", "c"} {
			h, err := s.Put(t.Context(), []byte(d))
			require.NoError(t, err)
			want = append(want, h)
		}
		l, err := s.List(t.Context())
		require.NoError(t, err)
		assert.ElementsMatch(t, want, l)
		assert.IsIncreasing(t, l)
	})

	t.Run("an empty store lists nothing", func(t *testing.T) {
		l, err := first(newBlobs(t)).List(t.Context())
		require.NoError(t, err)
		assert.Empty(t, l)
	})
	t.Run("files that are not a blob at its place are not listed", func(t *testing.T) {
		st := newStore(t)
		s := New(st, "blobs")
		h, err := s.Put(t.Context(), []byte("x"))
		require.NoError(t, err)
		require.NoError(t, st.Write(t.Context(), "blobs/zz/"+h, []byte("x")))
		require.NoError(t, st.Write(t.Context(), "blobs/notes.txt", []byte("x")))
		l, err := s.List(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []string{h}, l)
	})
}

// corrupt overwrites the stored bytes of hash behind the blob store's back.
func corrupt(t *testing.T, s *Store, st store.Store, hash string, data []byte) {
	t.Helper()
	require.NoError(t, st.Write(t.Context(), s.key(hash), data))
}

func TestSum(t *testing.T) {
	t.Run("is the hex sha256 of empty input", func(t *testing.T) {
		assert.Equal(t, "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", Sum(nil))
	})
	t.Run("is the hex sha256 of the bytes", func(t *testing.T) {
		assert.Equal(t, "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824", Sum([]byte("hello")))
	})
}

func TestValidHash(t *testing.T) {
	t.Run("accepts a sum", func(t *testing.T) { assert.True(t, ValidHash(Sum([]byte("x")))) })
	t.Run("rejects empty", func(t *testing.T) { assert.False(t, ValidHash("")) })
	t.Run("upper case is not canonical", func(t *testing.T) { assert.False(t, ValidHash(strings.Repeat("A", 64))) })
	t.Run("rejects a short hash", func(t *testing.T) { assert.False(t, ValidHash(strings.Repeat("a", 63))) })
	t.Run("rejects non hex digits", func(t *testing.T) { assert.False(t, ValidHash(strings.Repeat("g", 64))) })
}

func FuzzValidHash(f *testing.F) {
	for _, s := range []string{"", Sum(nil), strings.Repeat("A", 64), strings.Repeat("g", 64), "../x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if ValidHash(s) {
			assert.Len(t, s, 64)
			assert.NotContains(t, s, "/")
		}
	})
}

func TestCheckHash(t *testing.T) {
	t.Run("accepts a sum", func(t *testing.T) { assert.NoError(t, checkHash(Sum(nil))) })
	t.Run("rejects anything else", func(t *testing.T) { assert.ErrorIs(t, checkHash("x"), ErrBadHash) })
}

func TestRelKey(t *testing.T) {
	t.Run("shards by the first two digits", func(t *testing.T) {
		h := Sum([]byte("x"))
		assert.Equal(t, h[:2]+"/"+h, relKey(h))
	})
}

func TestHashFromKey(t *testing.T) {
	h := Sum([]byte("x"))
	t.Run("extracts the hash of a sharded key", func(t *testing.T) {
		assert.Equal(t, h, hashFromKey("root/blobs/"+h[:2]+"/"+h))
	})
	t.Run("shard must match the hash", func(t *testing.T) {
		assert.Equal(t, "", hashFromKey("root/blobs/zz/"+h))
	})
	t.Run("a key without a hash yields nothing", func(t *testing.T) {
		assert.Equal(t, "", hashFromKey("root/blobs/notahash"))
	})
}

func FuzzHashFromKey(f *testing.F) {
	h := Sum([]byte("x"))
	for _, k := range []string{"", "/", "root/blobs/" + h[:2] + "/" + h, "root/blobs/zz/" + h, h, "a/" + h} {
		f.Add(k)
	}
	f.Fuzz(func(t *testing.T, key string) {
		if got := hashFromKey(key); got != "" {
			assert.True(t, ValidHash(got))
			assert.True(t, strings.HasSuffix(key, got))
		}
	})
}
