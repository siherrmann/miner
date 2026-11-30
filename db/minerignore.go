package db

// defaultTestPatterns are the test-file naming conventions of every
// language Index can currently parse (see parser/grammar/*.grammar
// for the authoritative list of supported extensions).
//
// These replace the single hardcoded "!strings.HasSuffix(path, \"_test.go\")"
// check Index used to have: that check only ever covered Go, so a
// Python test_*.py, a JS/TS *.test.ts, or a JUnit FooTest.java ended up
// indexed as if it were production source -- every call a test makes into
// the code under test became a real-looking edge in the dependency graph,
// exactly the kind of noise defaultIgnoreDirs exists to keep out of
// directories. Applying these through the same Gitignore-syntax matcher
// .minerignore itself uses (see NewExcludeSet) means a project can extend or
// override them (via --exclude or a "!pattern" negation in its own
// .minerignore) exactly the way it already can with defaultIgnoreDirs.
//
// Patterns are written in .gitignore glob syntax and, like defaultIgnoreDirs,
// deliberately basename-shaped (no leading slash) so they match at any depth
// in the tree -- a test file three packages deep is just as much a test file
// as one at the root.
var defaultTestPatterns = []string{
	// Go: TestFoo in foo_test.go, package-local or "_test" external package.
	"*_test.go",

	// Python: unittest/pytest both accept either convention.
	"test_*.py",
	"*_test.py",

	// JavaScript: Jest/Mocha/Jasmine's own file-naming convention.
	"*.test.js",
	"*.test.jsx",
	"*.spec.js",
	"*.spec.jsx",

	// TypeScript: same conventions, ts/tsx extensions.
	"*.test.ts",
	"*.test.tsx",
	"*.spec.ts",
	"*.spec.tsx",

	// Java: JUnit's own conventions -- FooTest.java, FooTests.java, and the
	// less common but real TestFoo.java.
	"*Test.java",
	"*Tests.java",
	"Test*.java",

	// Rust: unit tests are almost always an inline "#[cfg(test)] mod tests"
	// in the same file as the code they test, which no file-level pattern
	// can single out without also excluding that file's real source --  so
	// there is deliberately no "*_test.rs" entry here, unlike Go's identical-
	// looking convention. Integration tests are the one Rust convention a
	// file-level pattern *can* single out: cargo compiles every file
	// directly under a crate's own top-level tests/ directory as its own
	// separate test crate, never as part of the library/binary under test.
	"**/tests/*.rs",

	// C/C++: no single dominant convention, but "test_" / "_test" around the
	// base name (mirroring Go's and Python's own) is the common one.
	"*_test.c",
	"test_*.c",
	"*_test.cpp",
	"test_*.cpp",
}

// DefaultJunkFilePatterns are files that are never real source no matter
// what their extension claims -- distinct from defaultTestPatterns (those
// are real source, just not production code) in that these are not valid
// content at all.
//
// "._*" is the AppleDouble sidecar macOS writes next to a file ("._foo.go"
// beside "foo.go") on a filesystem that cannot store its extended
// attributes and resource fork natively -- common on an external drive, a
// network share, or a zip extracted from a Mac, all ways a repository ends
// up on a non-Mac machine with these still attached. It is binary (a
// resource fork, not text), so a walk that tries to lex one as source hits
// raw NUL bytes and invalid UTF-8 rather than a parse error with a clear
// cause.
var DefaultJunkFilePatterns = []string{
	"._*",
}

// NewExcludeSet builds the file-level exclude matcher Index checks
// before -- and merges with -- a project's own .minerignore (see
// Index and LoadMinerignore): defaultTestPatterns and
// DefaultJunkFilePatterns above unless withDefaults is false, plus extra
// patterns in .gitignore glob syntax.
//
// Mirrors NewIgnoreSet's two knobs for the same reason: extending the
// defaults is the common case (a project with its own build-generated or
// vendored source it wants left out of the graph, via --exclude), while
// replacing them outright is rare but real -- a project whose "*_test.go"
// files are hand-written fixtures it actually wants indexed, which it can
// get either by passing withDefaults=false here or, per-pattern, by
// negating a specific default in its own .minerignore (e.g. "!*_test.go").
func NewExcludeSet(withDefaults bool, extra ...string) *Gitignore {
	g := &Gitignore{}
	if withDefaults {
		g.AddPatterns(defaultTestPatterns, "")
		g.AddPatterns(DefaultJunkFilePatterns, "")
	}
	g.AddPatterns(extra, "")
	return g
}
