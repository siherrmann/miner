// Package commands assembles the resources of the command line for
// cmd/miner-cli: every resource package's commands, in the order of the help.
package commands

import (
	"slices"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/cmd/cli/atom"
	"github.com/siherrmann/miner/cmd/cli/background"
	"github.com/siherrmann/miner/cmd/cli/blacklist"
	"github.com/siherrmann/miner/cmd/cli/callee"
	"github.com/siherrmann/miner/cmd/cli/caller"
	"github.com/siherrmann/miner/cmd/cli/change"
	"github.com/siherrmann/miner/cmd/cli/comment"
	"github.com/siherrmann/miner/cmd/cli/descriptor"
	"github.com/siherrmann/miner/cmd/cli/entity"
	"github.com/siherrmann/miner/cmd/cli/file"
	"github.com/siherrmann/miner/cmd/cli/folder"
	"github.com/siherrmann/miner/cmd/cli/function"
	"github.com/siherrmann/miner/cmd/cli/graph"
	"github.com/siherrmann/miner/cmd/cli/implementation"
	importcmd "github.com/siherrmann/miner/cmd/cli/import"
	"github.com/siherrmann/miner/cmd/cli/importer"
	"github.com/siherrmann/miner/cmd/cli/index"
	"github.com/siherrmann/miner/cmd/cli/line"
	"github.com/siherrmann/miner/cmd/cli/marker"
	"github.com/siherrmann/miner/cmd/cli/method"
	"github.com/siherrmann/miner/cmd/cli/name"
	"github.com/siherrmann/miner/cmd/cli/recall"
	"github.com/siherrmann/miner/cmd/cli/replace"
	"github.com/siherrmann/miner/cmd/cli/row"
	"github.com/siherrmann/miner/cmd/cli/search"
	"github.com/siherrmann/miner/cmd/cli/status"
	"github.com/siherrmann/miner/cmd/cli/symbol"
	"github.com/siherrmann/miner/cmd/cli/tree"
	typecmd "github.com/siherrmann/miner/cmd/cli/type"
	"github.com/siherrmann/miner/cmd/cli/usage"
	"github.com/siherrmann/miner/cmd/cli/variable"
	"github.com/siherrmann/miner/cmd/cli/vector"
)

// All is the commands of every resource for the run c, one line per resource.
func All(c *cli.CLI) []cli.Command {
	return slices.Concat(
		file.Resource(c),
		folder.Resource(c),
		line.Resource(c),
		function.Resource(c),
		typecmd.Resource(c),
		method.Resource(c),
		caller.Resource(c),
		callee.Resource(c),
		implementation.Resource(c),
		importcmd.Resource(c),
		importer.Resource(c),
		symbol.Resource(c),
		name.Resource(c),
		variable.Resource(c),
		usage.Resource(c),
		comment.Resource(c),
		descriptor.Resource(c),
		marker.Resource(c),
		change.Resource(c),
		graph.Resource(c),
		tree.Resource(c),
		blacklist.Resource(c),
		status.Resource(c),
		recall.Resource(c),
		background.Resource(c),
		row.Resource(c),
		vector.Resource(c),
		entity.Resource(c),
		atom.Resource(c),
		index.Resource(c),
		search.Resource(c),
		replace.Resource(c),
	)
}
