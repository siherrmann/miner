package parser

import (
	"errors"
	"fmt"
	"strings"
)

// loadOutlines compiles outline grammars and registers them for their
// extensions; one with Extends waits until its base is compiled, and a base
// that never comes is an error.
func (e *Engine) loadOutlines(texts []string) error {
	pending := texts
	for len(pending) > 0 {
		var next []string
		progress := false
		for _, t := range pending {
			g, err := ParseOutlineGrammar(t, func(ext string) (*OutlineGrammar, bool) {
				b, ok := e.Outlines[ext]
				return b, ok
			})
			if err != nil {
				if errors.Is(err, errUnknownBase) {
					next = append(next, t)
					continue
				}
				return fmt.Errorf("outline grammar: %w", err)
			}
			progress = true
			for _, ext := range g.Exts {
				e.Outlines[ext] = g
			}
		}
		if !progress {
			return fmt.Errorf("outline grammar: unresolvable Extends")
		}
		pending = next
	}
	return nil
}

// OutlineFor returns the outline grammar for a file name: the one with the
// longest matching extension.
func (e *Engine) OutlineFor(name string) (*OutlineGrammar, bool) {
	var best *OutlineGrammar
	bestLen := 0
	lower := strings.ToLower(name)
	for ext, g := range e.Outlines {
		if strings.HasSuffix(lower, ext) && len(ext) > bestLen {
			best, bestLen = g, len(ext)
		}
	}
	return best, best != nil
}

// plainOutline is the grammar of a text without a structure we know.
var plainOutline = &OutlineGrammar{Plain: true}

// OutlineOrPlain is OutlineFor, and for a file no outline grammar claims the plain grammar: the
// whole file is free text, cut into atoms like the running text of a document. The caller decides
// whether the bytes are text at all (ents.LooksText).
func (e *Engine) OutlineOrPlain(name string) *OutlineGrammar {
	if g, ok := e.OutlineFor(name); ok {
		return g
	}
	return plainOutline
}
