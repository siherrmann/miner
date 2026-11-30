package ents

import (
	"sort"
	"strings"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/parser"
)

// Doc is what the deterministic part of the pipeline derives from one document
// version: its atoms (the input of the model), the entities the grammar names
// exactly.
type Doc struct {
	Atoms   []Atom
	Grammar []catalog.Mention
	// Chunks are the units retrieval reads when they are not the atoms (source code:
	// declarations; the atoms of code are its comments). Empty: the atoms.
	Chunks []catalog.AtomRef
	// Edges are the exact relations the parser found (containment, calls,
	// imports, declarations): their own channel, not part of co-occurrence.
	Edges []catalog.Edge
}

// lineEnd returns the offset of the line break that ends the line holding from (len(text) on the last line).
func lineEnd(text string, from int) int {
	if i := strings.IndexByte(text[from:], '\n'); i >= 0 {
		return from + i
	}
	return len(text)
}

// atomAt returns the atom containing byte offset off, or the first atom that
// starts inside [off, limit), or -1.
func atomAt(atoms []Atom, off, limit int) int {
	i := sort.Search(len(atoms), func(i int) bool { return atoms[i].End > off })
	if i < len(atoms) && atoms[i].Start < limit {
		return i
	}
	return -1
}

// FromOutline derives atoms and grammar entities from a parsed outline document.
// The entities are exact: every heading is a section entity keyed by its title
// path, and the heading hierarchy is the document's containment edges. Everything
// else is free text for the atoms and the model.
func FromOutline(g *parser.OutlineGrammar, text string, out *parser.OutlineDoc) Doc {
	d := Doc{Atoms: atomizeOutline(g, text, out)}
	// heading title paths, folded
	paths := make([]string, len(out.Sections))
	for i, s := range out.Sections {
		p := Fold(s.Title)
		if s.Parent >= 0 && paths[s.Parent] != "" {
			p = paths[s.Parent] + " > " + p
		}
		paths[i] = p
	}
	headKey := make([]string, len(out.Sections)) // entity key of every heading section ("" = none)
	for _, s := range out.Sections {
		if paths[s.ID] == "" {
			continue
		}
		m := catalog.Mention{Atom: -1, Window: -1, Start: s.Start, End: lineEnd(text, s.Start), Raw: s.Title, Score: 1, Origin: catalog.OriginGrammar,
			Key: sectionKey(paths[s.ID]), Typ: "heading"}
		headKey[s.ID] = m.Key
		parentKey := ""
		for p := s.Parent; p >= 0; p = out.Sections[p].Parent {
			if headKey[p] != "" {
				parentKey = headKey[p]
				break
			}
		}
		// a top-level heading has no parent: the edge from "" still carries its span
		d.Edges = append(d.Edges, catalog.Edge{Typ: catalog.EdgeContains, Src: parentKey, Dst: m.Key, Start: s.Start, End: s.End})
		if k := atomAt(d.Atoms, s.Start, s.End); k >= 0 {
			m.Atom, m.Window = k, d.Atoms[k].Window
		}
		d.Grammar = append(d.Grammar, m)
	}
	sortMentions(d.Grammar)
	return d
}

// sortMentions orders mentions by start and then key, so a derived mention set is the same on every run.
func sortMentions(ms []catalog.Mention) {
	sort.SliceStable(ms, func(i, j int) bool {
		if ms[i].Start != ms[j].Start {
			return ms[i].Start < ms[j].Start
		}
		return ms[i].Key < ms[j].Key
	})
}
