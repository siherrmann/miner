package knowledge

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/core/catalog"
	"github.com/siherrmann/miner/core/seal"
)

// VerifyReport is the result of Verify.
type VerifyReport struct {
	Events       int
	HeadSeq      int64 // last event and its hash: store it elsewhere as an anchor
	HeadHash     string
	SealsChecked int
	BlobsChecked int
	Problems     []string
}

// OK reports whether nothing was found.
func (r VerifyReport) OK() bool { return len(r.Problems) == 0 }

// Verify checks the event chain, every seal's Merkle root against the catalog
// and, when deep is set, re-reads every blob the catalog and the journal refer
// to (the blob store verifies the hash on read).
func (w *Workspace) Verify(ctx context.Context, deep bool) (VerifyReport, error) {
	var r VerifyReport
	n, err := catalog.Verify(ctx, w.Cat, w.RootID)
	r.Events = n
	if err != nil {
		r.Problems = append(r.Problems, err.Error())
	}
	if n > 0 {
		if evs, herr := w.Events(ctx, catalog.EventFilter{FromSeq: int64(n), Limit: 1}); herr == nil && len(evs) == 1 {
			r.HeadSeq, r.HeadHash = evs[0].Seq, evs[0].Hash
		}
	}
	hashes := map[string]string{}
	err = w.Cat.View(ctx, func(tx *catalog.Tx) error {
		c, probs, err := seal.Verify(tx, w.RootID, "")
		if err != nil {
			return err
		}
		r.SealsChecked = c
		for _, p := range probs {
			r.Problems = append(r.Problems, fmt.Sprintf("seal %q: %s", p.Path, p.Detail))
		}
		if !deep {
			return nil
		}
		es, err := tx.ScanEntries(w.RootID, "", catalog.EntryFilter{Kind: catalog.KindFile})
		if err != nil {
			return err
		}
		for _, e := range es {
			if e.Attrs["store"] == "tree" {
				continue // bytes live in the working tree, not in the blob store
			}
			hashes[e.Blob] = e.Path
		}
		evs, err := tx.Events(w.RootID, catalog.EventFilter{})
		if err != nil {
			return err
		}
		for _, ev := range evs {
			if ev.Payload == "store=tree" {
				continue
			}
			if ev.Blob != "" {
				if _, ok := hashes[ev.Blob]; !ok {
					hashes[ev.Blob] = fmt.Sprintf("event #%d", ev.Seq)
				}
			}
			if ev.PrevBlob != "" {
				if _, ok := hashes[ev.PrevBlob]; !ok {
					hashes[ev.PrevBlob] = fmt.Sprintf("event #%d (previous)", ev.Seq)
				}
			}
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	for h, who := range hashes {
		if h == "" {
			continue
		}
		r.BlobsChecked++
		if _, err := w.Blobs.Get(ctx, h); err != nil {
			r.Problems = append(r.Problems, fmt.Sprintf("blob of %s: %v", who, err))
		}
	}
	return r, nil
}
