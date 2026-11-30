package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/model"
)

// The bounds of what the commands that hand in what a model computed of the
// atoms take in: an atom hash, and the token rows a model read of one atom.
const (
	// MaxHashLen bounds an atom hash; the miner's are 32 hex digits.
	MaxHashLen = 64
	// MaxTokens is the most tokens (rows) of one text; the longest atom the
	// miner cuts reads to fewer.
	MaxTokens = 1500
	// MaxWidth is the widest row: wider than the hidden layer of any model
	// that reads atoms.
	MaxWidth = 8192
	// MaxLine bounds one line of create row (and the object of create
	// background): MaxTokens rows of MaxWidth floats written out at full
	// float32 precision.
	MaxLine = 256 << 20
	// maxSkipsShown bounds the lines a report lists as skipped; the count
	// covers all of them.
	maxSkipsShown = 100
)

// ErrNoSignature is returned by Target when no signature is given and none is
// configured.
var ErrNoSignature = errors.New("no signature: give --sig, or configure one with '" + Self + " update recall --sig <signature>'")

// CheckHash refuses what cannot be an atom hash: empty, longer than
// MaxHashLen or not lower case hex.
func CheckHash(h string) error {
	if h == "" || len(h) > MaxHashLen || strings.Trim(h, "0123456789abcdef") != "" {
		return fmt.Errorf("%w: the hash %.80q is no atom hash (lower case hex, at most %d digits)", model.ErrInvalid, h, MaxHashLen)
	}
	return nil
}

// CheckRows checks the token ids and rows of one text: 1 to MaxTokens
// non-negative ids, whole rows of 1 to MaxWidth floats. It returns the row
// width.
func CheckRows(tokens []int32, rows []float32) (int, error) {
	switch {
	case len(tokens) == 0 || len(tokens) > MaxTokens:
		return 0, fmt.Errorf("%w: %d tokens, want 1 to %d", model.ErrInvalid, len(tokens), MaxTokens)
	case len(rows) == 0 || len(rows)%len(tokens) != 0 || len(rows)/len(tokens) > MaxWidth:
		return 0, fmt.Errorf("%w: %d floats for %d tokens: want len(tokens) rows of 1 to %d floats", model.ErrInvalid, len(rows), len(tokens), MaxWidth)
	}
	for i, t := range tokens {
		if t < 0 {
			return 0, fmt.Errorf("%w: token %d is %d, a token id is not negative", model.ErrInvalid, i, t)
		}
	}
	return len(rows) / len(tokens), nil
}

// RowTarget is the signature and scope the row commands work on: sig, or the
// configured one when sig is "", over the configured scope (the whole project
// when nothing is configured).
func RowTarget(ctx context.Context, m *miner.Miner, sig string) (string, model.RowFilter, error) {
	r, err := m.GetRecall(ctx)
	switch {
	case errors.Is(err, model.ErrNotFound):
		if sig == "" {
			return "", model.RowFilter{}, fmt.Errorf("%w: %w", model.ErrInvalid, ErrNoSignature)
		}
		return sig, model.RowFilter{}, nil
	case err != nil:
		return "", model.RowFilter{}, err
	case sig == "":
		sig = r.Sig
	}
	return sig, r.Scope, nil
}

// Atom is one atom a model has to read: its hash, its place and the exact
// text the model reads (for rows the head, a line break and the atom; for
// vectors the atom; for entities its view). Head is what create row takes to
// tell apart atoms of one hash under several heads.
type Atom struct {
	Hash    string `json:"hash"`
	Head    string `json:"head,omitempty"`
	Path    string `json:"path"`
	Line    int    `json:"line,omitempty"`
	Heading string `json:"heading,omitempty"`
	Test    bool   `json:"test,omitempty"`
	Read    string `json:"read"`
}

// AtomList is the atoms a list command prints under its title. Its JSON form is
// the array of the atoms alone: what an external model runner consumes.
type AtomList struct {
	Title string
	Atoms []Atom
}

// MarshalJSON is the atoms of l as one JSON array, [] for none.
func (l AtomList) MarshalJSON() ([]byte, error) {
	if l.Atoms == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(l.Atoms)
}

// String is the title, then every atom's hash and place and the text it
// reads, indented.
func (l AtomList) String() string {
	var b strings.Builder
	b.WriteString(l.Title + "\n")
	for _, a := range l.Atoms {
		test := ""
		if a.Test {
			test = " (test)"
		}
		fmt.Fprintf(&b, "\n%s  %s:%d%s\n", a.Hash, a.Path, a.Line, test)
		for _, line := range strings.Split(strings.TrimRight(a.Read, "\n"), "\n") {
			b.WriteString("    " + line + "\n")
		}
	}
	return b.String()
}

// Keys are the hashes of the atoms.
func (l AtomList) Keys() []string {
	keys := make([]string, 0, len(l.Atoms))
	for _, a := range l.Atoms {
		keys = append(keys, a.Hash)
	}
	return keys
}

// Skip is a line a create command did not store, and why.
type Skip struct {
	Line   int    `json:"line"`
	Hash   string `json:"hash"`
	Reason string `json:"reason"`
}

// Put is what a create command that reads lines stored: how many atoms under
// which signature, and the lines it skipped (Skips lists the first of them,
// Skipped counts all).
type Put struct {
	Signature string `json:"signature"`
	Stored    int    `json:"stored"`
	Skipped   int    `json:"skipped"`
	Skips     []Skip `json:"skips,omitempty"`

	// what names what was stored ("rows"), next what to run next.
	what, next string
}

// NewPut is the empty report of storing what under sig, ending with next.
func NewPut(sig, what, next string) *Put {
	return &Put{Signature: sig, what: what, next: next}
}

// Skip records that line n (of hash) was not stored.
func (p *Put) Skip(n int, hash, reason string) {
	p.Skipped++
	if len(p.Skips) < maxSkipsShown {
		p.Skips = append(p.Skips, Skip{Line: n, Hash: hash, Reason: reason})
	}
}

// String says what was stored, lists the skipped lines and what to run next.
func (p *Put) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Stored the %s of %d atoms under %s.\n", p.what, p.Stored, p.Signature)
	if p.Skipped > 0 {
		fmt.Fprintf(&b, "Skipped %d lines:\n", p.Skipped)
		for _, s := range p.Skips {
			fmt.Fprintf(&b, "  line %d %s: %s\n", s.Line, s.Hash, s.Reason)
		}
		if p.Skipped > len(p.Skips) {
			fmt.Fprintf(&b, "  ... and %d more\n", p.Skipped-len(p.Skips))
		}
	}
	if p.next != "" {
		b.WriteString(p.next + "\n")
	}
	return b.String()
}

// Keys is the signature the atoms were stored under.
func (p *Put) Keys() []string { return []string{p.Signature} }
