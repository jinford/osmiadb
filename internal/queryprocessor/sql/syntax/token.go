package syntax

// tokenKind is the kind of a token.
type tokenKind uint8

const (
	tEOF tokenKind = iota
	tIdent
	tQuotedIdent
	tKeyword
	tInt
	tDecimal
	tFloat
	tString
	tBytes
	tParam
	tComma
	tSemicolon
	tDot
	tLParen
	tRParen
	tLBracket
	tRBracket
	tPlus
	tMinus
	tStar
	tSlash
	tPercent
	tEq
	tNe
	tLt
	tLe
	tGt
	tGe
	tConcat
	tArrow
	tArrowText
	tFatArrow
)

// kindNames are the names of the kinds of the tokens. An error names the
// kind of a token and never its text, because the text can be a data value.
var kindNames = [...]string{
	tEOF:         "the end of the statement",
	tIdent:       "a name",
	tQuotedIdent: "a quoted name",
	tKeyword:     "a reserved word",
	tInt:         "an integer literal",
	tDecimal:     "a decimal literal",
	tFloat:       "a float literal",
	tString:      "a string literal",
	tBytes:       "a bytes literal",
	tParam:       "a parameter",
	tComma:       "','",
	tSemicolon:   "';'",
	tDot:         "'.'",
	tLParen:      "'('",
	tRParen:      "')'",
	tLBracket:    "'['",
	tRBracket:    "']'",
	tPlus:        "'+'",
	tMinus:       "'-'",
	tStar:        "'*'",
	tSlash:       "'/'",
	tPercent:     "'%'",
	tEq:          "'='",
	tNe:          "'!='",
	tLt:          "'<'",
	tLe:          "'<='",
	tGt:          "'>'",
	tGe:          "'>='",
	tConcat:      "'||'",
	tArrow:       "'->'",
	tArrowText:   "'->>'",
	tFatArrow:    "'=>'",
}

func (k tokenKind) String() string { return kindNames[k] }

// token is one token of a statement.
type token struct {
	kind tokenKind
	// pos is the byte offset of the first byte of the token in the
	// statement, and end the offset after its last byte.
	pos, end int
	// text is the name of an identifier without its quotes, the value of a
	// string literal without its quotes and escapes, the digits of a bytes
	// literal, or the text of a number. A reserved word has its text in
	// upper case.
	text string
}
