// Package entity is the entity resource of the command line: create entity
// hands in the entities an extractor found in the atoms, update entity
// chooses the extractor whose entities the graph build uses, and list entity
// lists the atoms that extractor has not read yet, with the text it reads.
package entity

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

const (
	// maxLine bounds one line of create entity: maxSpans spans with long
	// labels.
	maxLine = 1 << 20
	// maxSpans is the most entities of one atom.
	maxSpans = 4096
	// maxLabelLen bounds the label of an entity.
	maxLabelLen = 256
	// batchSize is how many atoms create entity stores in one go.
	batchSize = 1024
)

// errNoSig is the error of create and list entity without --sig while no
// extractor is in use.
var errNoSig = errors.New("no signature: give --sig, the signature of the extractor (no extractor is in use yet)")

// Resource is the entity commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		sig, from      string
		stdin, pending bool
		limit          int
	)
	sigFlag := func(f *pflag.FlagSet, usage string) {
		f.StringVar(&sig, "sig", "", usage)
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "entity",
			Short: "Hand in the entities an extractor found in the atoms (JSON Lines, --from a file or --stdin)",
			Long: "One atom per line: {\"hash\": \"...\", \"spans\": [{\"start\": 0, \"end\": 5, \"label\": \"person\", " +
				"\"score\": 0.9}, ...]}, as list entity --pending lists the atoms: start and end are byte offsets into the " +
				"\"read\" text of the atom, an empty list says the atom holds no entity. --sig is the signature of the " +
				"extractor and becomes the one the graph build uses. The input is read line by line and stored in " +
				"batches; an atom holds at most 4096 entities. The next index weaves them into the graph.",
			Example: "  " + cli.Self + " create entity --sig gliner-v2 --from entities.jsonl\n" +
				"  my-extractor < pending.json | " + cli.Self + " create entity --sig gliner-v2 --stdin",
			Flags: func(f *pflag.FlagSet) {
				sigFlag(f, "the signature of the extractor (default the one in use, see get entity)")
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
				if sig, err = sigOf(ctx, m, sig); err != nil {
					return nil, err
				}
				put := cli.NewPut(sig, "entities", "'"+cli.Self+" index' weaves them into the graph.")
				var batch []model.Entity
				flush := func() error {
					if len(batch) == 0 {
						return nil
					}
					n, err := m.CreateEntity(ctx, sig, batch)
					put.Stored += n
					batch = nil
					return err
				}
				err = cli.ReadLines(in, maxLine, func(_ int, line []byte) error {
					e, err := decodeEntityLine(line)
					if err != nil {
						return err
					}
					if batch = append(batch, e); len(batch) >= batchSize {
						return flush()
					}
					return nil
				})
				// The batches before an error are stored.
				if err = errors.Join(err, flush()); err != nil {
					return nil, err
				}
				return put, nil
			},
		},
		{
			Verb: cli.Update, Kind: "entity",
			Short: "Choose the extractor whose entities the graph build uses (--sig; --sig '' for the grammar entities only)",
			Long: "A signature other than the current one makes the next index read every document again, from the " +
				"entities stored for that signature, so only the atoms it has none for wait afterwards (list entity " +
				"--pending). An empty signature switches back to the entities of the grammars alone.",
			Example: "  " + cli.Self + " update entity --sig gliner-v2\n  " + cli.Self + " update entity --sig ''",
			Flags: func(f *pflag.FlagSet) {
				sigFlag(f, "the signature of the extractor, '' for none")
				_ = cobra.MarkFlagRequired(f, "sig") // fails only for a flag not registered
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				return &extractor{Sig: sig}, m.UpdateEntity(ctx, sig)
			},
		},
		{
			Verb: cli.Get, Kind: "entity",
			Short:   "Say which extractor's entities the graph build uses",
			Example: "  " + cli.Self + " get entity -o id",
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				sig, err := m.GetEntity(ctx)
				return &extractor{Sig: sig, current: true}, err
			},
		},
		{
			Verb: cli.List, Kind: "entity",
			Short: "List the atoms the extractor has not read yet, with the exact text it reads (--pending)",
			Long: "The atoms of folders at the level ents and above that wait for the entities of the extractor in use " +
				"(update entity, then index), each with its hash, its place and the text the extractor reads (create " +
				"entity hands the entities in). The stored entities themselves are not listed, so --pending is " +
				"required. With -o json the atoms are one JSON array: what an external extractor consumes.",
			Example: "  " + cli.Self + " list entity --sig gliner-v2 --pending -o json > pending.json",
			Flags: func(f *pflag.FlagSet) {
				sigFlag(f, "the signature of the extractor in use (default the one in use, see get entity)")
				f.BoolVar(&pending, "pending", false, "list the atoms that wait for entities (required)")
				f.IntVar(&limit, "limit", 0, "the most atoms listed (default all)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				if !pending {
					return nil, fmt.Errorf("%w: list entity lists the atoms that wait for entities: give --pending", model.ErrInvalid)
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				if sig, err = sigOf(ctx, m, sig); err != nil {
					return nil, err
				}
				refs, err := m.ListEntity(ctx, model.EntityFilter{Sig: sig, Limit: limit})
				if err != nil {
					return nil, err
				}
				l := cli.AtomList{Atoms: make([]cli.Atom, 0, len(refs))}
				for _, a := range refs {
					l.Atoms = append(l.Atoms, cli.Atom{Hash: a.Hash, Path: a.Path, Line: a.Line, Heading: a.Heading, Test: a.Test, Read: a.Text})
				}
				l.Title = fmt.Sprintf("%d atoms without entities (signature %s)", len(l.Atoms), sig)
				return l, nil
			},
		},
	}
}

