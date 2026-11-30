// Package blacklist is the blacklist resource of the command line: the
// patterns of the paths no command may change (list blacklist) and whether
// one path is among them (get blacklist).
package blacklist

import (
	"context"
	"strconv"
	"strings"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the blacklist commands.
func Resource(c *cli.CLI) []cli.Command {
	return []cli.Command{
		{
			Verb: cli.Get, Kind: "blacklist", Key: "path", Path: true,
			Short: "Show whether a path is blacklisted: every command that would change it refuses",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err := m.GetBlacklist(ctx, key)
				return (*entry)(got), err
			},
		},
		{
			Verb: cli.List, Kind: "blacklist",
			Short: "List the blacklist patterns: the paths no command may change",
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				got, err := m.ListBlacklist(ctx)
				return (*patternList)(got), err
			},
		},
	}
}

// entry is whether the path is blacklisted, as get blacklist prints it.
type entry model.Blacklist

// String says whether the path is blacklisted, and by which pattern.
func (e *entry) String() string {
	if e.Blacklisted {
		return e.Path + " is blacklisted (matches " + strconv.Quote(e.Reason) + "): no command may change it\n"
	}
	return e.Path + " is not blacklisted\n"
}

// Keys is the path.
func (e *entry) Keys() []string { return []string{e.Path} }

// patternList is the patterns list blacklist prints, as written, and the
// file they are read from.
type patternList model.BlacklistPatterns

// String is a line per pattern, then where they come from.
func (l *patternList) String() string {
	var sb strings.Builder
	for _, p := range l.Patterns {
		sb.WriteString(p + "\n")
	}
	if l.Seeded {
		sb.WriteString("(from " + l.File + ", one pattern per line)\n")
	} else {
		sb.WriteString("(the built-in defaults: " + l.File + " does not exist yet, index writes it)\n")
	}
	return sb.String()
}

// Keys are the patterns.
func (l *patternList) Keys() []string { return l.Patterns }
