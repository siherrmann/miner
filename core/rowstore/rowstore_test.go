package rowstore

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// rowsOf returns n rows of width d counting up from base.
func rowsOf(n, d int, base float32) []float32 {
	r := make([]float32, n*d)
	for i := range r {
		r[i] = base + float32(i)
	}
	return r
}

// openFilled opens a store holding the keys a (2 rows) and b (3 rows) of width 3.
func openFilled(t *testing.T, root string) *Store {
	t.Helper()
	s, err := Open(root, "model|14")
	require.NoError(t, err)
	require.NoError(t, s.Put("a", []int32{1, 2}, rowsOf(2, 3, 0)))
	require.NoError(t, s.Put("b", []int32{7, 8, 9}, rowsOf(3, 3, 100)))
	return s
}

func TestName(t *testing.T) {
	t.Run("is sixteen hex digits of the signature", func(t *testing.T) {
		assert.Regexp(t, `^[0-9a-f]{16}$`, Name("model|14"))
		assert.NotEqual(t, Name("x"), Name("y"))
	})
}

func TestFiles(t *testing.T) {
	t.Run("are the data and then the meta file below the store's directory", func(t *testing.T) {
		assert.Equal(t, []string{Name("s") + "/" + dataFile, Name("s") + "/" + metaFile}, Files("s"))
	})
}

func TestDir(t *testing.T) {
	t.Run("is stable per signature and differs between signatures", func(t *testing.T) {
		assert.Equal(t, Dir("r", "x"), Dir("r", "x"))
		assert.NotEqual(t, Dir("r", "x"), Dir("r", "y"))
	})
	t.Run("is the name below the root", func(t *testing.T) {
		assert.Equal(t, filepath.Join("r", Name("x")), Dir("r", "x"))
	})
}

func TestOpen(t *testing.T) {
	t.Run("an empty signature is refused", func(t *testing.T) {
		_, err := Open(t.TempDir(), "")
		assert.Error(t, err)
	})
	t.Run("reopening keeps the rows", func(t *testing.T) {
		root := t.TempDir()
		s := openFilled(t, root)
		require.NoError(t, s.Close())
		s2, err := Open(root, "model|14")
		require.NoError(t, err)
		defer s2.Close()
		assert.Equal(t, 2, len(s2.idx))
		assert.Equal(t, 3, s2.m.D)
	})
	t.Run("a directory of another signature is refused", func(t *testing.T) {
		root := t.TempDir()
		s := openFilled(t, root)
		require.NoError(t, s.Close())
		require.NoError(t, os.MkdirAll(Dir(root, "other"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(Dir(root, "other"), metaFile), []byte(`{"signature":"model|14","d":3}`), 0o644))
		_, err := Open(root, "other")
		assert.Error(t, err)
	})
	t.Run("a meta file with an impossible row width is refused", func(t *testing.T) {
		root := t.TempDir()
		for _, d := range []string{"-3", "1099511627776"} {
			require.NoError(t, os.MkdirAll(Dir(root, "w"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(Dir(root, "w"), metaFile), []byte(`{"signature":"w","d":`+d+`}`), 0o644))
			_, err := Open(root, "w")
			assert.ErrorContains(t, err, "row width", d)
		}
	})
	t.Run("a meta file that does not decode is refused", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, os.MkdirAll(Dir(root, "w"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(Dir(root, "w"), metaFile), []byte(`{`), 0o644))
		_, err := Open(root, "w")
		assert.ErrorContains(t, err, metaFile)
	})
	t.Run("a data file that links out of the store is refused", func(t *testing.T) {
		root, outside := t.TempDir(), filepath.Join(t.TempDir(), "rows.dat")
		require.NoError(t, os.WriteFile(outside, nil, 0o600))
		require.NoError(t, os.MkdirAll(Dir(root, "w"), 0o700))
		require.NoError(t, os.Symlink(outside, filepath.Join(Dir(root, "w"), dataFile)))
		_, err := Open(root, "w")
		assert.Error(t, err)
	})
}

func TestStore_open(t *testing.T) {
	t.Run("takes the row width of the meta file", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, openFilled(t, root).Close())
		s, err := Open(root, "model|14")
		require.NoError(t, err)
		defer s.Close()
		assert.Equal(t, 3, s.m.D)
	})
	t.Run("a fresh store has no width and no rows", func(t *testing.T) {
		s, err := Open(t.TempDir(), "fresh")
		require.NoError(t, err)
		defer s.Close()
		assert.Equal(t, 0, s.m.D)
		assert.Empty(t, s.idx)
	})
}

