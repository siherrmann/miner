// Package cli is the miner command line, verb first: VERB KIND [KEY]
// [flags]. The key is the one positional argument, everything else is a flag;
// the direct verbs index, search and replace are workflow steps over the whole
// project and take no kind. It talks to the project only through the facade
// (package miner) and the model objects (package model).
//
// The core is this package: the verbs (verbs.go), the shared state of one run
// (CLI: the global flags, the project's store and the *miner.Miner, opened
// once on first use), a resource's command for one verb (Command), the output
// (-o table|json|id, Print) and the cobra tree built from the commands
// (root.go). Every resource is a package cli/<resource>/, and cli/commands
// assembles them for cmd/miner-cli.
//
// # How to port a resource
//
// cli/file is the pattern; a resource package cli/<resource>/ has:
//
//   - one source file <resource>.go with func Resource(c *cli.CLI) []cli.Command,
//     one Command per verb in the order Create, Update, Delete, Get, List, then
//     the resource's own verbs. Kind is the resource singular, Key names the
//     positional argument (Path: true when it is a path of the project), every
//     other input is a flag registered in Flags on variables local to
//     Resource, so every run gets fresh flags. A flag that is a path goes
//     through c.Path; a required flag is marked with cobra.MarkFlagRequired.
//   - Run calls one facade method (c.Miner(ctx)) and returns its result. A
//     command without a result of its own returns nil: the core prints what
//     was done (Done). Errors are returned, never printed.
//   - the result types: a model object or a slice of them is wrapped in a
//     named type of the package (type file model.File) that keeps its JSON
//     form and adds the table (Columns and Rows, or String for a text) and the
//     keys (Keys) for -o id. Without them Print falls back to JSON.
//   - <resource>_test.go in the package itself, every command through the
//     real root (New, Dir, Execute) on a project fixture in a temporary folder
//     on store/local, every output mode at least once.
//   - in cli/commands: one line in All.
//
// What several resources share lives here: the bounded reading of a
// command's JSON input (input.go), the atoms a model reads and the report of
// what it handed in (atom.go), the declaration, change, caller and name
// results of the code graph (declaration.go).
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner"
	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
	"github.com/siherrmann/miner/store/local"
	"github.com/siherrmann/miner/store/s3"
)

// DataDirEnv names the environment variable --data-dir falls back to, so a
// caller that spawns many miner processes (coder runs `go tool miner`) points
// them all at one data folder without a flag on every command line.
const DataDirEnv = "MINER_DATA_DIR"

// Self is how the agents call this command line; the hints of a result (the
// next window of a file, the file to read again) name commands with it.
const Self = "go tool miner"

// The output formats of -o.
const (
	OutputTable = "table"
	OutputJSON  = "json"
	OutputID    = "id"
)

// Outputs are the output formats -o accepts.
var Outputs = []string{OutputTable, OutputJSON, OutputID}

// ErrOutput is wrapped by the errors of Print: the result cannot be printed
// in the output format asked for.
var ErrOutput = errors.New("output")

// maxDiagnostics bounds the diagnostics printed after a command: the first
// few problems are the useful ones, and a file broken at the top produces
// hundreds after it.
const maxDiagnostics = 8

// CLI is the shared state of one run of the command line: the global flags,
// the project's store and the miner of the run, opened on first use and
// closed by Close.
type CLI struct {
	// In, Out and Err are standard input (what --stdin reads), where results
	// go and where errors and diagnostics go.
	In       io.Reader
	Out, Err io.Writer
	// Dir is the project folder on disk when --store is not given ("" = the
	// working directory).
	Dir string

	// The global flags (addFlags).
	Store       string
	S3Endpoint  string
	S3Region    string
	S3PathStyle bool
	DataDir     string
	CacheDir    string
	Grammars    []string
	Output      string

	st    store.Store
	miner *miner.Miner
}

// New is the CLI of one run that reads in and writes to out and errOut.
func New(in io.Reader, out, errOut io.Writer) *CLI {
	return &CLI{In: in, Out: out, Err: errOut, Output: OutputTable}
}

// addFlags registers the global flags on f: where the project is (--store and
// the --s3-* flags), where miner keeps its data (--data-dir in the store,
// --cache-dir on this machine), --grammars and -o.
func (c *CLI) addFlags(f *pflag.FlagSet) {
	f.StringVar(&c.Store, "store", "", "the project: s3://<bucket>/<prefix> for a project in an S3-compatible bucket (credentials from the standard AWS chain: AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY, AWS_PROFILE, ...); default the working directory")
	f.StringVar(&c.S3Endpoint, "s3-endpoint", "", "URL of an S3-compatible server for --store (default AWS)")
	f.StringVar(&c.S3Region, "s3-region", "", "region for --store (default the AWS chain's, else us-east-1)")
	f.BoolVar(&c.S3PathStyle, "s3-path-style", false, "path-style bucket addressing for --store (SeaweedFS, MinIO and most self-hosted servers)")
	f.StringVar(&c.DataDir, "data-dir", "", "folder in the project for miner's own data (index, history, lock, blacklist, descriptors; default .miner); also $"+DataDirEnv)
	f.StringVar(&c.CacheDir, "cache-dir", "", "local folder for the copies of the index and the catalog that need a real file (default a folder of the project below the user cache folder)")
	f.StringSliceVar(&c.Grammars, "grammars", nil, "paths of custom .grammar files")
	f.StringVarP(&c.Output, "output", "o", OutputTable, "output format: "+strings.Join(Outputs, ", ")+" (id: only the keys, one per line)")
}

