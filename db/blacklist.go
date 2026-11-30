package db

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/siherrmann/miner/store"
)

// defaultPatterns protect the build system and shell scripts even on a fresh
// checkout that has never written a blacklist file of its own.
var defaultPatterns = []string{
	`(^|/)Makefile$`,
	`\.sh$`,
}

// Blacklist guards mutating operations against protected paths. Patterns are
// regexes matched against the (relative) file path being written to.
type Blacklist struct {
	patterns []*regexp.Regexp
	sources  []string // original pattern text, kept for error messages
}

// parseBlacklist builds a blacklist from the text of a blacklist file: one
// regex per line; blank lines and lines starting with '#' are ignored.
func parseBlacklist(content string) (*Blacklist, error) {
	var lines []string
	// Split, not a bufio.Scanner: a scanner stops at its first over-long
	// line and would silently drop every pattern after it.
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	return compileBlacklist(lines)
}

// compileBlacklist builds a blacklist of patterns.
func compileBlacklist(patterns []string) (*Blacklist, error) {
	b := &Blacklist{}
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("invalid blacklist pattern %q: %w", p, err)
		}
		b.patterns = append(b.patterns, re)
		b.sources = append(b.sources, p)
	}
	return b, nil
}

// LoadBlacklistFor reads the blacklist file of layout (Layout.Blacklist) and
// adds the pattern protecting the layout's own data folder (see
// Layout.ProtectedPattern), so miner's files are never the one place an agent
// may write. A missing file is not an error: it falls back to defaultPatterns,
// so a fresh checkout is still protected without any setup.
func LoadBlacklistFor(ctx context.Context, layout Layout) (*Blacklist, error) {
	if err := layout.check(); err != nil {
		return nil, err
	}
	var b *Blacklist
	content, err := layout.Store.Read(ctx, layout.Blacklist())
	switch {
	case err == nil:
		b, err = parseBlacklist(string(content))
	case errors.Is(err, store.ErrNotFound):
		b, err = compileBlacklist(defaultPatterns)
	default:
		return nil, fmt.Errorf("failed to read blacklist %s: %w", layout.Blacklist(), err)
	}
	if err != nil {
		return nil, err
	}
	pattern := layout.ProtectedPattern()
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid data folder pattern %q: %w", pattern, err)
	}
	b.patterns = append(b.patterns, re)
	b.sources = append(b.sources, pattern)
	return b, nil
}

// WriteDefaultBlacklist creates the blacklist file of layout with the default
// patterns, commented, if it does not already exist. Index calls it to seed a
// fresh checkout with an editable, visible blacklist file.
func WriteDefaultBlacklist(ctx context.Context, layout Layout) error {
	if err := layout.check(); err != nil {
		return err
	}
	var sb strings.Builder
	sb.WriteString("# miner blacklist -- one regex per line, matched against each file's path.\n")
	sb.WriteString("# Mutating commands (update/delete/replace/move/create) refuse to touch a\n")
	sb.WriteString("# matching path; read commands (get/list/search) are unaffected.\n")
	for _, p := range defaultPatterns {
		sb.WriteString(p)
		sb.WriteString("\n")
	}
	// Create, not Write: a file that is already there holds the user's edits.
	err := layout.Store.Create(ctx, layout.Blacklist(), []byte(sb.String()))
	if err != nil && !errors.Is(err, store.ErrExists) {
		return fmt.Errorf("failed to write blacklist %s: %w", layout.Blacklist(), err)
	}
	return nil
}

// Check returns an error naming the matched pattern if path is blacklisted.
// A nil Blacklist (e.g. a DB built without LoadBlacklistFor, as in tests)
// allows everything -- the blacklist is an opt-in guard, not a load-bearing
// default.
func (b *Blacklist) Check(path string) error {
	if pattern, ok := b.Match(path); ok {
		return fmt.Errorf("%s is blacklisted (matches %q) -- ask the user to make this change directly", path, pattern)
	}
	return nil
}

// Match is the first pattern path matches, and whether there is one. A nil
// Blacklist matches nothing.
func (b *Blacklist) Match(path string) (string, bool) {
	if b == nil {
		return "", false
	}
	for i, re := range b.patterns {
		if re.MatchString(path) {
			return b.sources[i], true
		}
	}
	return "", false
}

// Sources returns the original pattern text, for display (list blacklist).
func (b *Blacklist) Sources() []string {
	if b == nil {
		return nil
	}
	return b.sources
}

// Matches reports whether path is blacklisted, for callers that skip and
// report rather than abort (e.g. Replace's per-file loop).
func (b *Blacklist) Matches(path string) bool {
	return b.Check(path) != nil
}

// checkTreeBlacklist lists the store folder dirPath and returns the path of
// the first blacklisted file found (or "" if none), for operations that affect
// a whole directory at once (DeleteFolder, Move) and want to refuse upfront
// rather than partially complete.
func (db *DB) checkTreeBlacklist(ctx context.Context, dirPath string) (string, error) {
	if db.Blacklist == nil {
		return "", nil
	}
	entries, err := db.Layout.Store.List(ctx, dirPath, true)
	if err != nil {
		return "", fmt.Errorf("failed to list %s: %w", dirPath, err)
	}
	for _, e := range entries {
		if !e.Dir && db.Blacklist.Matches(e.Path) {
			return e.Path, nil
		}
	}
	return "", nil
}
