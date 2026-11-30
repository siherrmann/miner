package catalog

// Table names a keyed row table of the graph layer (entities, mentions, aliases,
// facets of a scope, atom cache). Rows are opaque bytes under (root, table, key);
// the typed accessors for them live in graphrows.go. Keys are compared
// bytewise, so scans return rows in byte order.
type Table string

// The tables of the entity graph (plans/lazy-query-time-graph.md section 2.1).
const (
	// TableEntity: one row per normalized entity key (name, type, counters, aliases).
	TableEntity Table = "ent"
	// TableMention: one row per blob hash: atoms and mentions derived from its bytes.
	TableMention Table = "mention"
	// TableAlias: alias key -> canonical entity key (the alias table of a catalog).
	TableAlias Table = "alias"
	// TableMeta: facets of a scope (pointer to the co-occurrence segment, partition version, parameters).
	TableMeta Table = "meta"
	// TableAtom: cache of model results per atom hash.
	TableAtom Table = "atomc"
	// TableVec: one fp16 vector per atom hash, handed in from outside (core/feed); the miner computes none.
	TableVec Table = "vec"
)

// tables lists every row table; Open creates a bucket for each.
var tables = []Table{TableEntity, TableMention, TableAlias, TableMeta, TableAtom, TableVec}

// Row is one stored row.
type Row struct {
	Key string
	Val []byte
}

// RowFilter narrows ScanRows: keys with Prefix, strictly after After (paging),
// at most Limit rows (0 = all).
type RowFilter struct {
	Prefix string
	After  string
	Limit  int
}
