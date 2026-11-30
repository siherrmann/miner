package feed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/model"
)

// Span is one entity an extractor found in an atom: byte offsets [Start, End) into the text the atom was handed out with (model.Atom.Text of ListEntity), the label and the
// probability.
type Span = ents.Span

// AtomEntities are the spans of one atom (none is a valid answer: the atom was read and holds no entity).
type AtomEntities struct {
	Hash  string
	Spans []Span
}

const (
	// metaEnt is the meta key that holds the signature of the extractor in use.
	metaEnt = "feed/ent"
	// wantPrefix: rows `want/<blob hash>/<atom hash>` in the atom table list the atoms a blob's mention set was published without entities (the view is the text the extractor reads). They
	// are written by the graph build, answered by ListEntity and dropped with the blob's mention set.
	wantPrefix = "want/"
)

// CachePrefix keys the entity cache of one extractor signature: the atomizer version and the signature.
func CachePrefix(sig string) string {
	h := sha256.Sum256([]byte(ents.Version + "|" + sig))
	return hex.EncodeToString(h[:6]) + "/"
}

// cachedSpan is a Span as the entity cache stores it, with short JSON keys because there is one per entity of every atom.
type cachedSpan struct {
	S int     `json:"s"`
	E int     `json:"e"`
	L string  `json:"l"`
	C float32 `json:"c"`
}

// GetEntity returns the signature of the extractor whose entities the graph build uses ("" = none: grammar entities only).
func GetEntity(ctx context.Context, ws *knowledge.Workspace) (string, error) {
	sig := ""
	err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		sig, err = catalog.GetMeta(tx, ws.RootID, metaEnt)
		return err
	})
	return sig, err
}

// UpdateEntity names the extractor whose entities the graph build uses from now on. A signature other than the current one makes the next `index` read every document again
// (from the cache of that signature, so only the atoms it has no entities for are pending afterwards). "" switches back to grammar entities only.
func UpdateEntity(ctx context.Context, ws *knowledge.Workspace, sig string) error {
	return ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		if sig == "" {
			return tx.DeleteRow(ws.RootID, catalog.TableMeta, metaEnt)
		}
		return catalog.PutMeta(tx, ws.RootID, metaEnt, sig)
	})
}

// LookupSpans returns, for the hashes that the entity cache of the signature holds, their spans (an atom without entities has an empty list).
func LookupSpans(tx *catalog.Tx, root, sig string, hashes []string) (map[string][]Span, error) {
	out := map[string][]Span{}
	pre := CachePrefix(sig)
	for _, h := range hashes {
		raw, err := tx.GetRow(root, catalog.TableAtom, pre+h)
		if errors.Is(err, catalog.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("feed: entities of atom %s: %w", h, err)
		}
		var cs []cachedSpan
		if json.Unmarshal(raw, &cs) != nil {
			continue // a cache row that does not decode is no answer: the atom is pending and read again
		}
		sp := make([]Span, 0, len(cs))
		for _, c := range cs {
			sp = append(sp, Span{Start: c.S, End: c.E, Label: c.L, Score: c.C})
		}
		out[h] = sp
	}
	return out, nil
}

// StoreSpans writes the spans of atoms into the entity cache of the signature.
func StoreSpans(tx *catalog.Tx, root, sig string, spans map[string][]Span) error {
	pre := CachePrefix(sig)
	for h, sp := range spans {
		cs := make([]cachedSpan, 0, len(sp))
		for _, s := range sp {
			cs = append(cs, cachedSpan{S: s.Start, E: s.End, L: s.Label, C: s.Score})
		}
		raw, err := json.Marshal(cs)
		if err != nil {
			return fmt.Errorf("feed: entities of atom %s: %w", h, err)
		}
		if err := tx.PutRow(root, catalog.TableAtom, pre+h, raw); err != nil {
			return err
		}
	}
	return nil
}

