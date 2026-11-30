package db

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	"github.com/siherrmann/miner/store"
)

// readGoModModulePath reads the `module` line from the go.mod at the store
// path p, returning "" if it can't be read or has none. Shared by
// resolveGoModule (the project's own go.mod) and loadGoWorkspace (every
// member module's go.mod, when indexing from a workspace root -- see
// go.work's own doc comment on why that's a second, distinct case).
func readGoModModulePath(ctx context.Context, st store.Store, p string) string {
	data, err := st.Read(ctx, p)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

// resolveGoModule reads the module path from go.mod at the project root
// (".", matching cleaner's own root assumption), caching it on db for the
// life of the process since it can't change mid-run. A project with no
// go.mod (or an unparseable one) has no local module prefix of its own --
// resolveGoImportPath still checks a go.work workspace first (see
// loadGoWorkspace), so this returning "" only means External once that's
// also come up empty.
func (db *DB) resolveGoModule(ctx context.Context) string {
	if db.goModuleLoaded {
		return db.goModulePath
	}
	db.goModuleLoaded = true
	db.goModulePath = readGoModModulePath(ctx, db.Layout.Store, "go.mod")
	return db.goModulePath
}

// loadGoWorkspace reads go.work at the indexed root (if there is one) and
// resolves each of its `use` directories to the module path its own
// go.mod declares -- cached on db for the life of the process, same
// reasoning as resolveGoModule.
//
// This is the case resolveGoModule alone can't cover: a project like this
// one, made of several sibling modules (coder, miner, modelrunner, ...)
// tied together by one go.work rather than a single go.mod, indexed from
// that shared root. Without this, every cross-module import (coder's own
// `github.com/siherrmann/modelrunner/...`, say) had no module path to
// match against at all and fell straight to External -- which meant every
// real cross-module call also fell all the way through callTarget's
// rules to the bare-name fallback, degrading a workspace-rooted index
// into almost entirely Approximate edges with implausible weights (common
// short names -- New, Run, Get -- colliding across every sibling module at
// once). A project indexed at one module's own root (the common case) has
// no go.work at all, so this simply returns nil and resolveGoModule's
// single go.mod is the only source, exactly as before.
func (db *DB) loadGoWorkspace(ctx context.Context) map[string]string {
	if db.goWorkspaceLoaded {
		return db.goWorkspaceModules
	}
	db.goWorkspaceLoaded = true

	data, err := db.Layout.Store.Read(ctx, "go.work")
	if err != nil {
		return nil
	}

	modules := make(map[string]string)
	for _, dir := range parseGoWorkUse(string(data)) {
		if modPath := readGoModModulePath(ctx, db.Layout.Store, storePath(path.Join(dir, "go.mod"))); modPath != "" {
			modules[modPath] = filepath.Clean(dir)
		}
	}
	db.goWorkspaceModules = modules
	return modules
}

// parseGoWorkUse extracts every directory named in go.work's `use`
// directive(s) -- either the single-line `use ./dir` form or a
// parenthesized `use (\n ./a\n ./b\n)` block, the same two shapes Go
// itself accepts. This is deliberately a plain line scan, not a real
// go.work parser (golang.org/x/mod/modfile would be the correct tool for
// that) -- go.work's grammar for `use` is simple enough that duplicating
// its rules here for two directive shapes is proportionate; anything
// fancier belongs to that library, not a hand-rolled one.
func parseGoWorkUse(content string) []string {
	var dirs []string
	inBlock := false
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		switch {
		case inBlock:
			if line == ")" {
				inBlock = false
				continue
			}
			dirs = append(dirs, line)
		case line == "use (":
			inBlock = true
		case strings.HasPrefix(line, "use "):
			dirs = append(dirs, strings.TrimSpace(strings.TrimPrefix(line, "use")))
		}
	}
	return dirs
}

// resolveGoImportPath maps a Go import path to a local directory when it
// falls under a workspace member module (see loadGoWorkspace) or this
// project's own single module (resolveGoModule), or reports it External
// (stdlib or a real third-party dependency) otherwise. It resolves to a
// *directory*, not a file: an import path names a package, which can span
// several files -- callTarget's caller (resolveImportedTarget) is what
// narrows that down to one file, when it can.
//
// `replace`/vendor directives in go.mod aren't consulted -- a replaced
// import still resolves by its written path, which is honest (that's what
// the source says) even when go.mod quietly points it elsewhere; see
// GRAPH-VIEW-PLAN.md §9.
func (db *DB) resolveGoImportPath(ctx context.Context, path string) (dir string, external bool) {
	for modPath, modDir := range db.loadGoWorkspace(ctx) {
		if path == modPath {
			return filepath.ToSlash(modDir), false
		}
		if rest, ok := strings.CutPrefix(path, modPath+"/"); ok {
			return filepath.ToSlash(filepath.Join(modDir, rest)), false
		}
	}

	module := db.resolveGoModule(ctx)
	if module == "" {
		return "", true
	}
	if path == module {
		return ".", false
	}
	if rest, ok := strings.CutPrefix(path, module+"/"); ok {
		return filepath.ToSlash(rest), false
	}
	return "", true
}
