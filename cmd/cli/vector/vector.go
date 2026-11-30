// Package vector is the vector resource of the command line: create vector
// hands in the vectors an embedder computed for the atoms, delete vector drops
// stored ones, get vector says which embedder the stored vectors are of and
// list vector lists the atoms that wait for one, with the text to embed.
package vector

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

const (
	// maxDim is the longest vector: longer than any embedder's.
	maxDim = 16384
	// maxLine bounds one line: maxDim floats at full float32 precision and a
	// hash.
	maxLine = 1 << 20
	// batchSize is how many vectors create vector stores in one go.
	batchSize = 1024
)

// errNoSig is returned when neither --sig is given nor vectors are stored.
var errNoSig = errors.New("no signature: give --sig, the signature of the embedder")

// Resource is the vector commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		sig, dir, from string
		stdin, pending bool
		keep           []string
		limit          int
	)
	sigFlag := func(f *pflag.FlagSet) {
		f.StringVar(&sig, "sig", "", "the signature of the embedder (default the one of the stored vectors)")
		cli.FolderFlag(f, &dir)
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "vector",
			Short: "Hand in the vectors an embedder computed for the atoms (JSON Lines, --from a file or --stdin)",
			Long: "One atom per line: {\"hash\": \"...\", \"vector\": [...]}, as list vector --pending lists the atoms (the " +
				"embedder reads their \"read\" text). The atom is matched by hash against the atoms that wait for a " +
				"vector: an unknown or already filled hash is reported and skipped, a line that does not decode or a " +
				"vector of another length is an error. --sig is the signature of the embedder; it defaults to the one " +
				"of the stored vectors, and the first vectors name it. The input is read line by line and stored in " +
				"batches; a vector holds at most 16384 floats. The next index puts the vectors into the retrieval index.",
			Example: "  " + cli.Self + " create vector --sig bge-m3 --from vectors.jsonl\n" +
				"  my-embedder < pending.json | " + cli.Self + " create vector --stdin",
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
				if dir, err = c.Folder(dir); err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				if sig, err = sigOf(ctx, m, sig); err != nil {
					return nil, err
				}
				refs, err := m.ListVector(ctx, model.VectorFilter{Sig: sig, Dir: dir})
				if err != nil {
					return nil, err
				}
				open := make(map[string]bool, len(refs))
				for _, a := range refs {
					open[a.Hash] = true
				}
				put := cli.NewPut(sig, "vectors", "'"+cli.Self+" index' puts them into the retrieval index.")
				var batch []model.Vector
				dim := 0
				flush := func() error {
					if len(batch) == 0 {
						return nil
					}
					n, err := m.CreateVector(ctx, sig, batch)
					put.Stored += n
					batch = nil
					return err
				}
				err = cli.ReadLines(in, maxLine, func(n int, line []byte) error {
					v, err := decodeVectorLine(line)
					if err != nil {
						return err
					}
					if dim == 0 {
						dim = len(v.Values)
					} else if len(v.Values) != dim {
						return fmt.Errorf("%w: a vector of %d values, the lines before have %d", model.ErrInvalid, len(v.Values), dim)
					}
					if !open[v.Hash] {
						put.Skip(n, v.Hash, "not an atom that waits for a vector (unknown or filled already)")
						return nil
					}
					delete(open, v.Hash)
					if batch = append(batch, v); len(batch) >= batchSize {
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
			Verb: cli.Delete, Kind: "vector",
			Short: "Drop the stored vectors (--keep: all but these hashes); without --keep the signature goes too",
			Long: "Without --keep every vector and the signature of the embedder go, so every atom waits for a vector " +
				"again and the next create vector names a new embedder: what a change of the embedder needs. With " +
				"--keep only the vectors of the other hashes go. The next index brings the retrieval index up to date.",
			Example: "  " + cli.Self + " delete vector\n  " + cli.Self + " delete vector --keep 4dd967d5b682065933dbef41e321b69a",
			Flags: func(f *pflag.FlagSet) {
				f.StringSliceVar(&keep, "keep", nil, "the hashes whose vectors stay (repeatable, or comma-separated)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				for _, h := range keep {
					if err := cli.CheckHash(h); err != nil {
						return nil, fmt.Errorf("--keep: %w", err)
					}
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				n, err := m.DeleteVector(ctx, model.VectorFilter{Keep: keep})
				return &deleted{Count: n}, err
			},
		},
		{
			Verb: cli.Get, Kind: "vector",
			Short: "Say which embedder the stored vectors are of and how many atoms wait for one",
			Long: "The signature, the width and the fingerprint of the stored vectors, and how many atoms wait for one " +
				"(list vector --pending lists them). Only the atoms of folders at the level embed wait for a vector: " +
				"set it with update folder <folder> --level embed, then run index. --sig defaults to the signature of " +
				"the stored vectors; another one than theirs is an error, since vectors of two embedders are never mixed.",
			Flags: sigFlag,
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				var err error
				if dir, err = c.Folder(dir); err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				st := &state{}
				info, err := m.GetVector(ctx)
				switch {
				case err == nil:
					st.Sig, st.Dim, st.Sum, st.Stored = info.Sig, info.Dim, info.Sum, true
				case !errors.Is(err, model.ErrNotFound):
					return nil, err
				}
				if sig == "" {
					sig = st.Sig
				}
				if sig == "" {
					return nil, fmt.Errorf("vector: %w: none stored; give --sig to count the atoms that wait for one", model.ErrNotFound)
				}
				refs, err := m.ListVector(ctx, model.VectorFilter{Sig: sig, Dir: dir})
				if err != nil {
					return nil, err
				}
				st.Pending = len(refs)
				return st, nil
			},
		},
		{
			Verb: cli.List, Kind: "vector",
			Short: "List the atoms that wait for a vector, with the exact text the embedder reads (--pending)",
			Long: "The atoms of folders at the level embed that have no vector yet, each with its hash, its place and the " +
				"text the embedder reads (create vector hands the vectors in). The stored vectors themselves are not " +
				"listed, so --pending is required. With -o json the atoms are one JSON array: what an external embedder " +
				"consumes.",
			Example: "  " + cli.Self + " list vector --pending --sig bge-m3 -o json > pending.json",
			Flags: func(f *pflag.FlagSet) {
				sigFlag(f)
				f.BoolVar(&pending, "pending", false, "list the atoms that wait for a vector (required)")
				f.IntVar(&limit, "limit", 0, "the most atoms listed (default all)")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				if !pending {
					return nil, fmt.Errorf("%w: list vector lists the atoms that wait for a vector: give --pending (get vector describes the stored ones)", model.ErrInvalid)
				}
				var err error
				if dir, err = c.Folder(dir); err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				if sig, err = sigOf(ctx, m, sig); err != nil {
					return nil, err
				}
				refs, err := m.ListVector(ctx, model.VectorFilter{Sig: sig, Dir: dir, Limit: limit})
				if err != nil {
					return nil, err
				}
				l := cli.AtomList{Atoms: make([]cli.Atom, 0, len(refs))}
				for _, a := range refs {
					l.Atoms = append(l.Atoms, cli.Atom{Hash: a.Hash, Path: a.Path, Line: a.Line, Heading: a.Heading, Test: a.Test, Read: a.Text})
				}
				l.Title = fmt.Sprintf("%d atoms without a vector (signature %s)", len(l.Atoms), sig)
				return l, nil
			},
		},
	}
}

// sigOf is the signature of the embedder: sig, or the one of the stored
// vectors when sig is "".
func sigOf(ctx context.Context, m *miner.Miner, sig string) (string, error) {
	if sig != "" {
		return sig, nil
	}
	info, err := m.GetVector(ctx)
	switch {
	case errors.Is(err, model.ErrNotFound):
		return "", fmt.Errorf("%w: %w", model.ErrInvalid, errNoSig)
	case err != nil:
		return "", err
	}
	return info.Sig, nil
}

// decodeVectorLine decodes one line of create vector strictly and checks it
// before anything uses it: a hash and 1 to maxDim floats.
func decodeVectorLine(line []byte) (model.Vector, error) {
	var l struct {
		Hash   string    `json:"hash"`
		Vector []float32 `json:"vector"`
	}
	if err := cli.DecodeJSON(line, &l); err != nil {
		return model.Vector{}, fmt.Errorf("want {\"hash\": ..., \"vector\": [...]}: %w", err)
	}
	if err := cli.CheckHash(l.Hash); err != nil {
		return model.Vector{}, err
	}
	if len(l.Vector) == 0 || len(l.Vector) > maxDim {
		return model.Vector{}, fmt.Errorf("%w: a vector of %d values, want 1 to %d", model.ErrInvalid, len(l.Vector), maxDim)
	}
	return model.Vector{Hash: l.Hash, Values: l.Vector}, nil
}

// state is the stored vectors as get vector prints them: the signature, the
// width and the fingerprint of the embedder's vectors (Stored: there are
// any), and how many atoms wait for one.
type state struct {
	Sig     string `json:"sig,omitempty"`
	Dim     int    `json:"dim,omitempty"`
	Sum     uint64 `json:"sum,omitempty"`
	Stored  bool   `json:"stored"`
	Pending int    `json:"pending"`
}

// String says what is stored and how many atoms wait.
func (s *state) String() string {
	if !s.Stored {
		return fmt.Sprintf("No vectors stored. %d atoms wait for one ('%s list vector --pending --sig <signature>').", s.Pending, cli.Self)
	}
	return fmt.Sprintf("Vectors of %s, %d values each. %d atoms wait for one.", s.Sig, s.Dim, s.Pending)
}

// Keys is the signature, none when nothing is stored.
func (s *state) Keys() []string {
	if s.Sig == "" {
		return nil
	}
	return []string{s.Sig}
}

// deleted is how many vectors delete vector dropped.
type deleted struct {
	Count int `json:"deleted"`
}

// String says how many vectors went.
func (d *deleted) String() string { return fmt.Sprintf("deleted %d vectors", d.Count) }

// Keys is none: the dropped vectors are gone.
func (d *deleted) Keys() []string { return nil }
