package syntax

// reserved maps each reserved word to itself. A reserved word is a name only in
// double quotes. Another keyword is a name at the places where the grammar
// does not expect that keyword.
var reserved = map[string]string{
	"ALL":        "ALL",
	"AND":        "AND",
	"ARRAY":      "ARRAY",
	"AS":         "AS",
	"ASC":        "ASC",
	"CASE":       "CASE",
	"CAST":       "CAST",
	"CHECK":      "CHECK",
	"CONSTRAINT": "CONSTRAINT",
	"CREATE":     "CREATE",
	"CROSS":      "CROSS",
	"DEFAULT":    "DEFAULT",
	"DESC":       "DESC",
	"DISTINCT":   "DISTINCT",
	"DO":         "DO",
	"ELSE":       "ELSE",
	"END":        "END",
	"FALSE":      "FALSE",
	"FOR":        "FOR",
	"FROM":       "FROM",
	"GRANT":      "GRANT",
	"GROUP":      "GROUP",
	"HAVING":     "HAVING",
	"IN":         "IN",
	"INNER":      "INNER",
	"INTO":       "INTO",
	"IS":         "IS",
	"JOIN":       "JOIN",
	"LEFT":       "LEFT",
	"LIKE":       "LIKE",
	"LIMIT":      "LIMIT",
	"NOT":        "NOT",
	"NULL":       "NULL",
	"OFFSET":     "OFFSET",
	"ON":         "ON",
	"OR":         "OR",
	"ORDER":      "ORDER",
	"PRIMARY":    "PRIMARY",
	"RETURNING":  "RETURNING",
	"SELECT":     "SELECT",
	"TABLE":      "TABLE",
	"THEN":       "THEN",
	"TO":         "TO",
	"TRUE":       "TRUE",
	"UNION":      "UNION",
	"UNIQUE":     "UNIQUE",
	"WHEN":       "WHEN",
	"WHERE":      "WHERE",
	"WITH":       "WITH",
}

// maxReservedLen is the length of the longest reserved word.
const maxReservedLen = len("CONSTRAINT")

// reservedWord returns the reserved word that the unquoted identifier s
// spells, in upper case, and true. It returns false when s is not a reserved
// word. Keywords do not depend on case.
func reservedWord(s string) (string, bool) {
	if len(s) > maxReservedLen {
		return "", false
	}
	var buf [maxReservedLen]byte
	for i := range len(s) {
		c := s[i]
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		buf[i] = c
	}
	// The conversion in the index of a map does not allocate, and the value
	// is a constant, so the lookup allocates nothing.
	w, ok := reserved[string(buf[:len(s)])]
	return w, ok
}
