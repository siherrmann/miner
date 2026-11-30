package index

import (
	"testing"
	"time"

	"github.com/siherrmann/miner/core/graph"
	"github.com/siherrmann/miner/core/recall"
	"github.com/siherrmann/miner/core/retr"

	"github.com/stretchr/testify/assert"
)

func TestMs(t *testing.T) {
	t.Run("rounds to the millisecond", func(t *testing.T) {
		assert.Equal(t, "1.235s", ms(1234567890*time.Nanosecond))
	})
	t.Run("zero stays zero", func(t *testing.T) {
		assert.Equal(t, "0s", ms(0))
	})
}

func TestReport_Text(t *testing.T) {
	t.Run("an incremental run names its parts", func(t *testing.T) {
		r := Report{Code: CodeReport{Parsed: 3}, Graph: graph.Report{KnowDocs: 7, Levels: map[string]int{"struct": 9}}, EmbedCurrent: true}
		s := r.Text()
		assert.Contains(t, s, "symbol index incremental:")
		assert.Contains(t, s, "parsed 3")
		assert.Contains(t, s, "levels (documents): struct 9, ents 0, embed 0")
		assert.Contains(t, s, "documents: 7 outline")
		assert.Contains(t, s, "retrieval index: current")
		assert.NotContains(t, s, "communities:")
	})
	t.Run("a full run says why", func(t *testing.T) {
		r := Report{Code: CodeReport{Full: true, Reason: "no index yet"}}
		r.Graph.Sync.Full, r.Graph.Sync.Reason = true, "no graph yet"
		s := r.Text()
		assert.Contains(t, s, "symbol index full (no index yet)")
		assert.Contains(t, s, "counters: full (no graph yet)")
	})
	t.Run("communities show a warm start with the touched nodes", func(t *testing.T) {
		r := Report{Graph: graph.Report{CommRan: true, Comm: graph.CommReport{Warm: true, Touched: 4, Fine: 2, Coarse: 1}}}
		assert.Contains(t, r.Text(), "communities: warm (4 touched)")
	})
	t.Run("sealed paths the scan did not apply are listed", func(t *testing.T) {
		r := Report{Code: CodeReport{Scan: ScanResult{Violations: []Violation{{Path: "law/a.md"}}}}}
		s := r.Text()
		assert.Contains(t, s, "1 violation(s)")
		assert.Contains(t, s, "  SEALED, not applied: law/a.md\n")
	})
	t.Run("a built retrieval index shows its counts", func(t *testing.T) {
		r := Report{EmbedRan: true, Embed: retr.BuildReport{Blobs: 2, Chunks: 5, Vectors: 4, Open: 1}}
		assert.Contains(t, r.Text(), "retrieval index: 2 blobs, 5 chunks, 4 vectors (1 atoms without one)")
	})
	t.Run("a retracted retrieval index says so", func(t *testing.T) {
		assert.Contains(t, Report{EmbedDropped: true}.Text(), "retrieval index: retracted")
	})
	t.Run("a built recall cloud shows its size and its steps", func(t *testing.T) {
		s := Report{Recall: recall.Report{Built: true, Rows: 400, Units: 3, Width: 8, Clusters: 16, HubnessDur: time.Second}}.Text()
		assert.Contains(t, s, "recall cloud: 400 rows of 3 units, width 8, 16 clusters")
		assert.Contains(t, s, "hubness 1s")
	})
	t.Run("a current recall cloud says so", func(t *testing.T) {
		assert.Contains(t, Report{Recall: recall.Report{Current: true}}.Text(), "recall cloud: current")
	})
	t.Run("a recall cloud that waits says for what", func(t *testing.T) {
		assert.Contains(t, Report{RecallPending: "the background rows"}.Text(), "recall cloud: waits for the background rows")
	})
	t.Run("without a configured recall nothing is said of it", func(t *testing.T) {
		assert.NotContains(t, Report{}.Text(), "recall")
	})
}