// CreateEntity stores the spans the extractor of the signature found and makes it the extractor of the workspace (UpdateEntity). The next `index` weaves them into the graph.
func CreateEntity(ctx context.Context, ws *knowledge.Workspace, sig string, items []AtomEntities) (int, error) {
	if sig == "" {
		return 0, fmt.Errorf("feed: entities need the signature of their extractor")
	}
	for _, it := range items {
		for _, s := range it.Spans {
			if s.Start < 0 || s.End <= s.Start {
				return 0, fmt.Errorf("feed: atom %s: span [%d,%d) is empty or negative", it.Hash, s.Start, s.End)
			}
			if f := float64(s.Score); math.IsNaN(f) || math.IsInf(f, 0) {
				return 0, fmt.Errorf("feed: atom %s: span [%d,%d) has the score %v", it.Hash, s.Start, s.End, s.Score)
			}
		}
	}
	err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		m := make(map[string][]Span, len(items))
		for _, it := range items {
			m[it.Hash] = it.Spans
		}
		if err := StoreSpans(tx, ws.RootID, sig, m); err != nil {
			return err
		}
		return catalog.PutMeta(tx, ws.RootID, metaEnt, sig)
	})
	if err != nil {
		return 0, err
	}
	return len(items), nil
}

// StoreWanted replaces the list of atoms (hash -> view) that the mention set of blob was published without entities. path is the catalog path the document was read from.
func StoreWanted(tx *catalog.Tx, root, blob, path string, views map[string]string) error {
	if err := DropWanted(tx, root, blob); err != nil {
		return err
	}
	for h, v := range views {
		raw, err := json.Marshal(wantRow{P: path, V: v})
		if err != nil {
			return fmt.Errorf("feed: open atom %s of %s: %w", h, path, err)
		}
		if err := tx.PutRow(root, catalog.TableAtom, wantPrefix+blob+"/"+h, raw); err != nil {
			return err
		}
	}
	return nil
}

// DropWanted removes the list of open atoms of a blob.
func DropWanted(tx *catalog.Tx, root, blob string) error {
	_, err := tx.DeleteRows(root, catalog.TableAtom, wantPrefix+blob+"/")
	return err
}

// wantRow is one open atom as StoreWanted keeps it: the path it was read from and its view.
type wantRow struct {
	P string `json:"p"`
	V string `json:"v"`
}

// ListEntity lists the atoms the entity extractor of the signature has not read yet -- the atoms of the folders at level ents and above that the last `index` found without
// entities -- with the text the extractor reads. o.Sig must be the signature that is in use (UpdateEntity / CreateEntity): another one fails with ErrSigChanged, because the open atoms
// are only known for the signature the documents were last read with.
func ListEntity(ctx context.Context, ws *knowledge.Workspace, o model.EntityFilter) ([]model.Atom, error) {
	sig := o.Sig
	cur, err := GetEntity(ctx, ws)
	if err != nil {
		return nil, err
	}
	if cur != sig {
		return nil, fmt.Errorf("feed: the entities in use are of %q, these are of %q: call UpdateEntity first and run `index` so the open atoms are known: %w", cur, sig, ErrSigChanged)
	}
	var out []model.Atom
	seen := map[string]bool{}
	after := ""
	for {
		var rows []catalog.Row
		err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
			var err error
			rows, err = tx.ScanRows(ws.RootID, catalog.TableAtom, catalog.RowFilter{Prefix: wantPrefix, After: after, Limit: 2048})
			if err != nil {
				return err
			}
			hs := make([]string, 0, len(rows))
			for _, r := range rows {
				hs = append(hs, r.Key[strings.LastIndexByte(r.Key, '/')+1:])
			}
			have, err := LookupSpans(tx, ws.RootID, sig, hs)
			if err != nil {
				return err
			}
			for i, r := range rows {
				h := hs[i]
				if _, done := have[h]; done || seen[h] {
					continue
				}
				seen[h] = true
				var w wantRow
				if json.Unmarshal(r.Val, &w) != nil {
					continue // a row that does not decode lists nothing; the next index writes it again
				}
				out = append(out, model.Atom{Hash: h, Text: w.V, Path: w.P, Test: IsTestFile(w.P)})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if o.Limit > 0 && len(out) >= o.Limit {
			return out[:o.Limit], nil
		}
		if len(rows) < 2048 {
			return out, nil
		}
		after = rows[len(rows)-1].Key
	}
}

// IsWanted reports whether an atom-table key is a list of open atoms (StoreWanted) and not a cache row.
func IsWanted(key string) bool { return strings.HasPrefix(key, wantPrefix) }
