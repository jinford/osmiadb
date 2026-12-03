package bind

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// FromItem is an item of FROM: a source of rows, which the query joins to
// the items before it.
type FromItem struct {
	// Source gives the rows of the item.
	Source Source
	// At is the offset of the item in the text of the statement.
	At int
	// Join is the kind of the join of the item to the items before it. It
	// is the zero JoinKind for the first item.
	Join syntax.JoinKind
	// On is the condition of ON, or nil for the first item and for CROSS
	// JOIN. It reads the columns of the items up to this one.
	On *Expr
	// Columns are the columns of the item, in the order of its slots in the
	// row of the query. A column of the right item of a LEFT JOIN has the
	// type of a value that can have nothing, as the row of the query has
	// it.
	Columns []Column
}

// Source is what gives the rows of an item of FROM: *Table, *SystemView,
// *Unnest, or *WithRef.
type Source interface {
	source()
}

func (*Table) source() {}

// tableRelation returns the relation of the table t. alias is the name that
// AS gives, or nil.
func tableRelation(t Table, alias *syntax.Ident) *relation {
	r := &relation{name: t.Object, columns: make([]Column, len(t.Def.Columns)), link: t.Name}
	for i, c := range t.Def.Columns {
		r.columns[i] = Column{Name: c.Name, Type: c.Type}
	}
	if t.EveryTenant() {
		pos, _ := t.Def.ColumnIndex(t.Def.TenantColumn)
		r.tenant = pos + 1
	}
	if pk := t.Def.PrimaryKey.Columns; len(pk) == 1 {
		if pos, found := t.Def.ColumnIndex(pk[0]); found {
			r.keys = make([]uint64, len(r.columns))
			r.keys[pos] = uint64(t.Def.ID)
		}
	}
	if alias != nil {
		r.name = alias.Name
		r.qualifiers = []qualifier{{name: alias.Name}}
		return r
	}
	r.qualifiers = []qualifier{{name: t.Object}, {schema: t.Schema, name: t.Object}}
	return r
}

// tableScope returns the scope of a statement that reads the table t alone.
// alias is the name that AS gives, or nil.
func tableScope(t Table, alias *syntax.Ident) *scope {
	s := newScope(nil)
	s.put(tableRelation(t, alias))
	return s
}

// bindFrom binds the items of FROM in their order, and adds the relation of
// each to the scope sc. The condition of ON of an item reads the items up
// to it. A column of the right item of a LEFT JOIN can have nothing in the
// row of the query, so the clauses after the ON read it with the type that
// orNone gives.
func (b *binder) bindFrom(f *syntax.From, sc *scope) ([]FromItem, error) {
	if f == nil {
		return nil, nil
	}
	items := make([]FromItem, 1, 1+len(f.Joins))
	first, err := b.fromItem(f.First, sc)
	if err != nil {
		return nil, err
	}
	items[0] = FromItem{Source: first, At: f.First.Pos(), Columns: sc.relations[len(sc.relations)-1].columns}
	for _, j := range f.Joins {
		src, err := b.fromItem(j.Table, sc)
		if err != nil {
			return nil, err
		}
		r := sc.relations[len(sc.relations)-1]
		item := FromItem{Source: src, At: j.Table.Pos(), Join: j.Kind, Columns: r.columns}
		if j.On != nil {
			if item.On, err = b.condition(j.On, sc, "ON"); err != nil {
				return nil, err
			}
		}
		if j.Kind == syntax.JoinLeft {
			for i, c := range r.columns {
				r.columns[i].Type = orNone(c.Type)
			}
		}
		items = append(items, item)
	}
	return items, nil
}

// fromItem binds the item ref of FROM: it adds the relation of the item to
// the scope sc, and returns the source of its rows.
func (b *binder) fromItem(ref syntax.TableRef, sc *scope) (Source, error) {
	name, ok := ref.(*syntax.TableName)
	if !ok {
		return b.tableFunction(ref.(*syntax.TableFunc), sc)
	}
	if src, ok, err := b.withQuery(name, sc); ok || err != nil {
		return src, err
	}
	if s := name.Name.Schema; s != nil && s.Name == catalog.SystemName {
		return b.systemView(name, sc)
	}
	t, err := b.useTable(name.Name)
	if err != nil {
		return nil, err
	}
	r := tableRelation(t, name.Alias)
	r.at = name.Pos()
	if err := sc.add(r, name.Pos()); err != nil {
		return nil, err
	}
	if name.Alias != nil {
		t.As = name.Alias.Name
	}
	return &t, nil
}
