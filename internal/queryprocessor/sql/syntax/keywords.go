package syntax

import "github.com/osmiadb/osmia/internal/gen/defs/reservedwords"

// reservedWord returns the reserved word that the unquoted identifier s
// spells, in upper case, and true. It returns false when s is not a reserved
// word. Keywords do not depend on case. A reserved word is a name only in
// double quotes. Another keyword is a name at the places where the grammar
// does not expect that keyword.
func reservedWord(s string) (string, bool) {
	if len(s) > reservedwords.MaxLen {
		return "", false
	}
	var buf [reservedwords.MaxLen]byte
	for i := range len(s) {
		c := s[i]
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		buf[i] = c
	}
	return reservedwords.Lookup(buf[:len(s)])
}
