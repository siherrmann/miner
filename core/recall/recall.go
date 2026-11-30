// Package recall is the curve selection over the token rows of a scope: the miner's own, no model. The rows a model read out of every atom
// (core/feed: CreateRow) are indexed once as a point cloud -- centred, normalised, kept as halves, with their hubness, their score against a
// topic-free background question and e-means clusters -- and a question, handed in as its own rows, selects the atoms whose rows lie closest to
// it. It is an exact port of the GPU kernels it came from (modelrunner's knowledge/curves): the same steps, constants, seeds and roundings, every
// sum in the same order, so a selection is the same bits.
//
//	Configure          the signature and the scope the index run keeps a cloud of
//	GetBackground  whether the rows of the background question (Background) are still missing
//	CreateBackground      store them
//	Build              build the cloud (core/index runs it when its inputs changed)
//	Search             the atoms selected for a question, best first
//
// The rows of a question and of the background come from the model exactly like the rows of the atoms: the application has the model read the
// text and hands the rows in. Row layout: [n x D] float32, D the width of the atoms' rows, the first token of the text dropped (the rows of
// positions 1..len-1, as feed.CreateRow takes them). A long question is cut by the caller, keeping its end (the last 767 tokens after the first:
// 768 at most), since a question that carries the conversation before it ends with what is asked now.
package recall

import (
	"errors"

	"github.com/siherrmann/miner/model"
)

// Background is the topic-free question whose score of a row is subtracted from every question's: what every text answers says nothing about
// one.
const Background = "Was steht in diesem Text?"

// version names the algorithm and the layout of the persisted cloud; every change raises it, and a cloud of another version is built again.
//
//	recall-v1  the port of modelrunner's knowledge/curves
const version = "recall-v1"

// errInvalid marks input that does not fit: rows of another width, an empty question, a malformed object.
var errInvalid = errors.New("recall: invalid")

// Question is what the model read out of a question: Tokens[i] is the token of row i, Rows holds len(Tokens) rows of the width of the atoms' rows
// (see the package doc for the layout).
type Question struct {
	Tokens []int32   `json:"tokens"`
	Rows   []float32 `json:"rows"`
}

// Hit is one selected atom and the score of its unit (the mean of its 3 best rows).
type Hit struct {
	Atom  model.RowAtom `json:"atom"`
	Score float32       `json:"score"`
}