// check completes and checks the global flags once they are parsed: the data
// folder falls back to the environment, and -o must be a known format.
func (c *CLI) check() error {
	if c.DataDir == "" {
		c.DataDir = os.Getenv(DataDirEnv)
	}
	if !slices.Contains(Outputs, c.Output) {
		return fmt.Errorf("%w: -o %q: want one of %s", ErrOutput, c.Output, strings.Join(Outputs, ", "))
	}
	return nil
}

// dir is the project folder on disk as an absolute path.
func (c *CLI) dir() (string, error) {
	dir, err := filepath.Abs(c.Dir)
	if err != nil {
		return "", fmt.Errorf("the project folder: %w", err)
	}
	return dir, nil
}

// openStore opens the project's store and returns it with the id that names
// it for miner.DefaultCache.
func (c *CLI) openStore(ctx context.Context) (store.Store, string, error) {
	if c.Store == "" {
		dir, err := c.dir()
		if err != nil {
			return nil, "", err
		}
		st, err := local.New(dir)
		if err != nil {
			return nil, "", err
		}
		return st, (&url.URL{Scheme: "file", Path: filepath.ToSlash(dir)}).String(), nil
	}
	u, err := url.Parse(c.Store)
	if err != nil {
		// The value is not repeated: it may hold what someone took for a password.
		return nil, "", fmt.Errorf("--store: %w: want s3://<bucket>/<prefix>", store.ErrBadPath)
	}
	if u.Scheme != "s3" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, "", fmt.Errorf("--store %q: %w: want s3://<bucket>/<prefix>, credentials come from the AWS chain", u.Redacted(), store.ErrBadPath)
	}
	root, err := store.Clean(u.Path)
	if err != nil {
		return nil, "", fmt.Errorf("--store %q: %w", u.Redacted(), err)
	}
	st, err := s3.New(ctx, s3.Config{Endpoint: c.S3Endpoint, Region: c.S3Region, Bucket: u.Host, Root: root, PathStyle: c.S3PathStyle})
	if err != nil {
		return nil, "", err
	}
	return st, "s3://" + c.S3Endpoint + "/" + u.Host + "/" + root, nil
}

// Miner is the miner of this run on the project the flags name, opened on the
// first call and kept until Close.
func (c *CLI) Miner(ctx context.Context) (*miner.Miner, error) {
	if c.miner != nil {
		return c.miner, nil
	}
	st, id, err := c.openStore(ctx)
	if err != nil {
		return nil, err
	}
	cache := c.CacheDir
	if cache == "" {
		if cache, err = miner.DefaultCache(id, c.DataDir); err != nil {
			return nil, errors.Join(err, st.Close())
		}
	}
	m, err := miner.Open(ctx, miner.Options{Store: st, DataDir: c.DataDir, CacheDir: cache, Grammars: c.Grammars})
	if err != nil {
		return nil, errors.Join(err, st.Close())
	}
	c.st, c.miner = st, m
	return m, nil
}

// Close closes the miner Miner opened and then its store; a run that never
// opened one closes nothing.
func (c *CLI) Close(ctx context.Context) error {
	if c.miner == nil {
		return nil
	}
	err := errors.Join(c.miner.Close(ctx), c.st.Close())
	c.miner, c.st = nil, nil
	return err
}

// Path turns a path argument into a path of the project's store. A relative
// path is relative to the project root. An absolute path on disk is made
// relative to the project folder when it lies inside it and refused
// otherwise, so it never becomes a path below the root by accident.
func (c *CLI) Path(arg string) (string, error) {
	if !filepath.IsAbs(arg) {
		return filepath.ToSlash(arg), nil
	}
	if c.Store != "" {
		return "", fmt.Errorf("%w: %q is a path on disk, the project is %s", store.ErrBadPath, arg, c.Store)
	}
	dir, err := c.dir()
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(dir, arg)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q is outside the project %s", store.ErrBadPath, arg, dir)
	}
	return filepath.ToSlash(rel), nil
}

