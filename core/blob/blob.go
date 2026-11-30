// Package blob stores the bytes of a knowledge root, addressed by the SHA-256
// of the bytes (never by path), as the files <dir>/<ab>/<hash> of a folder of
// a store.Store: the same code for a folder on disk and for a bucket. A Store
// is scoped to ONE root: there is no deduplication across roots, so the
// existence of another root's content cannot be probed (plan 10.6).
package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/siherrmann/miner/store"
)

var (
	// ErrNotFound is returned by Get/Delete for an unknown hash.
	ErrNotFound = errors.New("blob: not found")
	// ErrCorrupt is returned by Get when the stored bytes no longer hash to
	// their address: the store was tampered with or damaged.
	ErrCorrupt = errors.New("blob: content does not match its hash")
	// ErrBadHash is returned for anything that is not 64 lower-case hex digits.
	ErrBadHash = errors.New("blob: malformed hash")
)

// Store is the byte store of one root: the folder dir of a store.Store.
type Store struct {
	st  store.Store
	dir string
}

// New returns the blob store in the folder dir of st (normally
// <data>/knowledge/blobs). Nothing is created before the first Put.
func New(st store.Store, dir string) *Store { return &Store{st: st, dir: dir} }

// key is the store path of hash; hash must have passed checkHash.
func (s *Store) key(hash string) string { return path.Join(s.dir, relKey(hash)) }

// Put stores data and returns its hash. Storing bytes that are already
// present is a no-op that returns the same hash: a blob never changes once
// written, so only its size is compared.
func (s *Store) Put(ctx context.Context, data []byte) (string, error) {
	hash := Sum(data)
	e, err := s.st.Stat(ctx, s.key(hash))
	if err == nil && !e.Dir && e.Size == int64(len(data)) {
		return hash, nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", fmt.Errorf("blob: %w", err)
	}
	if err := s.st.Write(ctx, s.key(hash), data); err != nil {
		return "", fmt.Errorf("blob: %w", err)
	}
	return hash, nil
}

// Get returns the bytes and verifies them against the hash.
func (s *Store) Get(ctx context.Context, hash string) ([]byte, error) {
	if err := checkHash(hash); err != nil {
		return nil, err
	}
	data, err := s.st.Read(ctx, s.key(hash))
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, hash)
	}
	if err != nil {
		return nil, fmt.Errorf("blob: %w", err)
	}
	if Sum(data) != hash {
		return nil, fmt.Errorf("%w: %s", ErrCorrupt, hash)
	}
	return data, nil
}

// Has reports whether the hash is present (without reading the bytes).
func (s *Store) Has(ctx context.Context, hash string) (bool, error) {
	if err := checkHash(hash); err != nil {
		return false, err
	}
	e, err := s.st.Stat(ctx, s.key(hash))
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("blob: %w", err)
	}
	return !e.Dir, nil
}

// Delete removes the bytes (only used by forget/gc, never by a normal update:
// old versions stay).
func (s *Store) Delete(ctx context.Context, hash string) error {
	ok, err := s.Has(ctx, hash)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: %s", ErrNotFound, hash)
	}
	if err := s.st.Delete(ctx, s.key(hash)); err != nil {
		return fmt.Errorf("blob: %w", err)
	}
	return nil
}

// List returns every hash in the store, sorted. Files that are not a blob at
// its place are not listed.
func (s *Store) List(ctx context.Context) ([]string, error) {
	es, err := s.st.List(ctx, s.dir, true)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("blob: %w", err)
	}
	var out []string
	for _, e := range es {
		if h := hashFromKey(e.Path); !e.Dir && h != "" && e.Path == s.key(h) {
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Sum is the address of data.
func Sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// ValidHash reports whether s is a well-formed hash.
func ValidHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// checkHash returns ErrBadHash for anything ValidHash rejects, so no
// caller-supplied string ever becomes part of a path or key.
func checkHash(hash string) error {
	if !ValidHash(hash) {
		return fmt.Errorf("%w: %q", ErrBadHash, hash)
	}
	return nil
}

// relKey is the shard path "<ab>/<hash>" of a blob below its blobs folder.
func relKey(hash string) string { return hash[:2] + "/" + hash }

// hashFromKey extracts the hash from a "<...>/<ab>/<hash>" key, "" if the key
// does not have that shape.
func hashFromKey(key string) string {
	i := strings.LastIndex(key, "/")
	h := key[i+1:]
	if !ValidHash(h) || (i >= 2 && key[i-2:i] != h[:2]) {
		return ""
	}
	return h
}
