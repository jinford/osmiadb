package syntax

import "github.com/osmiadb/osmia/internal/gen/defs/statements"

// SplitScript splits text into statements at each ';' that is not in a
// string literal, a bytes literal, a quoted name, or a comment. It returns
// the text of each statement without its ';', and the text after the last
// ';' as rest. It leaves out a statement that has only white space and
// comments. When rest has a literal, a quoted name, or a comment that does
// not close, rest holds it, because more text can close it.
func SplitScript(text string) (statements []string, rest string) {
	l := lexer{src: text}
	start := 0
	for {
		if !skipped(func() { l.skipSpace() }) {
			return statements, text[start:]
		}
		if l.off >= len(text) {
			return statements, text[start:]
		}
		switch c := text[l.off]; c {
		case ';':
			if s := text[start:l.off]; !Blank(s) {
				statements = append(statements, s)
			}
			l.off++
			start = l.off
		case '\'', '"':
			if !skipped(func() { l.quoted(l.off, c, "") }) {
				return statements, text[start:]
			}
		default:
			l.off++
		}
	}
}

// skipped runs skip, and returns false when skip stops at text that does not
// close.
func skipped(skip func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, isErr := r.(*Error); !isErr {
				panic(r)
			}
			ok = false
		}
	}()
	skip()
	return true
}

// Blank says whether text has only white space and comments. A comment that
// does not close is not blank.
func Blank(text string) bool {
	l := lexer{src: text}
	return skipped(func() { l.skipSpace() }) && l.off >= len(text)
}

// TxControl is a statement that begins or ends an interactive transaction
// in the CLI: BEGIN [FOR TENANT '<tenant ID>'], COMMIT, or ROLLBACK. The CLI
// does not send it to the server as SQL.
type TxControl struct {
	// Kind is statements.Begin, statements.Commit, or statements.Rollback.
	Kind statements.Kind
	// Tenant is the tenant ID of BEGIN FOR TENANT.
	Tenant string
	// HasTenant says whether the statement is BEGIN FOR TENANT.
	HasTenant bool
}

// ParseTxControl reads a statement that begins with BEGIN, COMMIT, or
// ROLLBACK. ok is false when the statement begins with another word. err is
// not nil when the rest of the statement is not valid. The statement can end
// with ';'.
func ParseTxControl(sql string) (tc TxControl, ok bool, err *Error) {
	p := &parser{lex: lexer{src: sql}}
	defer func() {
		if r := recover(); r != nil {
			e, isErr := r.(*Error)
			if !isErr {
				panic(r)
			}
			tc, ok, err = TxControl{}, true, e
		}
	}()
	switch first := p.peek(); {
	case isWord(first, "BEGIN"):
		tc.Kind = statements.Begin
	case isWord(first, "COMMIT"):
		tc.Kind = statements.Commit
	case isWord(first, "ROLLBACK"):
		tc.Kind = statements.Rollback
	default:
		return TxControl{}, false, nil
	}
	p.advance()
	if tc.Kind == statements.Begin && p.acceptKeyword("FOR") {
		if !p.acceptKeyword("TENANT") {
			p.unexpected("TENANT")
		}
		tc.Tenant, tc.HasTenant = p.expect(tString).text, true
	}
	if p.peek().kind == tSemicolon {
		p.advance()
	}
	if p.peek().kind != tEOF {
		p.unexpected("the end of the statement")
	}
	return tc, true, nil
}