func TestStore_scan(t *testing.T) {
	t.Run("a torn last record is cut off", func(t *testing.T) {
		root := t.TempDir()
		s := openFilled(t, root)
		end := s.end
		require.NoError(t, s.Close())
		f, err := os.OpenFile(filepath.Join(Dir(root, "model|14"), dataFile), os.O_WRONLY|os.O_APPEND, 0)
		require.NoError(t, err)
		_, err = f.Write([]byte{0x52, 0x4f, 0x57, 0x31, 1, 0, 'c', 5, 0})
		require.NoError(t, err)
		require.NoError(t, f.Close())
		s2, err := Open(root, "model|14")
		require.NoError(t, err)
		defer s2.Close()
		assert.Equal(t, end, s2.end)
		assert.Equal(t, 2, len(s2.idx))
	})
	t.Run("a record without its magic is an error", func(t *testing.T) {
		root := t.TempDir()
		s := openFilled(t, root)
		require.NoError(t, s.Close())
		require.NoError(t, os.WriteFile(filepath.Join(Dir(root, "model|14"), dataFile), []byte("garbage that is no record"), 0o644))
		_, err := Open(root, "model|14")
		assert.ErrorContains(t, err, "bad record")
	})
}

func TestStore_Missing(t *testing.T) {
	t.Run("returns new keys once in their first order", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		assert.Equal(t, []string{"z", "c"}, s.Missing([]string{"a", "z", "b", "c", "z"}))
	})
}

func TestStore_Put(t *testing.T) {
	t.Run("rows of another width are refused", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		assert.Error(t, s.Put("c", []int32{1}, rowsOf(1, 4, 0)))
	})
	t.Run("floats that are no whole rows are refused", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		assert.Error(t, s.Put("c", []int32{1, 2}, rowsOf(1, 3, 0)))
	})
	t.Run("no rows or no tokens are refused", func(t *testing.T) {
		s, err := Open(t.TempDir(), "fresh")
		require.NoError(t, err)
		defer s.Close()
		assert.Error(t, s.Put("c", []int32{1}, nil), "a zero width would fix the width of the store to nothing")
		assert.Error(t, s.Put("c", nil, nil))
		assert.Equal(t, 0, s.m.D)
	})
	t.Run("an empty key is refused", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		assert.Error(t, s.Put("", []int32{1}, rowsOf(1, 3, 0)))
	})
	t.Run("an existing key is left unchanged", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		end := s.end
		require.NoError(t, s.Put("a", []int32{1, 2}, rowsOf(2, 3, 50)))
		assert.Equal(t, end, s.end)
	})
}

func TestRowCount(t *testing.T) {
	for _, n := range []int{0, 3, math.MaxUint32} {
		t.Run("converts "+strconv.Itoa(n), func(t *testing.T) {
			got, err := rowCount(n)
			require.NoError(t, err)
			assert.Equal(t, uint64(n), uint64(got))
		})
	}
	for _, n := range []int{-1, math.MaxUint32 + 1} {
		t.Run("refuses "+strconv.Itoa(n)+" instead of wrapping", func(t *testing.T) {
			_, err := rowCount(n)
			assert.Error(t, err)
		})
	}
}

func TestStore_Close(t *testing.T) {
	t.Run("closing twice is no error", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		require.NoError(t, s.Close())
		assert.NoError(t, s.Close())
	})
}

