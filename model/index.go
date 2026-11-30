package model

// Index is one indexing run over a folder of the project.
//
// Validation tags: cre (run).
//
// Parameters:
//   - Folder: the store path of the folder ("" = the project root).
//   - Ignore: folder names not descended into, added to the defaults.
//   - NoDefaultIgnore: drop the default folder list and test-file patterns.
//   - NoGitignore, NoMinerignore: do not honour .gitignore, .minerignore.
//   - Exclude: file globs (gitignore syntax) not indexed.
//   - Pipeline: the pipeline of folders that set none ("" = the root's, else
//     code).
//   - Rehash: hash every file again regardless of size and modification time.
//   - ExcludeTests: leave the test files out of the catalog too.
//   - NoCommunities: stop after the counters and the co-occurrence segment.
type Index struct {
	Folder          string   `json:"folder,omitempty" cre:"-"`
	Ignore          []string `json:"ignore,omitempty" cre:"-"`
	NoDefaultIgnore bool     `json:"noDefaultIgnore,omitempty" cre:"-"`
	NoGitignore     bool     `json:"noGitignore,omitempty" cre:"-"`
	NoMinerignore   bool     `json:"noMinerignore,omitempty" cre:"-"`
	Exclude         []string `json:"exclude,omitempty" cre:"-"`
	Pipeline        string   `json:"pipeline,omitempty" cre:"max0 || frmknowledge,code,none"`
	Rehash          bool     `json:"rehash,omitempty" cre:"-"`
	ExcludeTests    bool     `json:"excludeTests,omitempty" cre:"-"`
	NoCommunities   bool     `json:"noCommunities,omitempty" cre:"-"`
}