// sigOf is the signature of the extractor create and list entity work with:
// sig, or the one in use when sig is "". None in use and none given is an
// error.
func sigOf(ctx context.Context, m *miner.Miner, sig string) (string, error) {
	if sig != "" {
		return sig, nil
	}
	cur, err := m.GetEntity(ctx)
	if err == nil && cur == "" {
		err = fmt.Errorf("%w: %w", model.ErrInvalid, errNoSig)
	}
	return cur, err
}

// decodeEntityLine decodes one line of create entity strictly and checks it
// before anything uses it: a hash and at most maxSpans spans, each a
// non-empty byte range with a bounded label and a finite score.
func decodeEntityLine(line []byte) (model.Entity, error) {
	var e model.Entity
	if err := cli.DecodeJSON(line, &e); err != nil {
		return e, fmt.Errorf("want {\"hash\": ..., \"spans\": [...]}: %w", err)
	}
	if err := cli.CheckHash(e.Hash); err != nil {
		return e, err
	}
	if len(e.Spans) > maxSpans {
		return e, fmt.Errorf("%w: %d entities, at most %d", model.ErrInvalid, len(e.Spans), maxSpans)
	}
	for i, s := range e.Spans {
		switch f := float64(s.Score); {
		case s.Start < 0 || s.End <= s.Start:
			return e, fmt.Errorf("%w: entity %d: the range [%d,%d) is empty or negative", model.ErrInvalid, i, s.Start, s.End)
		case len(s.Label) > maxLabelLen:
			return e, fmt.Errorf("%w: entity %d: a label of %d bytes, at most %d", model.ErrInvalid, i, len(s.Label), maxLabelLen)
		case math.IsNaN(f) || math.IsInf(f, 0):
			return e, fmt.Errorf("%w: entity %d: the score %v", model.ErrInvalid, i, s.Score)
		}
	}
	return e, nil
}

// extractor is the extractor update entity chose, or with current the one
// get entity reports.
type extractor struct {
	Sig string `json:"sig"`

	current bool
}

// String says whose entities the graph build uses (from now on, after an
// update).
func (x *extractor) String() string {
	if x.current {
		if x.Sig == "" {
			return "The graph build uses the entities of the grammars alone."
		}
		return "The graph build uses the entities of " + x.Sig + "."
	}
	if x.Sig == "" {
		return fmt.Sprintf("The graph build uses the entities of the grammars alone ('%s index' builds it again).", cli.Self)
	}
	return fmt.Sprintf("The graph build uses the entities of %s ('%s index', then '%s list entity --sig %s --pending').", x.Sig, cli.Self, cli.Self, x.Sig)
}

// Keys is the signature, none for the grammar entities.
func (x *extractor) Keys() []string {
	if x.Sig == "" {
		return nil
	}
	return []string{x.Sig}
}
