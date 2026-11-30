// Package status is the status resource of the command line: get status
// reports whether the project is indexed and the head of its history,
// without needing the index to be there.
package status

import (
	"context"
	"fmt"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the status commands.
func Resource(c *cli.CLI) []cli.Command {
	return []cli.Command{
		{
			Verb: cli.Get, Kind: "status",
			Short: "Report whether the project is indexed and the latest change of its history",
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				s, err := m.GetStatus(ctx)
				return (*status)(s), err
			},
		},
	}
}

// status is the status get status prints. It has no key: -o id refuses it.
type status model.Status

// String says whether the project is indexed, how to index it if not, and the
// latest change.
func (s *status) String() string {
	if !s.Indexed {
		return "Not indexed -- run '" + cli.Self + " index .' first.\n"
	}
	if s.Head == 0 {
		return "Indexed, no change recorded yet.\n"
	}
	return fmt.Sprintf("Indexed, the latest change is %d (%s get change %d).\n", s.Head, cli.Self, s.Head)
}
