// Package folder is the folder resource of the command line: create, update,
// delete, get and list folder, move and copy folder.
package folder

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/cmd/cli"
	"github.com/siherrmann/miner/model"
)

// Resource is the folder commands.
func Resource(c *cli.CLI) []cli.Command {
	var (
		to, root, level, pipeline, head             string
		force, seal, open, inherit, own, updateRefs bool
		opts                                        model.FolderOptions
	)
	toFlag := func(f *pflag.FlagSet) {
		f.StringVar(&to, "to", "", "the destination path")
		_ = cobra.MarkFlagRequired(f, "to") // fails only for a flag not registered
		f.BoolVar(&force, "force", false, "replace the destination if it already exists (what was there is kept in the history)")
	}
	return []cli.Command{
		{
			Verb: cli.Create, Kind: "folder", Key: "path", Path: true,
			Short: "Create a folder with any missing parents (mkdir -p)",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				f, err := m.CreateFolder(ctx, &model.Folder{Path: key})
				return (*folder)(f), err
			},
		},
		{
			Verb: cli.Update, Kind: "folder", Key: "path", Path: true,
			Short: "Seal a folder (--seal, --open, --inherit), set its density level (--level), its pipeline (--pipeline) or its memory head (--head)",
			Long: "Sets the attributes of a folder; . is the project root. Give one or several, at least one. Every change is " +
				"recorded in the history, and a value the folder already has changes nothing.\n\n" +
				"--seal makes the folder and everything below it read-only: every command that would change, " +
				"delete or move something in it refuses. Only --open lifts the seal; an open folder stays open " +
				"whatever its parent becomes. --inherit drops the folder's own seal, so it is sealed when its " +
				"parent is; it refuses a sealed folder. The root cannot be sealed.\n\n" +
				"--level says which knowledge layers index derives for the folder and everything below it:\n\n" +
				"  struct  what needs no model: catalog, grammar entities, code edges, communities, BM25 (the default)\n" +
				"  ents    + the entities of running text that were handed in\n" +
				"  embed   + one vector per atom: only here do atoms wait for vectors (list vector --pending, create vector)\n\n" +
				"--pipeline says how the folder's files are read: knowledge (documents), code, or none (nothing is derived). " +
				"--head on or off says whether the folder's atoms go to the memory head. inherit drops the folder's own " +
				"level, pipeline or head, so it has the one of its parent.\n\n" +
				"A level or a pipeline takes effect when index runs next: it derives what the new level needs, retracts what a " +
				"lower one no longer has, and reports the atoms that wait for vectors.",
			Example: "  " + cli.Self + " update folder law --seal\n" +
				"  " + cli.Self + " update folder law --open\n" +
				"  " + cli.Self + " update folder . --level embed && " + cli.Self + " index .\n" +
				"  " + cli.Self + " update folder docs --level embed --pipeline knowledge",
			Flags: func(f *pflag.FlagSet) {
				f.BoolVar(&seal, "seal", false, "seal the folder and everything below it")
				f.BoolVar(&open, "open", false, "lift the seal of the folder")
				f.BoolVar(&inherit, "inherit", false, "drop the folder's own seal, so it follows its parent")
				f.StringVar(&level, "level", "", "the density level: struct, ents, embed or inherit (run index after it)")
				f.StringVar(&pipeline, "pipeline", "", "the pipeline: knowledge, code, none or inherit (run index after it)")
				f.StringVar(&head, "head", "", "the memory head: on, off or inherit")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				s, err := sealOf(seal, open, inherit)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				f, err := m.UpdateFolder(ctx, &model.Folder{Path: key, Seal: s, Level: level, Pipeline: pipeline, Head: head})
				if err != nil {
					return nil, err
				}
				return &updated{folder: (*folder)(f), seal: s, reindex: level != "" || pipeline != ""}, nil
			},
		},
		{
			Verb: cli.Delete, Kind: "folder", Key: "path", Path: true,
			Short: "Delete a folder with everything in it and its declarations from the index",
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				return nil, m.DeleteFolder(ctx, key)
			},
		},
		{
			Verb: cli.Get, Kind: "folder", Key: "path", KeyOptional: true, Path: true,
			Short: "Show a folder: its folders with item counts, its files with sizes, its attributes",
			Long: "Shows the folder (default the project root) and, once the project has a knowledge workspace, its density " +
				"level and pipeline: the effective values and whether the folder sets them itself (own) or has them from a " +
				"folder above (inherited). update folder sets them. -r shows the whole tree below it; dependency caches, " +
				"build output and VCS folders (node_modules, .git, vendor, ...) are shown but not descended into unless --all.",
			Example: "  " + cli.Self + " get folder core\n  " + cli.Self + " get folder -r -o json",
			Flags: func(f *pflag.FlagSet) {
				f.BoolVarP(&opts.Recursive, "recursive", "r", false, "show the whole tree below the folder")
				f.BoolVarP(&opts.All, "all", "a", false, "with -r, descend into the noise folders too")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				f, err := m.GetFolder(ctx, key, opts)
				return (*folder)(f), err
			},
		},
		{
			Verb: cli.List, Kind: "folder",
			Short: "List the folders the knowledge workspace knows with their attributes (--root, --own)",
			Flags: func(f *pflag.FlagSet) {
				f.StringVar(&root, "root", "", "only the folders at or below this folder (default all)")
				f.BoolVar(&own, "own", false, "only the folders that set an attribute of their own")
			},
			Run: func(ctx context.Context, c *cli.CLI, _ string) (any, error) {
				dir, err := c.Path(root)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				folders, err := m.ListFolder(ctx, model.FolderFilter{Root: dir, Own: own})
				return folderList(folders), err
			},
		},
		{
			Verb: cli.Move, Kind: "folder", Key: "src", Path: true,
			Short: "Move or rename a folder with everything in it (--to), rewriting the references to it",
			Flags: func(f *pflag.FlagSet) {
				toFlag(f)
				f.BoolVar(&updateRefs, "update-refs", true, "rewrite other files' references to the old path, best effort")
			},
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				dst, err := c.Path(to)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				rewritten, err := m.MoveFolder(ctx, key, dst, model.MoveOptions{Force: force, UpdateRefs: updateRefs})
				return &moved{Verb: cli.Move, From: key, To: dst, Rewritten: rewritten}, err
			},
		},
		{
			Verb: cli.Copy, Kind: "folder", Key: "src", Path: true,
			Short: "Copy a folder with everything in it (--to)",
			Flags: toFlag,
			Run: func(ctx context.Context, c *cli.CLI, key string) (any, error) {
				dst, err := c.Path(to)
				if err != nil {
					return nil, err
				}
				m, err := c.Miner(ctx)
				if err != nil {
					return nil, err
				}
				err = m.CopyFolder(ctx, key, dst, model.CopyOptions{Force: force})
				return &moved{Verb: cli.Copy, From: key, To: dst}, err
			},
		},
	}
}

