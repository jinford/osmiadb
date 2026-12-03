package bind

import (
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/systemviews"
)

// Each column of the list of the system views, of a view and of the rows of
// EXPLAIN, gets the type that the list writes for it, with Nullable and the
// type of the elements of an Array.
func TestListColumnsGivesTheTypesOfTheList(t *testing.T) {
	t.Parallel()
	lists := [][]systemviews.Column{systemviews.ExplainColumns()}
	for _, v := range systemviews.All() {
		lists = append(lists, v.Columns())
	}
	for _, cols := range lists {
		got := ListColumns(cols)
		for i, c := range cols {
			if got[i].Name != c.Name() || got[i].Type.String() != c.TypeName() {
				t.Errorf("ListColumns gives the column %s the type %s; want the column %s of the type %s", got[i].Name, got[i].Type, c.Name(), c.TypeName())
			}
		}
	}
}
