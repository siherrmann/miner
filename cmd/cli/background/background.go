// Package background is the background resource of the command line: create
// background hands in the token rows of the background question, get
// background says whether they are still missing. The curve selection
// subtracts from every question's score what this topic-free question scores.
package background

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the background commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		sig, from string
		stdin     bool
	)
	sigFlag := func(f *pflag.FlagSet) {
		f.StringVar(&sig, "sig", "", "the signature of the rows (default the configured one, see update recall)")
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "background",
			Short: "Hand in the token rows of the background question (one JSON object, --from a file or --stdin)",
			Long: "The curve selection subtracts from every question's score what a topic-free question scores: the model " +
				"reads the background question like a question and hands in {\"tokens\": [...], \"rows\": [...]}: the " +
				"token ids, the first token dropped, and len(tokens) x D floats of the width of the atoms' rows. Rows " +
				"handed in before are replaced.",
			Example: "  " + cli.Self + " create background --from background.json\n" +
				"  my-runner --question background | " + cli.Self + " create background --stdin",
			Flags: func(f *pflag.FlagSet) {
				sigFlag(f)
				cli.InputFlags(f, &from, &stdin, "the object")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (_ any, err error) {
				in, err := c.Input(from, stdin)
				if err != nil {
					return nil, err
				}
				defer func() { err = errors.Join(err, in.Close()) }()
				raw, err := cli.ReadBounded(in, cli.MaxLine)
				if err != nil {
					return nil, err
				}
				b, width, err := decodeBackground(raw)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				if b.Sig, _, err = cli.RowTarget(ctx, m, sig); err != nil {
					return nil, err
				}
				got, err := m.CreateBackground(ctx, &b)
				if err != nil {
					return nil, err
				}
				return &background{Sig: got.Sig, Tokens: len(b.Tokens), Width: width, Pending: got.Pending}, nil
			},
		},
		{
			Verb: cli.Get, Kind: "background",
			Short: "Say whether the token rows of the background question are handed in for the signature",
			Flags: sigFlag,
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				sig, _, err := cli.RowTarget(ctx, m, sig)
				if err != nil {
					return nil, err
				}
				got, err := m.GetBackground(ctx, sig)
				if err != nil {
					return nil, err
				}
				return &background{Sig: got.Sig, Pending: got.Pending, Question: got.Question}, nil
			},
		},
	}
}

// decodeBackground decodes the object of create background strictly and
// checks it like a line of create row (cli.CheckRows). It returns the rows
// and their width.
func decodeBackground(raw []byte) (model.Background, int, error) {
	var q struct {
		Tokens []int32   `json:"tokens"`
		Rows   []float32 `json:"rows"`
	}
	if err := cli.DecodeJSON(raw, &q); err != nil {
		return model.Background{}, 0, fmt.Errorf("want {\"tokens\": [...], \"rows\": [...]}: %w", err)
	}
	d, err := cli.CheckRows(q.Tokens, q.Rows)
	return model.Background{Tokens: q.Tokens, Rows: q.Rows}, d, err
}

// background is the background rows of a signature as create and get
// background print them: create fills how many tokens of which width it
// stored.
type background struct {
	Sig      string `json:"sig"`
	Tokens   int    `json:"tokens,omitempty"`
	Width    int    `json:"width,omitempty"`
	Pending  bool   `json:"pending"`
	Question string `json:"question,omitempty"`
}

// String says what was stored, or whether the rows are missing.
func (b *background) String() string {
	switch {
	case b.Tokens > 0:
		return fmt.Sprintf("Stored the background rows (%d tokens of width %d) under %s.", b.Tokens, b.Width, b.Sig)
	case b.Pending:
		return fmt.Sprintf("The background rows of %s are missing: the model reads %q like a question ('%s create background' hands them in).", b.Sig, b.Question, cli.Self)
	}
	return fmt.Sprintf("The background rows of %s are handed in.", b.Sig)
}

// Keys is the signature.
func (b *background) Keys() []string { return []string{b.Sig} }