// sealOf is the seal --seal, --open and --inherit ask for: at most one of
// them, none is "" (the seal stays as it is).
func sealOf(seal, open, inherit bool) (string, error) {
	var out []string
	if seal {
		out = append(out, model.SealSealed)
	}
	if open {
		out = append(out, model.SealOpen)
	}
	if inherit {
		out = append(out, model.SealInherit)
	}
	switch len(out) {
	case 0:
		return "", nil
	case 1:
		return out[0], nil
	}
	return "", fmt.Errorf("%w: give at most one of --seal, --open and --inherit", model.ErrInvalid)
}

// shown is the path of a folder as the output names it: the root is ".".
func shown(path string) string {
	if path == "" {
		return "."
	}
	return path
}

// attrs is the text of a folder's attributes: each effective level and
// pipeline and whether the folder sets it itself (own) or has it from a
// folder above (inherited), then its own seal and head when it sets them.
// A project without a knowledge workspace has none: "".
func attrs(f model.Folder) string {
	if f.LevelEffective == "" {
		return ""
	}
	pipeline := f.PipelineEffective
	if pipeline == "" {
		pipeline = "index default"
	}
	s := fmt.Sprintf("level %s (%s), pipeline %s (%s)", f.LevelEffective, origin(f.Level), pipeline, origin(f.Pipeline))
	if f.Seal != "" {
		s += ", seal " + f.Seal
	}
	if f.Head != "" {
		s += ", head " + f.Head
	}
	return s
}

// origin says whether an own value is set.
func origin(own string) string {
	if own == "" {
		return "inherited"
	}
	return "own"
}

// folder is a folder as create, update and get folder print it.
type folder model.Folder

// String is the folder, its attributes and its entries as a tree: folders
// first with their item counts, files with their sizes.
func (f *folder) String() string {
	folders, files := countTree(f.Entries)
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s (%d folder%s, %d file%s)\n", shown(f.Path), folders, plural(folders), files, plural(files))
	if a := attrs(model.Folder(*f)); a != "" {
		sb.WriteString(a + "\n")
	}
	writeTree(&sb, f.Entries, "")
	return sb.String()
}

