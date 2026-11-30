package graph

import (
	"context"

	"github.com/siherrmann/miner/core/knowledge"
)

// The derived files of the graph (co-occurrence segment, partition, and the
// retrieval index) are objects of the workspace's blob store: content addressed,
// the same for a local folder and for S3. The state
// facet in the catalog holds their hashes. Reading an object yields its bytes
// (verified against the hash by the store); there is no second, file based way.

// loadSegment reads and parses the segment object hash.
func loadSegment(ctx context.Context, ws *knowledge.Workspace, hash string) (*Segment, error) {
	data, err := ws.Blobs.Get(ctx, hash)
	if err != nil {
		return nil, err
	}
	return parseSegment(data)
}

// loadPartition reads and decodes the partition object hash.
func loadPartition(ctx context.Context, ws *knowledge.Workspace, hash string) (*Partition, error) {
	data, err := ws.Blobs.Get(ctx, hash)
	if err != nil {
		return nil, err
	}
	return decodePartition(data)
}

// dropObject removes an object nothing points at any more. It is best effort:
// an object that cannot be removed is only space, the state no longer names it.
func dropObject(ctx context.Context, ws *knowledge.Workspace, hash string) {
	if hash == "" {
		return
	}
	_ = ws.Blobs.Delete(ctx, hash)
}