// f32Of decodes little endian float32 rows.
func f32Of(b []byte) []float32 {
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

func TestStore_View(t *testing.T) {
	t.Run("returns the rows in key order", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		v, err := s.View([]string{"b", "a", "b"})
		require.NoError(t, err)
		defer v.Close()
		assert.Equal(t, 3, v.D)
		assert.Equal(t, 8, v.N)
		assert.Equal(t, []int{0, 3, 5, 8}, v.Offs)
		assert.Equal(t, []int32{7, 8, 9, 1, 2, 7, 8, 9}, v.Tokens)
		assert.Equal(t, rowsOf(3, 3, 100), f32Of(v.Rows[0]))
		assert.Equal(t, rowsOf(2, 3, 0), f32Of(v.Rows[1]))
	})
	t.Run("a key without rows is an error", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		_, err := s.View([]string{"a", "x"})
		assert.Error(t, err)
	})
	t.Run("no keys is an error", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		_, err := s.View(nil)
		assert.Error(t, err)
	})
	t.Run("rows put after a view need a new view", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		v, err := s.View([]string{"a"})
		require.NoError(t, err)
		require.NoError(t, s.Put("c", []int32{5}, rowsOf(1, 3, 9)))
		require.NoError(t, v.Close())
		v2, err := s.View([]string{"c"})
		require.NoError(t, err)
		defer v2.Close()
		assert.Equal(t, rowsOf(1, 3, 9), f32Of(v2.Rows[0]))
	})
}

func TestView_CopyRange(t *testing.T) {
	s := openFilled(t, t.TempDir())
	defer s.Close()
	v, err := s.View([]string{"a", "b"})
	require.NoError(t, err)
	defer v.Close()
	all := append(rowsOf(2, 3, 0), rowsOf(3, 3, 100)...)

	t.Run("a range across two keys", func(t *testing.T) {
		dst := make([]byte, 3*3*4)
		assert.Equal(t, len(dst), v.CopyRange(1, 4, dst))
		assert.Equal(t, all[3:12], f32Of(dst))
	})
	t.Run("chunks give the whole concatenation", func(t *testing.T) {
		var got []float32
		for lo := 0; lo < v.N; lo += 2 {
			dst := make([]byte, 2*3*4)
			n := v.CopyRange(lo, lo+2, dst)
			got = append(got, f32Of(dst[:n])...)
		}
		assert.Equal(t, all, got)
	})
	t.Run("out of range is clamped", func(t *testing.T) {
		dst := make([]byte, 5*3*4)
		assert.Equal(t, 3*3*4, v.CopyRange(2, 99, dst))
		assert.Zero(t, v.CopyRange(-3, 0, dst))
	})
}

func TestView_Close(t *testing.T) {
	t.Run("closing twice is no error", func(t *testing.T) {
		s := openFilled(t, t.TempDir())
		defer s.Close()
		v, err := s.View([]string{"a"})
		require.NoError(t, err)
		require.NoError(t, v.Close())
		assert.NoError(t, v.Close())
	})
}

func FuzzOpen(f *testing.F) {
	seed := filledData(f)
	f.Add(seed, 3)
	f.Add(seed[:len(seed)-5], 3)
	f.Add(seed, 0)
	f.Add([]byte("garbage"), 2)
	f.Add([]byte{0x52, 0x4f, 0x57, 0x31, 1, 0, 'c', 5, 0}, 3)
	f.Fuzz(func(t *testing.T, data []byte, d int) {
		root := t.TempDir()
		dir := Dir(root, "fz")
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, metaFile), []byte(`{"signature":"fz","d":`+strconv.Itoa(d)+`}`), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, dataFile), data, 0o644))
		s, err := Open(root, "fz")
		if err != nil {
			return
		}
		defer s.Close()
		assert.LessOrEqual(t, s.end, int64(len(data)), "the index never reaches past the file")
		keys := make([]string, 0, len(s.idx))
		for k := range s.idx {
			keys = append(keys, k)
		}
		if len(keys) == 0 || s.end == 0 {
			return
		}
		v, err := s.View(keys)
		require.NoError(t, err)
		defer v.Close()
		assert.Len(t, v.Tokens, v.N)
		assert.Equal(t, v.N*v.D*4, v.CopyRange(0, v.N, make([]byte, v.N*v.D*4)))
	})
}

// filledData is the data file of openFilled: two whole records of width 3.
func filledData(f *testing.F) []byte {
	root := f.TempDir()
	s, err := Open(root, "model|14")
	require.NoError(f, err)
	require.NoError(f, s.Put("a", []int32{1, 2}, rowsOf(2, 3, 0)))
	require.NoError(f, s.Put("b", []int32{7, 8, 9}, rowsOf(3, 3, 100)))
	require.NoError(f, s.Close())
	b, err := os.ReadFile(filepath.Join(Dir(root, "model|14"), dataFile))
	require.NoError(f, err)
	return b
}
