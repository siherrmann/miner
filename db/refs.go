package db

import (
	"sort"
	"strings"

	"github.com/siherrmann/miner/model"
)

// ListCaller lists every function that calls the function ref names: a bare
// name, or path:Name to pick one of several. A path:Name that names nothing
// is an error; a bare name that names nothing or several is answered for the
// name.
func (db *DB) ListCaller(ref string) (*model.CallerList, error) {
	out := &model.CallerList{Name: ref, Callers: []model.Caller{}}
	if n, err := db.resolveNode(ref); err == nil {
		out.Target, out.Name = n, n.Name
	} else if strings.Contains(ref, ":") {
		return out, err
	}
	// callerNames has a name once per call: a caller is listed once.
	seen := map[string]bool{}
	for _, c := range db.callerNames(out.Name) {
		if seen[c] {
			continue
		}
		seen[c] = true
		caller := model.Caller{Name: c}
		if node := db.findNode(c); node != nil {
			caller.FilePath, caller.Line = node.FilePath, node.Line
		}
		out.Callers = append(out.Callers, caller)
	}
	out.Locations = db.Locations(out.Name)
	if iface := db.explainingInterface(out.Name); iface != "" {
		out.Interface = iface
		out.Implementors, _ = db.typesImplementing(iface)
	}
	return out, nil
}

// callerNames returns the name of every function with a call edge to
// targetName, once per call.
func (db *DB) callerNames(targetName string) []string {
	var callers []string
	for _, edge := range db.edges {
		if edge.Type == "calls" && edge.Target == targetName {
			callers = append(callers, edge.Source)
		}
	}
	return callers
}

// ListCallee lists what the function ref names calls. ref is a bare name or
// path:Name; a path:Name that names nothing is an error.
func (db *DB) ListCallee(ref string) (*model.CalleeList, error) {
	out := &model.CalleeList{Name: ref, Callees: []model.Callee{}}
	if n, err := db.resolveNode(ref); err == nil {
		out.Name = n.Name
	} else if strings.Contains(ref, ":") {
		return out, err
	}
	seen := map[string]bool{}
	for _, e := range db.edges {
		if e.Type != "calls" || e.Source != out.Name {
			continue
		}
		key := e.Qualifier + "." + e.Target
		if seen[key] {
			continue
		}
		seen[key] = true
		c := model.Callee{Name: e.Target, Qualifier: e.Qualifier}
		if n := db.findNode(e.Target); n != nil && e.Qualifier == "" {
			c.FilePath, c.Line = n.FilePath, n.Line
		}
		out.Callees = append(out.Callees, c)
	}
	sort.Slice(out.Callees, func(i, j int) bool {
		a, b := out.Callees[i], out.Callees[j]
		return a.Qualifier+"."+a.Name < b.Qualifier+"."+b.Name
	})
	return out, nil
}

// ListImport are the import declarations of file, as written; nil for a file
// that imports nothing or whose language has no import grammar yet.
func (db *DB) ListImport(file string) []model.Import { return db.imports[file] }

// ListImporter are the imports whose path is pkg or ends in "/"+pkg, by file
// and line.
func (db *DB) ListImporter(pkg string) []model.Importer {
	pkg = strings.Trim(pkg, "/\"")
	var out []model.Importer
	for file, imps := range db.imports {
		for _, imp := range imps {
			p := strings.Trim(imp.Path, "\"")
			if p == pkg || strings.HasSuffix(p, "/"+pkg) {
				out = append(out, model.Importer{FilePath: file, Path: imp.Path, Line: imp.Line})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FilePath != out[j].FilePath {
			return out[i].FilePath < out[j].FilePath
		}
		return out[i].Line < out[j].Line
	})
	return out
}
