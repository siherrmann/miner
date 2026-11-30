package miner

import (
	"context"
	"math"

	"github.com/siherrmann/miner/model"
)

// ListCaller lists every function that calls the function ref names.
func (m *Miner) ListCaller(ctx context.Context, ref string) (*model.CallerList, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListCaller(ref)
}

// ListCallee lists what the function ref names calls.
func (m *Miner) ListCallee(ctx context.Context, ref string) (*model.CalleeList, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListCallee(ref)
}

// GetImplementation checks whether the type typeName fulfills the interface
// iface by method name, and lists the methods it is missing.
func (m *Miner) GetImplementation(ctx context.Context, iface, typeName string) (*model.Implementation, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.GetImplementation(iface, typeName)
}

// ListImplementation lists the types that fulfill the interface iface by
// method name.
func (m *Miner) ListImplementation(ctx context.Context, iface string) (*model.Implementation, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.GetImplementation(iface, "")
}

// ListImport lists the import declarations of the file, as written.
func (m *Miner) ListImport(ctx context.Context, file string) ([]model.Import, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListImport(file), nil
}

// ListImporter lists the imports of the package pkg, by file and line.
func (m *Miner) ListImporter(ctx context.Context, pkg string) ([]model.Importer, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListImporter(pkg), nil
}

// ListSymbol lists the top-level declarations of the file in source order.
func (m *Miner) ListSymbol(ctx context.Context, file string) ([]model.Symbol, error) {
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListSymbol(ctx, file), nil
}

// ListName lists the names of the index of the kind filter.Kind, with
// filter.Like those close to it, closest first.
func (m *Miner) ListName(ctx context.Context, filter model.NameFilter) ([]string, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	if filter.Like != "" {
		limit := filter.Limit
		if limit == 0 {
			limit = math.MaxInt
		}
		return d.SimilarName(filter.Like, filter.Kind, limit), nil
	}
	names := d.ListName(ctx, filter.Kind)
	if filter.Limit > 0 && len(names) > filter.Limit {
		names = names[:filter.Limit]
	}
	return names, nil
}

// ListVariable lists the variables named filter.Name, those of the function
// filter.Scope when it is set.
func (m *Miner) ListVariable(ctx context.Context, filter model.VariableFilter) ([]*model.Node, error) {
	if err := model.Validate(&filter, model.TagList); err != nil {
		return nil, err
	}
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListVariable(filter.Name, filter.Scope), nil
}

// ListUsage lists the lines of the function scope that use the variable.
func (m *Miner) ListUsage(ctx context.Context, variable, scope string) ([]int, error) {
	if err := model.Validate(&model.VariableFilter{Name: variable, Scope: scope}, model.TagList); err != nil {
		return nil, err
	}
	d, err := m.graph(ctx)
	if err != nil {
		return nil, err
	}
	return d.ListUsage(ctx, variable, scope)
}
