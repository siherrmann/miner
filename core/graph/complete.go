package graph

import (
	"context"
	"fmt"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
)

// grammarVersion is the version of a set that holds the grammar entities only
// (level struct).
func (p *Publisher) grammarVersion() string {
	return (&Publisher{}).version()
}

// stored returns the version of the mention set of a blob ("" if none): the
// small version row written with the set, so asking costs no decoding of it.
func (p *Publisher) stored(ctx context.Context, scope, blob string) string {
	v := ""
	_ = p.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		v, _ = catalog.GetMeta(tx, scope, metaVerPfx+blob)
		return nil
	})
	return v
}

// compatible reports whether a stored version was derived with this publisher's
// atomizer, whatever model (or none) it holds: such a set can
// be re-derived to this publisher's level from itself, without a parse.
func (p *Publisher) compatible(version string) bool {
	return strings.HasPrefix(version, ents.Version+"|")
}

// rederivable reports whether the blob has a stored set of another version than
// this publisher's that Complete can turn into this publisher's: the document
// needs no parse (raising the level adds the model's entities, lowering drops
// them, a new model replaces them).
func (p *Publisher) rederivable(ctx context.Context, scope, blob string) bool {
	v := p.stored(ctx, scope, blob)
	return v != "" && v != p.version() && p.compatible(v)
}

// complete re-derives the mention sets of outline documents from their stored
// sets at this publisher's level (the atoms are ranges of the blob and their
// view is the range with line breaks blanked). Nothing is parsed again: atoms,
// windows, grammar mentions and exact edges come from the stored set; the
// model's entities are read again (or taken from the atom cache) when the
// publisher has a model and dropped when it has none.
func (p *Publisher) complete(ctx context.Context, scope string, docs []Doc, read func(context.Context, Doc) ([]byte, error)) error {
	eds := make([]EntityDoc, 0, len(docs))
	for _, d := range docs {
		var ms catalog.MentionSet
		if err := p.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
			var err error
			ms, err = catalog.GetMentions(tx, scope, d.Blob)
			return err
		}); err != nil {
			return fmt.Errorf("graph: complete %s: %w", d.Path, err)
		}
		data, err := read(ctx, d)
		if err != nil {
			return fmt.Errorf("graph: complete %s: %w", d.Path, err)
		}
		text := string(data)
		var ed ents.Doc
		for k, a := range ms.Atoms {
			if a.Start < 0 || a.End > len(text) || a.Start >= a.End {
				return fmt.Errorf("graph: complete %s: atom %d outside the blob", d.Path, k)
			}
			v := ents.ViewOf(text[a.Start:a.End])
			if h := ents.HashView(v); h != a.Hash {
				return fmt.Errorf("graph: complete %s: atom %d does not hash to its stored hash", d.Path, k)
			}
			ed.Atoms = append(ed.Atoms, ents.Atom{K: k, Start: a.Start, End: a.End, View: v, Hash: a.Hash, Window: a.Win, Section: -1})
		}
		for _, m := range ms.Mentions {
			if m.Origin == catalog.OriginGrammar {
				ed.Grammar = append(ed.Grammar, m)
			}
		}
		ed.Chunks, ed.Edges = ms.Chunks, ms.Edges
		eds = append(eds, EntityDoc{Doc: d, Ents: ed})
	}
	return p.PublishEntities(ctx, scope, eds)
}
