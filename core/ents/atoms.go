package ents

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"github.com/siherrmann/miner/parser"
)

// Atom size in estimated model tokens (plan 2.1: 70-130, W19 mean 90) and the
// estimate used for it: about 3.5 characters per token.
const (
	minTokens = 70
	maxTokens = 130

	minRunes = minTokens * 7 / 2
	maxRunes = maxTokens * 7 / 2
	// an atom shorter than this is merged into the next piece of its block, even when that
	// makes it longer than maxRunes: a short rest is not dropped and not an atom of its own
	tinyRunes = 60
	// atoms with fewer letters than this are not worth a model call
	minAtomRunes = 12
)

// windowBase numbers the windows: every atom is the window windowBase+K.
const windowBase = 1 << 24

// Atom is a contiguous byte range of a document that is read as one unit. Its
// View is the text a model sees: the same bytes with line breaks, tabs and (in
// code) comment markers replaced by spaces, so len(View) == End-Start and every
// offset in the view is an offset in the blob.
type Atom struct {
	K       int
	Start   int
	End     int
	View    string
	Hash    string
	Window  int // co-occurrence window (windowBase+K: the atom itself)
	Section int // enclosing section id, -1 if none
}

// HashView is the cache key of a view: the first 16 bytes of its SHA-256, hex.
func HashView(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:16])
}

// flatten replaces line breaks and tabs by spaces, keeping every offset.
func flatten(s string) string {
	if !strings.ContainsAny(s, "\r\n\t") {
		return s
	}
	b := []byte(s)
	for i, c := range b {
		if c == '\r' || c == '\n' || c == '\t' {
			b[i] = ' '
		}
	}
	return string(b)
}

// para is one paragraph of a block: its byte range and the section it is in.
type para struct{ start, end, sec int }

// atomizeOutline cuts an outline document (Markdown) into atoms. Headings,
// fenced code and front matter are barriers: an atom never crosses one, so a
// window never mixes two sections. Inside a block the paragraphs (blank-line
// separated) are packed to MinTokens..MaxTokens; a paragraph longer than
// MaxTokens is cut at sentence ends. Text that is not an atom: headings (they are
// entities of their own), front matter, fenced code and a block shorter than
// minAtomRunes letters.
func atomizeOutline(g *parser.OutlineGrammar, text string, doc *parser.OutlineDoc) []Atom {
	at := map[int]int{}
	for _, s := range doc.Sections {
		at[s.StartLine] = s.ID
	}

	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var atoms []Atom
	var paras []para
	var cur *para
	curSec := -1
	flushPara := func() {
		if cur != nil {
			paras = append(paras, *cur)
			cur = nil
		}
	}
	flushAtoms := func() {
		flushPara()
		atoms = packParas(atoms, text, paras)
		paras = nil
	}
	inFront, frontDone, inFence := false, g.FrontMatter == nil, false
	off := 0
	for i, raw := range lines {
		start := off
		off += len(raw)
		line := strings.TrimRight(raw, "\r\n")
		no := i + 1
		if !frontDone {
			if i == 0 && g.FrontMatter.MatchString(line) {
				inFront = true
				flushAtoms()
				continue
			}
			if inFront {
				if g.FrontMatter.MatchString(line) {
					inFront, frontDone = false, true
				}
				continue
			}
			frontDone = true
		}
		if t := strings.TrimSpace(line); !g.Plain && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")) {
			flushAtoms()
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if id, isHeading := at[no]; isHeading {
			flushAtoms()
			curSec = id
			continue
		}
		if strings.TrimSpace(line) == "" {
			flushPara()
			continue
		}
		if cur == nil {
			cur = &para{start: start, sec: curSec}
		}
		cur.end = start + len(line)
	}
	flushAtoms()
	for i := range atoms {
		atoms[i].K = i
		if atoms[i].Window < 0 {
			atoms[i].Window = windowBase + i
		}
	}
	return atoms
}

// packParas packs consecutive paragraphs of one block into atoms.
func packParas(out []Atom, text string, paras []para) []Atom {
	var cs, ce, crunes, csec int
	open := false
	flush := func() {
		if !open {
			return
		}
		if crunes >= minAtomRunes {
			v := flatten(text[cs:ce])
			out = append(out, Atom{Start: cs, End: ce, View: v, Hash: HashView(v), Window: -1, Section: csec})
		}
		open = false
	}
	for _, p := range paras {
		for _, pc := range splitPieces(text, p.start, p.end, maxRunes) {
			n := utf8.RuneCountInString(text[pc[0]:pc[1]])
			if open && crunes+n > maxRunes && crunes >= tinyRunes {
				flush()
			}
			if !open {
				cs, crunes, csec, open = pc[0], 0, p.sec, true
			}
			ce = pc[1]
			crunes += n
		}
	}
	flush()
	return out
}

// splitPieces cuts text[s:e] into pieces of at most max runes, preferably after
// a sentence end, else at a space, else at a rune boundary.
func splitPieces(text string, s, e, max int) [][2]int {
	if utf8.RuneCountInString(text[s:e]) <= max {
		return [][2]int{{s, e}}
	}
	var out [][2]int
	start := s
	for start < e {
		runes, lastSent, lastSpace := 0, -1, -1
		end := e
		i := start
		for i < e {
			r, w := utf8.DecodeRuneInString(text[i:e])
			if runes >= max {
				end = i
				switch {
				case lastSent > start && utf8.RuneCountInString(text[start:lastSent]) >= max*2/5:
					end = lastSent
				case lastSpace > start:
					end = lastSpace
				}
				break
			}
			runes++
			i += w
			switch r {
			case ' ', '\n', '\t':
				lastSpace = i
				if i-2 >= start && strings.ContainsRune(".?!;:", rune(text[i-2])) {
					lastSent = i
				}
			}
		}
		if i >= e && runes < max {
			end = e
		}
		out = append(out, [2]int{start, end})
		start = end
		for start < e && text[start] == ' ' {
			start++
		}
	}
	return out
}

// ViewOf is the view of a text range of a document in an outline format: the
// bytes with line breaks and tabs replaced by spaces (what a model reads and what
// the atom hash is computed from).
func ViewOf(s string) string { return flatten(s) }

// AtomWindow is the co-occurrence window of the K-th atom of a document (every atom is its own window).
// Atoms handed in from outside (core/ingest) use it, so they are indistinguishable from atoms the outline cut.
func AtomWindow(k int) int { return windowBase + k }
