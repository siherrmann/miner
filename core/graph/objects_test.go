package graph

import (
	"testing"

	"github.com/siherrmann/miner/core/blob"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadSegment(t *testing.T) {
	ws, _ := newWS(t)
	data, err := encodeSegment([]node{{"a", 2, 1}, {"b", 3, 1}}, []edge{{0, 1, 2, 1}})
	require.NoError(t, err)
	h, err := ws.Blobs.Put(ctx, data)
	require.NoError(t, err)

	t.Run("reads the segment object", func(t *testing.T) {
		s, err := loadSegment(ctx, ws, h)
		require.NoError(t, err)
		defer s.close()
		assert.Equal(t, 2, s.N())
		assert.Equal(t, 1, int(s.m/2))
	})
	t.Run("a missing object is an error", func(t *testing.T) {
		_, err := loadSegment(ctx, ws, blob.Sum([]byte("nothing")))
		assert.ErrorIs(t, err, blob.ErrNotFound)
	})
	t.Run("an object that is no segment is an error", func(t *testing.T) {
		other, err := ws.Blobs.Put(ctx, []byte("no segment"))
		require.NoError(t, err)
		_, err = loadSegment(ctx, ws, other)
		assert.ErrorContains(t, err, "not a co-occurrence segment")
	})
}

func TestLoadPartition(t *testing.T) {
	ws, _ := newWS(t)
	h, err := ws.Blobs.Put(ctx, encodePartition(&Partition{SegSeq: 4, Fine: []uint32{1, 0}, Coarse: []uint32{1, 0}, Parent: map[uint32]uint32{1: 1}}))
	require.NoError(t, err)

	t.Run("reads the partition object", func(t *testing.T) {
		p, err := loadPartition(ctx, ws, h)
		require.NoError(t, err)
		assert.Equal(t, uint64(4), p.SegSeq)
		assert.Equal(t, []uint32{1, 0}, p.Fine)
	})
	t.Run("a missing object is an error", func(t *testing.T) {
		_, err := loadPartition(ctx, ws, blob.Sum([]byte("nothing")))
		assert.ErrorIs(t, err, blob.ErrNotFound)
	})
	t.Run("an object that is no partition is an error", func(t *testing.T) {
		other, err := ws.Blobs.Put(ctx, []byte("no partition"))
		require.NoError(t, err)
		_, err = loadPartition(ctx, ws, other)
		assert.ErrorContains(t, err, "not a partition")
	})
}

func TestDropObject(t *testing.T) {
	ws, _ := newWS(t)
	t.Run("removes the object", func(t *testing.T) {
		h, err := ws.Blobs.Put(ctx, []byte("an old segment"))
		require.NoError(t, err)
		dropObject(ctx, ws, h)
		ok, err := ws.Blobs.Has(ctx, h)
		require.NoError(t, err)
		assert.False(t, ok)
	})
	t.Run("an absent object and an empty hash are fine", func(t *testing.T) {
		assert.NotPanics(t, func() {
			dropObject(ctx, ws, blob.Sum([]byte("never stored")))
			dropObject(ctx, ws, "")
		})
	})
}
