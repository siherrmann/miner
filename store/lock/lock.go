// Package lock is the cross-process lock of a store.Store: one file of the
// store that several processes, on one machine or (on S3) on several, take in
// turn. It uses nothing but the store, so it is the same for store/local and
// store/s3: no process ids, no file system locks.
//
// The protocol:
//
//   - The lock file holds the owner (a random id), the host and process of the
//     owner for the messages, and an expiry. Acquire takes it with
//     store.Create, which of several processes at once lets exactly one win.
//   - While held, a goroutine owned by the Lock rewrites the file with a new
//     expiry every TTL/3, so a holder that is alive never expires.
//   - A lock whose expiry has passed (its holder crashed or was cut off) is
//     stale. Of the processes that find it stale, only the one that creates
//     the takeover file "<lock>.takeover-<stale owner>" (again with Create)
//     removes it; it reads the lock once more first, so a lock that changed
//     meanwhile is never removed. The takeover file is itself a lock with an
//     expiry, taken over the same way when its holder crashed.
//   - Release stops the renewal and deletes the file, if it is still the
//     holder's.
//
// Expiries are compared with the clock of the process that reads them, so
// the clocks of the machines sharing a store must agree to well within TTL.
package lock

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/siherrmann/miner/store"
)

// DefaultTTL is how long a lock lives without a renewal: long enough that a
// slow store or a paused process does not lose it, short enough that the
// lock of a crashed process is taken over soon.
const DefaultTTL = 30 * time.Second

// maxRecord is the largest lock file that is decoded; a bigger one is not a
// lock this package wrote and counts as stale.
const maxRecord = 4096

// maxDepth bounds the chain of takeover files: each level is only reached
// when the holder of the level above crashed in the few milliseconds it held
// it.
const maxDepth = 4

// ErrBusy is returned by Acquire when another owner still holds the lock at
// the end of the timeout.
var ErrBusy = errors.New("lock: held by another owner")

// ErrLost is returned by Release when the lock was taken over while it was
// held: a renewal came too late (the process was paused for longer than
// TTL) or the store was out of reach until the lock expired.
var ErrLost = errors.New("lock: lost while held")

// ownerPattern is the shape of an owner id (rand.Text). An id is part of the
// name of a takeover file, so one read from a lock file is checked against it.
var ownerPattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// Options configure Acquire.
type Options struct {
	// Timeout is how long Acquire waits for the holder to release the lock;
	// 0 tries once.
	Timeout time.Duration
	// TTL is how long the lock lives without a renewal; 0 is DefaultTTL.
	TTL time.Duration
}

// record is the content of a lock file.
type record struct {
	Owner   string    `json:"owner"`
	Host    string    `json:"host"`
	PID     int       `json:"pid"`
	Expires time.Time `json:"expires"`
}

// live reports whether the record holds the lock at now.
func (r record) live(now time.Time) bool { return r.Owner != "" && now.Before(r.Expires) }

// String names the holder for the messages.
func (r record) String() string {
	if r.Owner == "" {
		return "an unreadable lock"
	}
	return fmt.Sprintf("process %d on %s until %s", r.PID, r.Host, r.Expires.Format(time.RFC3339))
}

// decode reads a lock file. Anything that is not a record this package wrote
// (too big, not JSON, unknown fields, a malformed owner) is the zero record,
// which is stale: a broken lock file must not block the store for ever.
func decode(data []byte) record {
	if len(data) > maxRecord {
		return record{}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var r record
	if err := dec.Decode(&r); err != nil || dec.More() || !ownerPattern.MatchString(r.Owner) {
		return record{}
	}
	return r
}

// read reads the lock file at p.
func read(ctx context.Context, st store.Store, p string) (record, error) {
	data, err := st.Read(ctx, p)
	if err != nil {
		return record{}, err
	}
	return decode(data), nil
}

// Lock is a held lock. Its renewal runs until Release.
type Lock struct {
	st    store.Store
	path  string
	owner string
	host  string
	ttl   time.Duration

	stop context.CancelFunc
	done chan struct{}
	once sync.Once
	lost error // set by the renewal before done is closed
}

// Acquire takes the lock file p of st, waiting up to o.Timeout for its holder
// to release it, or until ctx ends.
func Acquire(ctx context.Context, st store.Store, p string, o Options) (*Lock, error) {
	p, err := store.CleanFile(p)
	if err != nil {
		return nil, err
	}
	host, err := os.Hostname()
	if err != nil {
		host = "an unknown host"
	}
	l := &Lock{st: st, path: p, owner: rand.Text(), host: host, ttl: o.TTL}
	if l.ttl <= 0 {
		l.ttl = DefaultTTL
	}
	deadline := time.Now().Add(o.Timeout)
	for {
		held, holder, err := l.take(ctx, p, 0)
		if err != nil {
			return nil, fmt.Errorf("lock %s: %w", p, err)
		}
		if held {
			l.start(ctx)
			return l, nil
		}
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("lock %s: %w: %s, waited %s", p, ErrBusy, holder, o.Timeout)
		}
		if err := pause(ctx); err != nil {
			return nil, fmt.Errorf("lock %s: %w", p, err)
		}
	}
}

