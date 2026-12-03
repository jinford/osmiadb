package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// tableFunction binds the item f of FROM, a call of a function that returns
// rows: it adds the relation of the rows to the scope sc, and returns the
// source of the rows. This server runs no function in FROM.
func (b *binder) tableFunction(_ *syntax.TableFunc, _ *scope) (Source, error) {
	return nil, notBuilt("this server does not run the functions in FROM")
}
