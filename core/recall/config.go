package recall

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/knowledge"
	"github.com/siherrmann/miner/core/rowstore"
	"github.com/siherrmann/miner/model"
)

// The facets of the workspace the selection keeps (catalog meta keys).
const (
	metaConfig = "recall"       // the configured signature and scope (Config)
	metaCloud  = "recall/cloud" // the built cloud (meta)
	metaBg     = "recall/bg/"   // + rowstore.Name(sig): the blob of the background rows of a signature
)

// ErrNoBackground is returned by Build when the rows of the background question are not handed in for the signature (CreateBackground).
var ErrNoBackground = errors.New("recall: the rows of the background question are not handed in (get background, create background)")

// Config is what Configure stores: the one signature and scope of the workspace whose cloud the index run keeps. One, because a workspace is
// read by one model at a time (the application's active one); a new signature replaces the old, and the index builds its cloud instead.
type Config struct {
	Sig   string          `json:"sig"`
	Scope model.RowFilter `json:"scope"`
}

// scopeKey is the canonical form of a scope: equal scopes have equal keys whether a list is empty or nil.
func scopeKey(o model.RowFilter) string {
	if len(o.SkipExt) == 0 {
		o.SkipExt = nil
	}
	if len(o.SkipPrefix) == 0 {
		o.SkipPrefix = nil
	}
	b, err := json.Marshal(o)
	if err != nil {
		panic(err) // a struct of strings and bools always marshals
	}
	return string(b)
}

// UpdateRecall makes sig and scope the rows the index run keeps a cloud of (core/index builds it once the rows of every atom of the scope and
// the background rows are handed in). The change is journaled; the same configuration again changes nothing.
func UpdateRecall(ctx context.Context, ws *knowledge.Workspace, sig string, scope model.RowFilter) error {
	if sig == "" {
		return fmt.Errorf("recall: empty signature: %w", errInvalid)
	}
	val, err := json.Marshal(Config{Sig: sig, Scope: scope})
	if err != nil {
		return fmt.Errorf("recall: %w", err)
	}
	if old, ok, err := configured(ctx, ws); err != nil {
		return err
	} else if ok && old.Sig == sig && scopeKey(old.Scope) == scopeKey(scope) {
		return nil
	}
	return ws.Cat.Tx(ctx, func(tx *catalog.Tx) error {
		if err := catalog.PutMeta(tx, ws.RootID, metaConfig, string(val)); err != nil {
			return err
		}
		_, err := tx.AppendEvent(catalog.Event{Root: ws.RootID, Actor: ws.Actor, Op: "recall", Payload: string(val)})
		return err
	})
}

// GetRecall is the configured signature and scope and the State of their cloud: what is handed in, what is missing and whether the stored
// cloud is current (ok false: nothing is configured).
func GetRecall(ctx context.Context, ws *knowledge.Workspace) (cfg Config, st State, ok bool, err error) {
	if cfg, ok, err = configured(ctx, ws); err != nil || !ok {
		return cfg, st, ok, err
	}
	st, err = status(ctx, ws, cfg.Sig, cfg.Scope)
	return cfg, st, ok, err
}

// configured is the configured signature and scope (ok false: nothing is configured).
func configured(ctx context.Context, ws *knowledge.Workspace) (cfg Config, ok bool, err error) {
	var raw string
	if err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		raw, err = catalog.GetMeta(tx, ws.RootID, metaConfig)
		return err
	}); err != nil || raw == "" {
		return cfg, false, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, false, fmt.Errorf("recall: the configuration: %w", err)
	}
	return cfg, true, nil
}

// backgroundRows are the rows of the background question as CreateBackground stores them (a blob).
type backgroundRows struct {
	Version string
	Tokens  []int32
	Rows    []float32
}

// decodeBackground reads the background rows of a blob and checks that they are whole rows of one width; the width is returned.
func decodeBackground(b []byte) (*backgroundRows, int, error) {
	var bg backgroundRows
	if err := gob.NewDecoder(bytes.NewReader(b)).Decode(&bg); err != nil {
		return nil, 0, fmt.Errorf("recall: background rows: %w", err)
	}
	if bg.Version != version {
		return nil, 0, fmt.Errorf("recall: background rows of version %q, this binary reads %q: %w", bg.Version, version, errInvalid)
	}
	d, err := width(bg.Tokens, bg.Rows)
	return &bg, d, err
}

// width is the width of the rows of a text (len(rows) / len(tokens)), checked: at least one row, whole rows, at most maxD.
func width(tokens []int32, rows []float32) (int, error) {
	if len(tokens) == 0 || len(rows) == 0 || len(rows)%len(tokens) != 0 || len(rows)/len(tokens) > maxD {
		return 0, fmt.Errorf("recall: %d floats for %d tokens: %w", len(rows), len(tokens), errInvalid)
	}
	return len(rows) / len(tokens), nil
}

// backgroundHash is the blob of the background rows of sig ("" when there is none).
func backgroundHash(ctx context.Context, ws *knowledge.Workspace, sig string) (string, error) {
	var h string
	err := ws.Cat.View(ctx, func(tx *catalog.Tx) error {
		var err error
		h, err = catalog.GetMeta(tx, ws.RootID, metaBg+rowstore.Name(sig))
		return err
	})
	return h, err
}

// GetBackground reports whether the rows of the background question (the text Background, read by the model of sig like a question) are
// still to be handed in.
func GetBackground(ctx context.Context, ws *knowledge.Workspace, sig string) (bool, error) {
	h, err := backgroundHash(ctx, ws, sig)
	return h == "", err
}

// CreateBackground stores the rows of the background question for sig: what the model read out of the text Background, laid out like a
// question's rows (see the package doc). Rows stored before are replaced.
func CreateBackground(ctx context.Context, ws *knowledge.Workspace, sig string, tokens []int32, rows []float32) error {
	if sig == "" {
		return fmt.Errorf("recall: empty signature: %w", errInvalid)
	}
	if _, err := width(tokens, rows); err != nil {
		return err
	}
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(backgroundRows{Version: version, Tokens: tokens, Rows: rows}); err != nil {
		return fmt.Errorf("recall: background rows: %w", err)
	}
	h, err := ws.Blobs.Put(ctx, b.Bytes())
	if err != nil {
		return err
	}
	old, err := backgroundHash(ctx, ws, sig)
	if err != nil {
		return err
	}
	if err := ws.Cat.Tx(ctx, func(tx *catalog.Tx) error { return catalog.PutMeta(tx, ws.RootID, metaBg+rowstore.Name(sig), h) }); err != nil {
		return err
	}
	if old != "" && old != h {
		return ws.Blobs.Delete(ctx, old)
	}
	return nil
}

// background reads the background rows of sig and their blob hash; ErrNoBackground when there are none.
func background(ctx context.Context, ws *knowledge.Workspace, sig string) (rows []float32, d int, hash string, err error) {
	if hash, err = backgroundHash(ctx, ws, sig); err != nil {
		return nil, 0, "", err
	}
	if hash == "" {
		return nil, 0, "", ErrNoBackground
	}
	raw, err := ws.Blobs.Get(ctx, hash)
	if err != nil {
		return nil, 0, "", fmt.Errorf("recall: background rows: %w", err)
	}
	bg, d, err := decodeBackground(raw)
	if err != nil {
		return nil, 0, "", err
	}
	return bg.Rows, d, hash, nil
}
