package ents

// Span is one entity a model found in a text: byte offsets into that text, the
// label and the probability. The miner runs no model: spans come from outside
// (core/feed.CreateEntity) and are woven into the graph by the graph build.
type Span struct {
	Start, End int
	Label      string
	Score      float32
}