// Text is the text a command takes: value, or with stdin what standard input
// holds; giving both is an error.
func (c *CLI) Text(value string, stdin bool) (string, error) {
	if !stdin {
		return value, nil
	}
	if value != "" {
		return "", fmt.Errorf("%w: give the text as a flag or with --stdin, not both", model.ErrInvalid)
	}
	b, err := io.ReadAll(c.In)
	if err != nil {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	return string(b), nil
}

// Command is the command of one resource for one verb: VERB KIND [KEY]
// [flags], or for a direct verb (Kind "") VERB [KEY] [flags].
//
// Parameters:
//   - Key: the name of the positional argument in the usage (PATH, REF);
//     "" for a command that takes none.
//   - KeyOptional: the key may be left out (Run gets "").
//   - Path: the key is a path of the project, turned into a store path by
//     CLI.Path before Run sees it.
//   - Flags: registers the command's own flags on variables of the closure
//     that built the command, so every run gets fresh ones.
//   - Run: does the work and returns the result Print prints; nil prints
//     Done.
type Command struct {
	Verb        Verb
	Kind        string
	Key         string
	KeyOptional bool
	Path        bool
	Short       string
	Long        string
	Example     string
	Flags       func(f *pflag.FlagSet)
	Run         func(ctx context.Context, c *CLI, key string) (any, error)
}

// Rower is a result that prints as a table: aligned columns under a header.
type Rower interface {
	Columns() []string
	Rows() [][]string
}

// Keyer is a result that has keys: -o id prints them, one per line.
type Keyer interface {
	Keys() []string
}

// Done is the result of a command that returns no object of its own: what
// was done to which key.
type Done struct {
	Verb Verb   `json:"verb"`
	Kind string `json:"kind,omitempty"`
	Key  string `json:"key,omitempty"`
}

// String is the done line: "deleted file a.go".
func (d Done) String() string {
	return strings.Join(slices.DeleteFunc([]string{d.Verb.Past(), d.Kind, d.Key}, func(s string) bool { return s == "" }), " ")
}

// Keys is the key of d, or none.
func (d Done) Keys() []string {
	if d.Key == "" {
		return nil
	}
	return []string{d.Key}
}

// Print prints v to c.Out in the output format of c: table (a Rower as
// aligned columns, a fmt.Stringer as its text, anything else as JSON), json
// (v as indented JSON) or id (the keys of a Keyer, one per line).
func Print(c *CLI, v any) error {
	switch c.Output {
	case OutputJSON:
		return printJSON(c.Out, v)
	case OutputID:
		k, ok := v.(Keyer)
		if !ok {
			return fmt.Errorf("%w: -o id: the result has no keys, use -o table or -o json", ErrOutput)
		}
		for _, key := range k.Keys() {
			if _, err := fmt.Fprintln(c.Out, key); err != nil {
				return err
			}
		}
		return nil
	}
	switch r := v.(type) {
	case Rower:
		return printTable(c.Out, r)
	case fmt.Stringer:
		s := r.String()
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		_, err := io.WriteString(c.Out, s)
		return err
	}
	return printJSON(c.Out, v)
}

// printJSON writes v as indented JSON.
func printJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// printTable writes the rows of r in aligned columns under the upper case
// header; a table without rows prints nothing.
func printTable(w io.Writer, r Rower) error {
	rows := r.Rows()
	if len(rows) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	line := func(cells []string) {
		// A tab or a line break in a cell would break the columns.
		clean := make([]string, len(cells))
		for i, s := range cells {
			clean[i] = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s)
		}
		fmt.Fprintln(tw, strings.Join(clean, "\t"))
	}
	header := slices.Clone(r.Columns())
	for i := range header {
		header[i] = strings.ToUpper(header[i])
	}
	line(header)
	for _, row := range rows {
		line(row)
	}
	return tw.Flush()
}

// printDiagnostics prints to c.Err what the files the run wrote do not parse
// cleanly; a run that opened no miner or wrote clean files prints nothing.
// They go to stderr in every output format, so the result on stdout stays
// one value.
func (c *CLI) printDiagnostics(ctx context.Context) error {
	if c.miner == nil {
		return nil
	}
	diags, err := c.miner.ListDiagnostic(ctx)
	if err != nil || len(diags) == 0 {
		return err
	}
	_, err = io.WriteString(c.Err, diagnosticsText(diags))
	return err
}

// diagnosticsText is the note printDiagnostics prints: the edit was applied,
// this is what looks wrong, read the file again if that is not intended.
func diagnosticsText(diags []model.Diagnostic) string {
	var files []string
	for _, d := range diags {
		if !slices.Contains(files, d.Path) {
			files = append(files, d.Path)
		}
	}
	slices.Sort(files)
	var sb strings.Builder
	sb.WriteString("The edit was applied, but ")
	if len(files) == 1 {
		sb.WriteString(files[0] + " does")
	} else {
		sb.WriteString(strings.Join(files, ", ") + " do")
	}
	sb.WriteString(" not parse cleanly now:\n")
	for _, d := range diags[:min(len(diags), maxDiagnostics)] {
		sb.WriteString("  " + d.String() + "\n")
	}
	if len(diags) > maxDiagnostics {
		fmt.Fprintf(&sb, "  ... and %d more\n", len(diags)-maxDiagnostics)
	}
	sb.WriteString("If that is not what you intended, read the file again (" + Self + " get file " + files[0] + ") and fix what is wrong.\n")
	return sb.String()
}
