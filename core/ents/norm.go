// Package ents derives the entities of the lazy query-time graph from
// documents: atoms (the units a model reads and a window is built from),
// deterministic entities from the miner's grammars (headings, code symbols) and
// the normalization that turns a spelling into an entity key. All running text
// is free text: a statute is read like any other document. It contains no model
// and no catalog access; graph/ stores and aggregates what it returns
// (plans/lazy-query-time-graph.md, section 2).
package ents

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Version identifies the atomizer and the key rules: a change re-derives every
// document (it is part of the pipeline version stored with each mention set).
// v3: Fold treats bytes that are not UTF-8 as separators.
const Version = "ents-v3"

// Key classes (the part of a key before the first colon).
const (
	classConcept = "c"   // a spelling found in running text (model)
	ClassSection = "sec" // a heading, named by its title path
	classSymbol  = "sym" // a declared code symbol
)

// umlauts spells out the German umlauts and ß, so both spellings of a word are one key.
var umlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss")

// articles are the leading words ConceptName drops.
var articles = map[string]bool{
	"der": true, "die": true, "das": true, "den": true, "dem": true, "des": true,
	"ein": true, "eine": true, "einen": true, "einem": true, "einer": true, "eines": true,
	"the": true, "a": true, "an": true,
}

// Fold is the lemma-free normal form of a spelling: Unicode NFKC, lower case,
// umlauts spelled out (ä -> ae, ß -> ss) and other accents dropped, every
// punctuation run a single space. It never stems or splits compounds: "Kündigung"
// and "Kuendigung" are the same key, "Kündigungsschutz" and "Kündigung" are not.
// Bytes that are not UTF-8 separate words like punctuation; they are replaced
// before normalizing, which would otherwise leave the text next to them as it is.
func Fold(s string) string {
	s = strings.ToLower(norm.NFKC.String(strings.ToValidUTF8(s, " ")))
	s = umlauts.Replace(s)
	var b strings.Builder
	space := true
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
			// accent of a letter that is not a German umlaut
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '+' || r == '#' || r == '§':
			b.WriteRune(r)
			space = false
		default:
			if !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// conceptName folds a spelling found in running text and drops a leading
// article. It returns "" when the spelling cannot be an entity (too short, only
// digits, too many words).
func conceptName(raw string) string {
	f := Fold(raw)
	w := strings.Fields(f)
	if len(w) > 1 && articles[w[0]] {
		w = w[1:]
	}
	if len(w) == 0 || len(w) > 6 {
		return ""
	}
	f = strings.Join(w, " ")
	letters := 0
	for _, r := range f {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	if letters < 2 {
		return ""
	}
	return f
}

// ConceptKey is the key of a spelling found in running text ("" = no entity).
func ConceptKey(raw string) string {
	if n := conceptName(raw); n != "" {
		return classConcept + ":" + n
	}
	return ""
}

// sectionKey is the key of a heading: the folded titles from the top-level
// heading down to it ("sec:handbook > install > linux").
func sectionKey(titlePath string) string { return ClassSection + ":" + titlePath }

// SplitKey returns the class and the rest of a key.
func SplitKey(key string) (class, rest string) {
	class, rest, _ = strings.Cut(key, ":")
	return class, rest
}

// Aliases is the alias table of a catalog: exact key -> canonical key.
type Aliases map[string]string

// Canon returns the canonical key of key.
func (a Aliases) Canon(key string) string {
	if c, ok := a[key]; ok && c != key {
		return c
	}
	return key
}
