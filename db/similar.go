package db

import (
	"sort"
	"strings"
)

// SimilarName is the names of up to limit declarations of the graph (of the
// node type kind, "" for any) that are close to name, closest first. A name is
// close when it is the same ignoring case, when one contains the other, or
// when it is a few typos away. It is what a failed lookup offers instead of
// only saying the name is unknown: the caller is mostly an agent, and a near
// miss it can retype is worth more than a second search.
func (db *DB) SimilarName(name, kind string, limit int) []string {
	name = strings.TrimSpace(name)
	if name == "" || limit <= 0 {
		return nil
	}
	db.hydrateAllNodes()
	lower := strings.ToLower(name)
	type scored struct {
		text  string
		score int
	}
	var found []scored
	for n, nodes := range db.nodes {
		if len(nodes) == 0 || nodes[0].Type == "variable" || nodes[0].Type == "import" || (kind != "" && nodes[0].Type != kind) {
			continue
		}
		ln := strings.ToLower(n)
		score := -1
		switch {
		case ln == lower:
			score = 0
		case strings.Contains(ln, lower) || strings.Contains(lower, ln):
			score = 1 + abs(len(ln)-len(lower))
		default:
			if d := editDistance(ln, lower); d <= max(2, len(lower)/4) {
				score = 100 + d
			}
		}
		if score < 0 {
			continue
		}
		found = append(found, scored{n, score})
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].score != found[j].score {
			return found[i].score < found[j].score
		}
		return found[i].text < found[j].text
	})
	// limit may be math.MaxInt (no limit): the slice is sized by what was found.
	out := make([]string, 0, min(limit, len(found)))
	for i := 0; i < len(found) && i < limit; i++ {
		out = append(out, found[i].text)
	}
	return out
}

// abs is the absolute value of n.
func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// editDistance is the Levenshtein distance of a and b.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