// countTree is how many folders and files entries hold, their children
// included.
func countTree(entries []model.Entry) (folders, files int) {
	for _, e := range entries {
		if !e.Dir {
			files++
			continue
		}
		folders++
		d, f := countTree(e.Children)
		folders, files = folders+d, files+f
	}
	return folders, files
}

// writeTree writes entries as the lines of a tree below prefix: a folder
// with its item count (and that it was not descended into, when skipped),
// then its children; a file with its size.
func writeTree(sb *strings.Builder, entries []model.Entry, prefix string) {
	for i, e := range entries {
		connector, next := "├─ ", "│  "
		if i == len(entries)-1 {
			connector, next = "└─ ", "   "
		}
		name := e.Path[strings.LastIndex(e.Path, "/")+1:]
		switch {
		case e.Dir && e.Skipped:
			fmt.Fprintf(sb, "%s%s%s/  (%d item%s, not descended into: --all)\n", prefix, connector, name, e.Items, plural(e.Items))
		case e.Dir:
			fmt.Fprintf(sb, "%s%s%s/  (%d item%s)\n", prefix, connector, name, e.Items, plural(e.Items))
			writeTree(sb, e.Children, prefix+next)
		default:
			fmt.Fprintf(sb, "%s%s%s  %s\n", prefix, connector, name, humanSize(e.Size))
		}
	}
}

// Keys is the path of f.
func (f *folder) Keys() []string { return []string{shown(f.Path)} }

// updated is what update folder did: the folder as it is now, what became of
// its seal and whether index has to run to apply a level or a pipeline. It
// prints in JSON as the folder.
type updated struct {
	*folder
	seal    string
	reindex bool
}

// String says what became of the seal, then the folder's attributes, then
// how to apply a new level or pipeline.
func (u *updated) String() string {
	var sb strings.Builder
	path := shown(u.Path)
	switch u.seal {
	case model.SealSealed:
		fmt.Fprintf(&sb, "Sealed %s: every command that would change it refuses until %s update folder %s --open\n", path, cli.Self, path)
	case model.SealOpen:
		fmt.Fprintf(&sb, "Opened %s\n", path)
	case model.SealInherit:
		fmt.Fprintf(&sb, "%s now follows the seal of its folder\n", path)
	}
	if a := attrs(model.Folder(*u.folder)); a != "" {
		fmt.Fprintf(&sb, "%s: %s\n", path, a)
	}
	if u.reindex {
		fmt.Fprintf(&sb, "Run '%s index .' to apply it; at level embed it reports the atoms that wait for vectors ('%s list vector --pending --sig <signature>').\n", cli.Self, cli.Self)
	}
	return sb.String()
}

// folderList is the folders list folder prints.
type folderList []model.Folder

// Columns are the columns of a listed folder.
func (l folderList) Columns() []string { return []string{"path", "level", "pipeline", "seal", "head"} }

// Rows is a row per folder: the effective level and pipeline, marked (own)
// when the folder sets them itself, and its own seal and head.
func (l folderList) Rows() [][]string {
	rows := make([][]string, 0, len(l))
	for _, f := range l {
		rows = append(rows, []string{shown(f.Path), ownMark(f.LevelEffective, f.Level), ownMark(f.PipelineEffective, f.Pipeline), f.Seal, f.Head})
	}
	return rows
}

// Keys are the paths.
func (l folderList) Keys() []string {
	keys := make([]string, 0, len(l))
	for _, f := range l {
		keys = append(keys, shown(f.Path))
	}
	return keys
}

// ownMark is an effective value, marked (own) when the folder sets it itself.
func ownMark(effective, own string) string {
	if own == "" {
		return effective
	}
	return effective + " (own)"
}

// moved is what move and copy folder did: the folder From is now (also) at
// To, and the files whose references to it were rewritten.
type moved struct {
	Verb      cli.Verb `json:"-"`
	From      string   `json:"from"`
	To        string   `json:"to"`
	Rewritten []string `json:"rewritten,omitempty"`
}

// String says what was moved or copied where and which references changed.
func (m *moved) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s folder %s to %s\n", m.Verb.Past(), m.From, m.To)
	if len(m.Rewritten) > 0 {
		fmt.Fprintf(&sb, "updated the references to it in %d file(s):\n", len(m.Rewritten))
		for _, p := range m.Rewritten {
			sb.WriteString("  " + p + "\n")
		}
	}
	return sb.String()
}

// Keys is the destination.
func (m *moved) Keys() []string { return []string{m.To} }

// plural is the "s" of a count other than one.
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// humanSize is n bytes the way ls -lh shows them.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
