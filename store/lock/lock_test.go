package lock

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// owner is a well-formed owner id.
const owner = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// put writes a lock file of owner expiring at exp.
func put(t *testing.T, st store.Store, p, owner string, exp time.Time) {
	t.Helper()
	data, err := json.Marshal(record{Owner: owner, Host: "h", PID: 1, Expires: exp})
	require.NoError(t, err)
	require.NoError(t, st.Write(t.Context(), p, data))
}

// newLock is a Lock of st that has not taken anything yet.
func newLock(st store.Store, ttl time.Duration) *Lock {
	return &Lock{st: st, path: "lock", owner: strings.Repeat("B", 26), host: "h", ttl: ttl}
}

func TestRecord_live(t *testing.T) {
	now := time.Now()
	t.Run("a record before its expiry is live", func(t *testing.T) {
		assert.True(t, record{Owner: owner, Expires: now.Add(time.Second)}.live(now))
	})
	t.Run("a record past its expiry is stale", func(t *testing.T) {
		assert.False(t, record{Owner: owner, Expires: now.Add(-time.Second)}.live(now))
	})
	t.Run("a record without an owner is stale", func(t *testing.T) {
		assert.False(t, record{Expires: now.Add(time.Hour)}.live(now))
	})
}

func TestRecord_String(t *testing.T) {
	t.Run("names the process and the host", func(t *testing.T) {
		s := record{Owner: owner, Host: "box", PID: 42, Expires: time.Unix(0, 0).UTC()}.String()
		assert.Contains(t, s, "process 42 on box")
	})
	t.Run("an unreadable lock says so", func(t *testing.T) {
		assert.Equal(t, "an unreadable lock", record{}.String())
	})
}

func TestDecode(t *testing.T) {
	t.Run("reads a record", func(t *testing.T) {
		r := decode([]byte(`{"owner":"` + owner + `","host":"h","pid":3,"expires":"2030-01-01T00:00:00Z"}`))
		assert.Equal(t, owner, r.Owner)
		assert.Equal(t, 3, r.PID)
	})
	for name, data := range map[string]string{
		"not JSON":         "pid 12",
		"an unknown field": `{"owner":"` + owner + `","x":1}`,
		"a bad owner":      `{"owner":"../../etc"}`,
		"trailing data":    `{"owner":"` + owner + `"}{}`,
		"too big":          `{"owner":"` + owner + `","host":"` + strings.Repeat("h", maxRecord) + `"}`,
	} {
		t.Run(name+" is the stale zero record", func(t *testing.T) {
			assert.Equal(t, record{}, decode([]byte(data)))
		})
	}
}

