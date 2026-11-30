// Package row is the row resource of the command line: create row hands in
// the token rows a model read out of the atoms of the curve selection's
// scope, list row lists those atoms with the exact text the model reads.
package row

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// The bounds of create row beyond those of every token row (cli.MaxTokens,
// cli.MaxWidth, cli.MaxLine).
const (
	// maxHeadLen bounds the head of a line.
	maxHeadLen = 64 << 10
	// batchFloats is how many floats create row collects before it stores
	// them: a batch is at most this plus one line.
	batchFloats = 16 << 20
)

// Resource is the row commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		sig, from      string
		stdin, pending bool
	)
	sigFlag := func(f *pflag.FlagSet) {
		f.StringVar(&sig, "sig", "", "the signature of the rows (default the configured one, see update recall)")
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "row",
			Short: "Hand in the token rows a model read out of the atoms (JSON Lines, --from a file or --stdin)",
			Long: "One atom per line: {\"hash\": \"...\", \"tokens\": [...], \"rows\": [...]}, as list row --pending lists the " +
				"atoms: tokens are the token ids of the text the model read (the atom's \"read\" text, its first token " +
				"dropped), rows the rows of the layer the signature names, flat, len(tokens) x D floats, every line of " +
				"one width D. A hash that list row lists more than once (the same text under several heads) also needs " +
				"\"head\", as list row printed it. The atom is matched by hash against the atoms of the signature that " +
				"have no rows yet: an unknown or already filled hash is reported and skipped, a line that does not decode " +
				"or a row of another width is an error. The input is read line by line and stored in batches, so an " +
				"input of any size never sits in memory at once; a line holds at most 1500 tokens of at most 8192 floats " +
				"each. Once every atom has its rows and the background rows are handed in (create background), index " +
				"builds the cloud.",
			Example: "  " + cli.Self + " create row --from rows.jsonl\n" +
				"  my-runner < pending.json | " + cli.Self + " create row --stdin",
			Flags: func(f *pflag.FlagSet) {
				sigFlag(f)
				cli.InputFlags(f, &from, &stdin, "the lines")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (_ any, err error) {
				in, err := c.Input(from, stdin)
				if err != nil {
					return nil, err
				}
				defer func() { err = errors.Join(err, in.Close()) }()
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				sig, scope, err := cli.RowTarget(ctx, m, sig)
				if err != nil {
					return nil, err
				}
				scope.Sig, scope.Pending = sig, true
				atoms, err := m.ListRow(ctx, scope)
				if err != nil {
					return nil, err
				}
				open := pendingRows{}
				for _, a := range atoms {
					open[a.Hash] = append(open[a.Hash], a.Head)
				}
				put := cli.NewPut(sig, "rows", "'"+cli.Self+" get recall' says what is still missing; '"+cli.Self+" index' builds the cloud.")
				var batch []model.Row
				floats, width := 0, 0
				flush := func() error {
					if len(batch) == 0 {
						return nil
					}
					n, err := m.CreateRow(ctx, sig, batch)
					put.Stored += n
					batch, floats = nil, 0
					return err
				}
				err = cli.ReadLines(in, cli.MaxLine, func(n int, line []byte) error {
					r, d, err := decodeRowLine(line)
					if err != nil {
						return err
					}
					if width == 0 {
						width = d
					} else if d != width {
						return fmt.Errorf("%w: rows of width %d, the lines before have %d", model.ErrInvalid, d, width)
					}
					head, why := open.take(r.Hash, r.Head)
					if why != "" {
						put.Skip(n, r.Hash, why)
						return nil
					}
					r.Head = head
					batch = append(batch, r)
					if floats += len(r.Rows); floats >= batchFloats {
						return flush()
					}
					return nil
				})
				// The batches before an error are stored; the report says how many.
				if err = errors.Join(err, flush()); err != nil {
					return nil, err
				}
				return put, nil
			},
		},
		{
			Verb: cli.List, Kind: "row",
			Short: "List the atoms whose token rows a model reads, with the exact text it reads (--pending: only those without rows)",
			Long: "The atoms of the curve selection's scope (update recall), each with its hash, its place and the exact " +
				"text the model reads: the head (\"// <path>\", in code the declaration line, in a document the heading) " +
				"and the atom. The model reads that text and hands back the token ids and the rows of its layer, the " +
				"first token dropped (create row). --sig names another signature over the configured scope; without a " +
				"configuration the scope is the whole project. With -o json the atoms are one JSON array: what an " +
				"external model runner consumes.",
			Example: "  " + cli.Self + " list row --pending -o json > pending.json\n" +
				"  " + cli.Self + " list row --sig 'other-model|layer=14' --pending",
			Flags: func(f *pflag.FlagSet) {
				sigFlag(f)
				f.BoolVar(&pending, "pending", false, "only the atoms without rows of the signature")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				sig, scope, err := cli.RowTarget(ctx, m, sig)
				if err != nil {
					return nil, err
				}
				scope.Sig, scope.Pending = sig, pending
				atoms, err := m.ListRow(ctx, scope)
				if err != nil {
					return nil, err
				}
				l := cli.AtomList{Atoms: make([]cli.Atom, 0, len(atoms))}
				for _, a := range atoms {
					l.Atoms = append(l.Atoms, cli.Atom{Hash: a.Hash, Head: a.Head, Path: a.Path, Line: a.Line, Heading: a.Heading, Test: a.Test, Read: a.Read()})
				}
				which := "atoms"
				if pending {
					which = "atoms without rows"
				}
				l.Title = fmt.Sprintf("%d %s (signature %s)", len(l.Atoms), which, sig)
				return l, nil
			},
		},
	}
}

// decodeRowLine decodes one line of create row strictly and checks it before
// anything uses it: a hash, a bounded head, 1 to cli.MaxTokens non-negative token
// ids and whole rows of at most cli.MaxWidth floats. It returns the line and its
// row width.
func decodeRowLine(line []byte) (model.Row, int, error) {
	var r model.Row
	if err := cli.DecodeJSON(line, &r); err != nil {
		return r, 0, fmt.Errorf("want {\"hash\": ..., \"tokens\": [...], \"rows\": [...]}: %w", err)
	}
	if err := cli.CheckHash(r.Hash); err != nil {
		return r, 0, err
	}
	if len(r.Head) > maxHeadLen {
		return r, 0, fmt.Errorf("%w: a head of %d bytes, at most %d", model.ErrInvalid, len(r.Head), maxHeadLen)
	}
	d, err := cli.CheckRows(r.Tokens, r.Rows)
	return r, d, err
}

// pendingRows are the heads of the atoms without rows that create row fills,
// by hash; an atom leaves once it is taken.
type pendingRows map[string][]string

// take returns the head of the pending atom of hash (and head, when given)
// and removes it, or why there is none.
func (p pendingRows) take(hash, head string) (string, string) {
	cand := p[hash]
	switch {
	case len(cand) == 0:
		return "", "not an atom without rows (unknown, filled already or outside the scope)"
	case head == "" && len(cand) > 1:
		return "", fmt.Sprintf("%d atoms without rows have this hash: give the head list row printed", len(cand))
	}
	for i, h := range cand {
		if head == "" || h == head {
			p[hash] = append(cand[:i:i], cand[i+1:]...)
			return h, ""
		}
	}
	return "", "no atom without rows has this hash under this head"
}
