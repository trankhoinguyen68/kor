package index

import (
	"slices"

	"github.com/omelas-tech/kor/internal/query"
)

// Suggest returns the definition that would serve q: its equality fields, then
// its ordering. It reports false for a query no index of ours can serve.
func Suggest(q *query.Query) (Def, bool) {
	if q.CollectionID == "" || q.Nearest != nil {
		return Def{}, false
	}
	eq, _, in, ok := splitFilters(q)
	if !ok {
		return Def{}, false
	}
	d := Def{CollectionID: q.CollectionID, Group: q.AllDescendants}
	contains, _ := containsPath(q)
	add := func(path string) {
		d.Fields = append(d.Fields, Field{Path: path, Contains: path == contains})
	}
	paths := make([]string, 0, len(eq))
	for p := range eq {
		paths = append(paths, p)
	}
	slices.Sort(paths) // the same index whatever order the filters came in
	for _, p := range paths {
		add(p)
	}
	if in != nil {
		if _, dup := eq[in.path]; !dup {
			d.Fields = append(d.Fields, Field{Path: in.path, Contains: in.contains})
		}
	}
	for _, o := range q.Order {
		if o.IsName {
			break
		}
		d.Fields = append(d.Fields, Field{Path: o.Path.String(), Desc: o.Dir == query.Desc})
	}
	if len(d.Fields) == 0 {
		return Def{}, false
	}
	// The planner decides, not this function: an index it would not use is
	// work on every write for nothing.
	if _, ok := For(q, []Def{d}, map[int64]bool{d.ID(): true}); !ok {
		return Def{}, false
	}
	return d, true
}
