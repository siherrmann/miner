package knowledge

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"
	"github.com/siherrmann/miner/store"
)

// Guard adapts a Workspace to the miner's Seals interface (miner/db): every
// mutating path of the miner asks it before touching a file, and the miner's
// seal commands set the seals through it. The paths it gets are store paths
// of the project, which are the catalog's paths.
type Guard struct {
	WS *Workspace
}

// NewGuard returns the guard of ws.
func NewGuard(ws *Workspace) *Guard { return &Guard{WS: ws} }

// rel converts a store path to catalog form. ok is false for a path that is
// not a store path (one that leaves the project), which the seal does not
// govern (the store refuses those anyway).
func (g *Guard) rel(p string) (string, bool) {
	c, err := store.Clean(p)
	if err != nil {
		return "", false
	}
	return c, true
}

// CheckWrite implements db.Seals: it refuses op on the file p when p lies in
// a sealed tree.
func (g *Guard) CheckWrite(ctx context.Context, p, op string) error {
	c, ok := g.rel(p)
	if !ok {
		return nil
	}
	return g.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		return seal.CheckWrite(tx, g.WS.RootID, c, op)
	})
}

// CheckTree implements db.Seals: it refuses op on the subtree p when p or
// anything below it is sealed.
func (g *Guard) CheckTree(ctx context.Context, p, op string) error {
	c, ok := g.rel(p)
	if !ok {
		return nil
	}
	return g.WS.Cat.View(ctx, func(tx *catalog.Tx) error {
		return seal.CheckSubtree(tx, g.WS.RootID, c, op)
	})
}

// Seal implements db.Seals: it seals the folder or file p (see
// Workspace.Seal). No manifest file is written into the project: the seal and
// its Merkle root live in the catalog, where Verify checks them.
func (g *Guard) Seal(ctx context.Context, p string) error {
	c, ok := g.rel(p)
	if !ok {
		return fmt.Errorf("%s is outside the project and cannot be sealed", p)
	}
	_, err := g.WS.Seal(ctx, c)
	return err
}

// SetSeal implements db.Seals: it sets the own seal of p to open or to ""
// (inherit), see Workspace.UpdateAttrs.
func (g *Guard) SetSeal(ctx context.Context, p, own string) error {
	c, ok := g.rel(p)
	if !ok {
		return fmt.Errorf("%s is outside the project and has no seal", p)
	}
	if own == "" {
		own = Inherit
	}
	return g.WS.UpdateAttrs(ctx, c, Attrs{Seal: own})
}
