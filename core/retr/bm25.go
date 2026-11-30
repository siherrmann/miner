package retr

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/siherrmann/miner/core/ents"
)

// Tokens splits a text into lexical tokens: the folded words (ents.Fold: lower
// case, umlauts spelled out) and, for a word written in camelCase or with
// underscores, its parts as well (a question about "top k batch" finds
// GPUTopKBatch). Query and chunks use the same function.
func Tokens(s string) []string {
	var out []string
	for _, raw := range splitWords(s) {
		f := ents.Fold(raw)
		if f == "" {
			continue
		}
		out = append(out, strings.Fields(f)...)
		if parts := identParts(raw); len(parts) > 1 {
			out = append(out, parts...)
		}
	}
	return out
}

// splitWords cuts s at everything that is neither a letter, a digit, '_' nor '§' (a symbol that belongs to a word, like '+' and '#' in ents.Fold).
func splitWords(s string) []string {
	var out []string
	start := -1
	for i, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '§' {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			out = append(out, s[start:i])
			start = -1
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}

// identParts splits an identifier at underscores and case changes
// ("GPUTopKBatch" -> gpu top k batch); parts shorter than 2 letters are dropped.
func identParts(w string) []string {
	if !strings.Contains(w, "_") && !hasInnerUpper(w) {
		return nil
	}
	var parts []string
	var cur []rune
	rs := []rune(w)
	flush := func() {
		if len(cur) >= 2 {
			parts = append(parts, ents.Fold(string(cur)))
		}
		cur = cur[:0]
	}
	for i, r := range rs {
		switch {
		case r == '_':
			flush()
			continue
		case unicode.IsUpper(r) && len(cur) > 0:
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return parts
}

// hasInnerUpper reports whether w has an upper case letter after its first rune.
func hasInnerUpper(w string) bool {
	first := true
	for _, r := range w {
		if !first && unicode.IsUpper(r) {
			return true
		}
		first = false
	}
	return false
}

// lexical is the BM25 view of an index.
type lexical struct {
	d      *Data
	avgLen float64
	idf    []float32
	term   map[string]int
}

const (
	bm25K1 = 1.2
	bm25B  = 0.75
	// a term in more than this share of the chunks says nothing
	bm25MaxDF = 0.5
)

// newLexical builds the BM25 view of d: the average chunk length, the term index
// and the inverse document frequency of every term.
func newLexical(d *Data) *lexical {
	l := &lexical{d: d, term: make(map[string]int, len(d.Terms))}
	var tot float64
	for _, n := range d.DocLen {
		tot += float64(n)
	}
	if len(d.DocLen) > 0 {
		l.avgLen = tot / float64(len(d.DocLen))
	}
	l.idf = make([]float32, len(d.Terms))
	n := float64(len(d.Chunks))
	for i, t := range d.Terms {
		l.term[t] = i
		df := float64(d.PostOff[i+1] - d.PostOff[i])
		l.idf[i] = float32(math.Log(1 + (n-df+0.5)/(df+0.5)))
	}
	return l
}

// Hit is a chunk with a score.
type Hit struct {
	Chunk int
	Score float32
}

// score returns the BM25 score of every chunk that shares a term with the
// query (sparse: chunk -> score). Postings are sparse sums, the one retrieval
// step that is not a device operation.
func (l *lexical) score(q string) map[int]float32 {
	seen := map[string]bool{}
	acc := map[int]float32{}
	for _, t := range Tokens(q) {
		if seen[t] {
			continue
		}
		seen[t] = true
		i, ok := l.term[t]
		if !ok {
			continue
		}
		lo, hi := l.d.PostOff[i], l.d.PostOff[i+1]
		if float64(hi-lo) > bm25MaxDF*float64(len(l.d.Chunks)) {
			continue
		}
		for k := lo; k < hi; k++ {
			c := l.d.PostChunk[k]
			tf := float64(l.d.PostTF[k])
			dl := float64(l.d.DocLen[c])
			acc[int(c)] += l.idf[i] * float32(tf*(bm25K1+1)/(tf+bm25K1*(1-bm25B+bm25B*dl/l.avgLen)))
		}
	}
	return acc
}

// top returns the k best chunks of a sparse score map, best first (ties by chunk).
func top(m map[int]float32, k int) []Hit {
	hs := make([]Hit, 0, len(m))
	for c, s := range m {
		hs = append(hs, Hit{c, s})
	}
	sort.Slice(hs, func(i, j int) bool {
		if hs[i].Score != hs[j].Score {
			return hs[i].Score > hs[j].Score
		}
		return hs[i].Chunk < hs[j].Chunk
	})
	if len(hs) > k {
		hs = hs[:k]
	}
	return hs
}
