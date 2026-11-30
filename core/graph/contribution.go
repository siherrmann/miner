package graph

import (
	"sort"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/ents"
)

// entAcc is what one blob (or a sum of blobs) adds to the counters of one
// entity.
type entAcc struct {
	Name    string
	Atoms   int // windows containing the entity
	Blobs   int
	Score   float64
	Grammar int
	Types   map[string]int
}

// pairAcc is what a blob adds to one pair: windows in which both occur, and 1
// for the blob.
type pairAcc struct {
	Windows int
	Blobs   int
}

// contribution is everything one blob adds to the graph. It is a pure function
// of the mention set, the alias table and the parameters, so adding it and later
// subtracting the same value (computed again) is exact.
type contribution struct {
	Ents    map[string]*entAcc
	Pairs   map[[2]string]pairAcc
	Windows int
}

// winKey is one key of one window while a blob is folded: its best score, its
// grammar mentions and the type of its best mention.
type winKey struct {
	key     string
	score   float32
	gram    int
	typ     string
	name    string
	typBest float32
}

// contribute folds the mentions of one blob into counters. Mentions are grouped
// by window (a mention without window is a window of its own), the keys are
// canonicalized by the alias table, and every key counts once per window. The
// keys of a window form pairs, capped at maxKeys per window (highest score,
// then key).
func contribute(ms catalog.MentionSet, al ents.Aliases, maxKeys int) *contribution {
	c := &contribution{Ents: map[string]*entAcc{}, Pairs: map[[2]string]pairAcc{}}
	groups := map[int][]*winKey{}
	single := 0
	seenBlob := map[string]bool{}
	for _, m := range ms.Mentions {
		k := al.Canon(m.Key)
		w := m.Window
		if w < 0 {
			w = -1 - single // a private window per mention
			single++
		}
		var wk *winKey
		for _, x := range groups[w] {
			if x.key == k {
				wk = x
				break
			}
		}
		if wk == nil {
			wk = &winKey{key: k, name: m.Raw}
			groups[w] = append(groups[w], wk)
		}
		if m.Score > wk.score {
			wk.score = m.Score
		}
		if m.Origin == catalog.OriginGrammar {
			wk.gram++
		}
		if m.Score >= wk.typBest || wk.typ == "" {
			wk.typ, wk.typBest = m.Typ, m.Score
		}
	}
	wins := make([]int, 0, len(groups))
	for w := range groups {
		wins = append(wins, w)
	}
	sort.Ints(wins)
	pairCnt := map[[2]string]int{}
	for _, w := range wins {
		g := groups[w]
		c.Windows++
		for _, wk := range g {
			a := c.Ents[wk.key]
			if a == nil {
				a = &entAcc{Name: wk.name, Types: map[string]int{}}
				c.Ents[wk.key] = a
			}
			a.Atoms++
			a.Score += float64(wk.score)
			a.Grammar += wk.gram
			if wk.typ != "" {
				a.Types[wk.typ]++
			}
			if !seenBlob[wk.key] {
				seenBlob[wk.key] = true
				a.Blobs++
			}
		}
		if len(g) < 2 {
			continue
		}
		sort.Slice(g, func(i, j int) bool {
			if g[i].score != g[j].score {
				return g[i].score > g[j].score
			}
			return g[i].key < g[j].key
		})
		if maxKeys > 0 && len(g) > maxKeys {
			g = g[:maxKeys]
		}
		for i := 0; i < len(g); i++ {
			for j := i + 1; j < len(g); j++ {
				a, b := g[i].key, g[j].key
				if a == b {
					continue
				}
				if a > b {
					a, b = b, a
				}
				pairCnt[[2]string{a, b}]++
			}
		}
	}
	for p, n := range pairCnt {
		c.Pairs[p] = pairAcc{Windows: n, Blobs: 1}
	}
	return c
}

// zero reports whether the accumulated change is no change at all.
func (a *entAcc) zero() bool {
	if a.Atoms != 0 || a.Blobs != 0 || a.Grammar != 0 || a.Score > 1e-9 || a.Score < -1e-9 {
		return false
	}
	for _, n := range a.Types {
		if n != 0 {
			return false
		}
	}
	return true
}