func FuzzDecode(f *testing.F) {
	f.Add([]byte(`{"owner":"` + owner + `","host":"h","pid":3,"expires":"2030-01-01T00:00:00Z"}`))
	f.Add([]byte(`{"owner":"x"}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := decode(data)
		if r.Owner != "" {
			assert.Regexp(t, ownerPattern, r.Owner, "only a well-formed owner passes")
		}
		assert.LessOrEqual(t, len(r.Host), maxRecord)
	})
}

func TestRead(t *testing.T) {
	st := newStore(t)
	t.Run("reads the record of a lock file", func(t *testing.T) {
		put(t, st, "l", owner, time.Now().Add(time.Hour))
		r, err := read(t.Context(), st, "l")
		require.NoError(t, err)
		assert.Equal(t, owner, r.Owner)
	})
	t.Run("a missing file is not found", func(t *testing.T) {
		_, err := read(t.Context(), st, "nope")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

func TestAcquire(t *testing.T) {
	t.Run("takes a free lock and writes its file", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, ".miner/lock", Options{})
		require.NoError(t, err)
		r, err := read(t.Context(), st, ".miner/lock")
		require.NoError(t, err)
		assert.Equal(t, l.owner, r.Owner)
		require.NoError(t, l.Release(t.Context()))
	})
	t.Run("a held lock is busy at the end of the timeout", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, "lock", Options{})
		require.NoError(t, err)
		defer l.Release(t.Context())
		_, err = Acquire(t.Context(), st, "lock", Options{Timeout: 100 * time.Millisecond})
		assert.ErrorIs(t, err, ErrBusy)
	})
	t.Run("a waiter gets the lock once the holder releases it", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, "lock", Options{})
		require.NoError(t, err)
		got := make(chan error, 1)
		go func() {
			w, err := Acquire(t.Context(), st, "lock", Options{Timeout: 10 * time.Second})
			if err == nil {
				err = w.Release(t.Context())
			}
			got <- err
		}()
		time.Sleep(100 * time.Millisecond)
		require.NoError(t, l.Release(t.Context()))
		assert.NoError(t, <-got)
	})
	t.Run("of many at once exactly one holds the lock at a time", func(t *testing.T) {
		st := newStore(t)
		var inside, most atomic.Int32
		var wg sync.WaitGroup
		errs := make(chan error, 6)
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				l, err := Acquire(t.Context(), st, "lock", Options{Timeout: 30 * time.Second})
				if err != nil {
					errs <- err
					return
				}
				n := inside.Add(1)
				for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
				}
				time.Sleep(10 * time.Millisecond)
				inside.Add(-1)
				errs <- l.Release(t.Context())
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			assert.NoError(t, err)
		}
		assert.EqualValues(t, 1, most.Load())
	})
	t.Run("a stale lock is taken over", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, time.Now().Add(-time.Minute))
		l, err := Acquire(t.Context(), st, "lock", Options{})
		require.NoError(t, err)
		require.NoError(t, l.Release(t.Context()))
		_, err = st.Stat(t.Context(), "lock.takeover-"+owner)
		assert.ErrorIs(t, err, store.ErrNotFound, "the takeover file is gone")
	})
	t.Run("a broken lock file is taken over", func(t *testing.T) {
		st := newStore(t)
		require.NoError(t, st.Write(t.Context(), "lock", []byte("garbage")))
		l, err := Acquire(t.Context(), st, "lock", Options{})
		require.NoError(t, err)
		assert.NoError(t, l.Release(t.Context()))
	})
	t.Run("the end of the context stops the wait", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, time.Now().Add(time.Hour))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := Acquire(ctx, st, "lock", Options{Timeout: time.Hour})
		assert.ErrorIs(t, err, context.Canceled)
	})
	t.Run("a context that ends while waiting stops the wait", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, time.Now().Add(time.Hour))
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		_, err := Acquire(ctx, st, "lock", Options{Timeout: time.Hour})
		assert.ErrorIs(t, err, context.DeadlineExceeded)
	})
	t.Run("a bad path is refused", func(t *testing.T) {
		_, err := Acquire(t.Context(), newStore(t), "../lock", Options{})
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
}

func TestPause(t *testing.T) {
	t.Run("waits at least 20 ms", func(t *testing.T) {
		t0 := time.Now()
		require.NoError(t, pause(t.Context()))
		assert.GreaterOrEqual(t, time.Since(t0), 20*time.Millisecond)
	})
	t.Run("an ended context ends the wait", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		assert.ErrorIs(t, pause(ctx), context.Canceled)
	})
}

func TestLock_content(t *testing.T) {
	t.Run("holds the owner and expires one TTL from now", func(t *testing.T) {
		l := newLock(nil, time.Minute)
		r := decode(l.content())
		assert.Equal(t, l.owner, r.Owner)
		assert.WithinDuration(t, time.Now().Add(time.Minute), r.Expires, 5*time.Second)
	})
}

func TestLock_take(t *testing.T) {
	t.Run("creates a free lock", func(t *testing.T) {
		held, _, err := newLock(newStore(t), time.Minute).take(t.Context(), "lock", 0)
		require.NoError(t, err)
		assert.True(t, held)
	})
	t.Run("reports the live holder", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, time.Now().Add(time.Hour))
		held, holder, err := newLock(st, time.Minute).take(t.Context(), "lock", 0)
		require.NoError(t, err)
		assert.False(t, held)
		assert.Equal(t, owner, holder.Owner)
	})
	t.Run("past the depth a stale lock is left alone", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, time.Now().Add(-time.Hour))
		held, _, err := newLock(st, time.Minute).take(t.Context(), "lock", maxDepth)
		require.NoError(t, err)
		assert.False(t, held)
	})
}

func TestLock_clear(t *testing.T) {
	stale := record{Owner: owner, Expires: time.Now().Add(-time.Hour).Truncate(time.Second)}
	t.Run("removes the stale lock", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, stale.Expires)
		removed, err := newLock(st, time.Minute).clear(t.Context(), "lock", stale, 0)
		require.NoError(t, err)
		assert.True(t, removed)
		_, err = st.Stat(t.Context(), "lock")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("a lock that changed meanwhile stays", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", strings.Repeat("C", 26), time.Now().Add(time.Hour))
		removed, err := newLock(st, time.Minute).clear(t.Context(), "lock", stale, 0)
		require.NoError(t, err)
		assert.False(t, removed)
		_, err = st.Stat(t.Context(), "lock")
		assert.NoError(t, err)
	})
	t.Run("a lock removed meanwhile counts as removed", func(t *testing.T) {
		st := newStore(t)
		removed, err := newLock(st, time.Minute).clear(t.Context(), "lock", stale, 0)
		require.NoError(t, err)
		assert.True(t, removed)
		_, err = st.Stat(t.Context(), "lock.takeover-"+owner)
		assert.ErrorIs(t, err, store.ErrNotFound, "the takeover file is gone")
	})
	t.Run("another remover holding the takeover file wins", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, stale.Expires)
		put(t, st, "lock.takeover-"+owner, strings.Repeat("D", 26), time.Now().Add(time.Hour))
		removed, err := newLock(st, time.Minute).clear(t.Context(), "lock", stale, 0)
		require.NoError(t, err)
		assert.False(t, removed)
	})
	t.Run("a stale takeover file is taken over too", func(t *testing.T) {
		st := newStore(t)
		put(t, st, "lock", owner, stale.Expires)
		put(t, st, "lock.takeover-"+owner, strings.Repeat("D", 26), time.Now().Add(-time.Hour))
		removed, err := newLock(st, time.Minute).clear(t.Context(), "lock", stale, 0)
		require.NoError(t, err)
		assert.True(t, removed)
	})
}

func TestLock_start(t *testing.T) {
	t.Run("the renewal outlives the context of the caller", func(t *testing.T) {
		st := newStore(t)
		ctx, cancel := context.WithCancel(t.Context())
		l, err := Acquire(ctx, st, "lock", Options{TTL: 300 * time.Millisecond})
		require.NoError(t, err)
		cancel()
		time.Sleep(600 * time.Millisecond)
		r, err := read(t.Context(), st, "lock")
		require.NoError(t, err)
		assert.True(t, r.live(time.Now()), "still renewed")
		assert.NoError(t, l.Release(t.Context()))
	})
}

func TestLock_renew(t *testing.T) {
	t.Run("keeps a held lock alive past its TTL", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, "lock", Options{TTL: 600 * time.Millisecond})
		require.NoError(t, err)
		time.Sleep(1200 * time.Millisecond)
		_, err = Acquire(t.Context(), st, "lock", Options{})
		assert.ErrorIs(t, err, ErrBusy)
		assert.NoError(t, l.Release(t.Context()))
	})
	t.Run("a lock taken over is lost", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, "lock", Options{TTL: 300 * time.Millisecond})
		require.NoError(t, err)
		put(t, st, "lock", owner, time.Now().Add(time.Hour))
		time.Sleep(400 * time.Millisecond)
		assert.ErrorIs(t, l.Release(t.Context()), ErrLost)
	})
	t.Run("a store out of reach for a whole TTL loses the lock", func(t *testing.T) {
		st, err := local.New(t.TempDir())
		require.NoError(t, err)
		l, err := Acquire(t.Context(), st, "lock", Options{TTL: 150 * time.Millisecond})
		require.NoError(t, err)
		require.NoError(t, st.Close())
		<-l.done
		err = l.Release(t.Context())
		assert.ErrorIs(t, err, ErrLost)
		assert.ErrorContains(t, err, "no renewal for")
	})
}

func TestLock_Release(t *testing.T) {
	t.Run("deletes the lock file", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, "lock", Options{})
		require.NoError(t, err)
		require.NoError(t, l.Release(t.Context()))
		_, err = st.Stat(t.Context(), "lock")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("releasing twice does nothing the second time", func(t *testing.T) {
		l, err := Acquire(t.Context(), newStore(t), "lock", Options{})
		require.NoError(t, err)
		require.NoError(t, l.Release(t.Context()))
		assert.NoError(t, l.Release(t.Context()))
	})
	t.Run("a lock file deleted by someone else is released without an error", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, "lock", Options{})
		require.NoError(t, err)
		require.NoError(t, st.Delete(t.Context(), "lock"))
		assert.NoError(t, l.Release(t.Context()))
	})
	t.Run("a lock file of another owner is left alone", func(t *testing.T) {
		st := newStore(t)
		l, err := Acquire(t.Context(), st, "lock", Options{})
		require.NoError(t, err)
		put(t, st, "lock", owner, time.Now().Add(time.Hour))
		assert.ErrorIs(t, l.Release(t.Context()), ErrLost)
		r, err := read(t.Context(), st, "lock")
		require.NoError(t, err)
		assert.Equal(t, owner, r.Owner)
	})
}
