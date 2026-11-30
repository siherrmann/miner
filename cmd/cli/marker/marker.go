// Package marker is the marker resource of the command line: create, delete,
// get and list marker, the named points of the history, and revert marker,
// which brings every file changed since one back to how it was there.
package marker

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the marker commands.
func Resource(c *cli.CLI) []cli.Command {
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "marker", Key: "name",
			Short:   "Name the current head of the history, to list the changes since or revert to it later",
			Long:    "A marker names the sequence number of the latest change. Marking an existing name moves it to the head. A name does not start with a digit: a number names a sequence number.",
			Example: "  " + cli.Self + " create marker before-refactor",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				mk, err := m.CreateMarker(ctx, &model.Marker{Name: key})
				return (*marker)(mk), err
			},
		},
		{
			Verb: cli.Delete, Kind: "marker", Key: "name",
			Short: "Forget a marker of the history (the changes since it stay)",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				return nil, m.DeleteMarker(ctx, key)
			},
		},
		{
			Verb: cli.Get, Kind: "marker", Key: "name",
			Short: "Show the sequence number a marker points at (a sequence number itself is checked against the history)",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				mk, err := m.GetMarker(ctx, key)
				return (*marker)(mk), err
			},
		},
		{
			Verb: cli.List, Kind: "marker",
			Short: "List the markers and the sequence number each points at, oldest first",
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				markers, err := m.ListMarker(ctx)
				return markerList(markers), err
			},
		},
		{
			Verb: cli.Revert, Kind: "marker", Key: "name",
			Short: "Restore every file changed since a marker (a name or a sequence number) to its state at that point",
			Example: "  " + cli.Self + " revert marker before-refactor\n" +
				"  " + cli.Self + " revert marker 42",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				files, err := m.RevertMarker(ctx, key)
				return &reverted{To: key, Files: files}, err
			},
		},
	}
}

// marker is a marker as create and get marker print it.
type marker model.Marker

// Columns are the columns of a marker.
func (mk *marker) Columns() []string { return []string{"name", "seq"} }

// Rows is the one row of mk.
func (mk *marker) Rows() [][]string {
	return [][]string{{mk.Name, strconv.FormatInt(mk.Seq, 10)}}
}

// Keys is the name of mk, its sequence number when it has no name.
func (mk *marker) Keys() []string {
	if mk.Name == "" {
		return []string{strconv.FormatInt(mk.Seq, 10)}
	}
	return []string{mk.Name}
}

// markerList is the markers list marker prints.
type markerList []model.Marker

// Columns are the columns of a listed marker.
func (l markerList) Columns() []string { return []string{"name", "seq"} }

// Rows is a row per marker.
func (l markerList) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, mk := range l {
		rows = append(rows, []string{mk.Name, strconv.FormatInt(mk.Seq, 10)})
	}
	return rows
}

// Keys are the names.
func (l markerList) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, mk := range l {
		keys = append(keys, mk.Name)
	}
	return keys
}

// reverted is what revert marker did: the files it brought back to the
// marker To.
type reverted struct {
	To    string   `json:"revertedTo"`
	Files []string `json:"files"`
}

// String says how many files went back to which marker, and which.
func (r *reverted) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "reverted %d file(s) to %s\n", len(r.Files), r.To)
	for _, p := range r.Files {
		sb.WriteString("  " + p + "\n")
	}
	return sb.String()
}

// Keys are the files reverted.
func (r *reverted) Keys() []string { return r.Files }