// pause waits 20 to 80 ms, jittered so waiters queued behind one holder do not
// all retry in lockstep, or until ctx ends.
func pause(ctx context.Context) error {
	n, err := rand.Int(rand.Reader, big.NewInt(60))
	if err != nil {
		return err
	}
	t := time.NewTimer(time.Duration(20+n.Int64()) * time.Millisecond)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// content is the lock file of this owner, expiring one TTL from now.
func (l *Lock) content() []byte {
	data, err := json.Marshal(record{Owner: l.owner, Host: l.host, PID: os.Getpid(), Expires: time.Now().Add(l.ttl).UTC()})
	if err != nil {
		panic(err) // a struct of strings, an int and a time always encodes
	}
	return data
}

// take tries once to create the lock file p, and removes it first when it is
// stale. It returns whether it holds p and otherwise who does.
func (l *Lock) take(ctx context.Context, p string, depth int) (bool, record, error) {
	err := l.st.Create(ctx, p, l.content())
	if err == nil {
		return true, record{}, nil
	}
	if !errors.Is(err, store.ErrExists) {
		return false, record{}, err
	}
	cur, err := read(ctx, l.st, p)
	if errors.Is(err, store.ErrNotFound) {
		return false, record{}, nil // released meanwhile: the next try may get it
	}
	if err != nil {
		return false, record{}, err
	}
	if cur.live(time.Now()) || depth >= maxDepth {
		return false, cur, nil
	}
	removed, err := l.clear(ctx, p, cur, depth)
	if err != nil || !removed {
		return false, cur, err
	}
	return l.take(ctx, p, depth)
}

// clear removes the stale lock file p that held cur, if this owner wins its
// takeover file and p still holds cur.
func (l *Lock) clear(ctx context.Context, p string, cur record, depth int) (removed bool, err error) {
	token := p + ".takeover-" + cur.Owner
	held, _, err := l.take(ctx, token, depth+1)
	if err != nil || !held {
		return false, err
	}
	defer func() {
		if derr := l.st.Delete(ctx, token); derr != nil {
			err = errors.Join(err, derr)
		}
	}()
	again, err := read(ctx, l.st, p)
	if errors.Is(err, store.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if again.Owner != cur.Owner || !again.Expires.Equal(cur.Expires) || again.live(time.Now()) {
		return false, nil
	}
	if err := l.st.Delete(ctx, p); err != nil {
		return false, err
	}
	return true, nil
}

// start runs the renewal. Its context is its own: the lock outlives the call
// that took it, so the caller's context ending must not stop the renewal;
// Release does.
func (l *Lock) start(ctx context.Context) {
	rctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	l.stop, l.done = stop, make(chan struct{})
	go l.renew(rctx)
}

// renew rewrites the lock file every TTL/3 until ctx ends, and stops with
// ErrLost when the file is no longer this owner's or no renewal succeeded for
// a whole TTL.
func (l *Lock) renew(ctx context.Context) {
	defer close(l.done)
	t := time.NewTicker(l.ttl / 3)
	defer t.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cur, err := read(ctx, l.st, l.path)
		if err == nil && cur.Owner != l.owner {
			l.lost = fmt.Errorf("lock %s: %w: now held by %s", l.path, ErrLost, cur)
			return
		}
		if err == nil {
			err = l.st.Write(ctx, l.path, l.content())
		}
		if err == nil {
			last = time.Now()
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if time.Since(last) >= l.ttl {
			l.lost = fmt.Errorf("lock %s: %w: no renewal for %s: %w", l.path, ErrLost, l.ttl, err)
			return
		}
	}
}

// Release stops the renewal and deletes the lock file if it is still this
// owner's. It returns ErrLost when the lock was taken over while held.
// Releasing twice does nothing the second time.
func (l *Lock) Release(ctx context.Context) error {
	var err error
	l.once.Do(func() {
		l.stop()
		<-l.done
		if l.lost != nil {
			err = l.lost
			return
		}
		cur, rerr := read(ctx, l.st, l.path)
		if errors.Is(rerr, store.ErrNotFound) {
			return
		}
		if rerr != nil {
			err = fmt.Errorf("lock %s: release: %w", l.path, rerr)
			return
		}
		if cur.Owner != l.owner {
			err = fmt.Errorf("lock %s: %w: now held by %s", l.path, ErrLost, cur)
			return
		}
		if derr := l.st.Delete(ctx, l.path); derr != nil {
			err = fmt.Errorf("lock %s: release: %w", l.path, derr)
		}
	})
	return err
}
