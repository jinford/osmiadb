package bind

import (
	"fmt"
	"unicode/utf8"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// likeRule is how LIKE reads a pattern. In a pattern, % matches zero or more
// characters, _ matches one character, and each other character matches
// itself. A character is a Unicode code point, and a letter matches only
// itself, in its case.
//
// A pattern has an escape character only with ESCAPE, which gives one
// character: any character, also % or _. Without ESCAPE, no character
// escapes another; a backslash matches itself. In a pattern, the escape
// character comes only before %, _, or itself, and the pair matches the
// second character. An escape character before another character, or at
// the end of the pattern, makes the pattern not valid, as an ESCAPE of
// another length does: they fail with INVALID_VALUE, and do not match as
// text.
type likeRule struct {
	// escape is the escape character, when escapes is true.
	escape  rune
	escapes bool
	// at is the offset of the LIKE in the statement.
	at int
}

// newLikeRule returns the rule of the LIKE at the offset at whose ESCAPE
// gives escape. It fails with INVALID_VALUE when escape is not one
// character.
func newLikeRule(escape string, at int) (likeRule, error) {
	if n := utf8.RuneCountInString(escape); n != 1 {
		return likeRule{}, dberr.New(reasons.InvalidValue, fmt.Sprintf("the ESCAPE of the LIKE at the offset %d has %d characters; it has one character", at, n))
	}
	r, _ := utf8.DecodeRuneInString(escape)
	return likeRule{escape: r, escapes: true, at: at}, nil
}

// check fails with INVALID_VALUE when the pattern p has the escape
// character at its end, or before a character other than %, _, and the
// escape character.
func (l likeRule) check(p string) error {
	if !l.escapes {
		return nil
	}
	n := 0
	for i := 0; i < len(p); {
		r, w := utf8.DecodeRuneInString(p[i:])
		i += w
		n++
		if r != l.escape {
			continue
		}
		if i == len(p) {
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the pattern of the LIKE at the offset %d ends with the escape character; the escape character comes before %%, _, or itself", l.at))
		}
		c, w := utf8.DecodeRuneInString(p[i:])
		if c != '%' && c != '_' && c != l.escape {
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the pattern of the LIKE at the offset %d has the escape character as its character %d, before a character other than %%, _, and itself", l.at, n))
		}
		i += w
		n++
	}
	return nil
}

// The kinds of the parts of a pattern of LIKE.
const (
	// likeChar matches one character.
	likeChar = iota
	// likeOne is _, which matches any one character.
	likeOne
	// likeAny is %, which matches zero or more characters.
	likeAny
)

// part returns the part of the pattern p at the offset i, which is before
// the end of p: its kind, its character for likeChar, and the offset after
// it. p passed check.
func (l likeRule) part(p string, i int) (kind int, r rune, next int) {
	r, w := utf8.DecodeRuneInString(p[i:])
	switch {
	case l.escapes && r == l.escape:
		c, n := utf8.DecodeRuneInString(p[i+w:])
		return likeChar, c, i + w + n
	case r == '%':
		return likeAny, 0, i + w
	case r == '_':
		return likeOne, 0, i + w
	}
	return likeChar, r, i + w
}

// likeTurns is the number of the turns of match that it counts in its
// account at once. A turn takes about as long as a call of the account, so
// match counts a batch of turns, as the bytes of the characters that they
// read.
const likeTurns = 1024

// match reports whether the text s matches the pattern p, which passed
// check. It walks s and p from the left. At a %, it notes the place in both,
// and matches the rest of p with the rest of s. When that fails, it goes
// back to the last %, which then takes one more character of s. Going back
// to an earlier % never helps: the last % can take any text that an earlier
// one could. So match uses no memory beyond its places, and its time is at
// most the product of the lengths of s and p. It counts its turns in the
// account of env, and stops with its error.
func (l likeRule) match(s, p string, env *Env) (bool, error) {
	si, pi := 0, 0
	// anyPi is the place in p after the last %, or -1 before the first.
	// anyS is the place in s where the part of p after that % starts.
	anyPi, anyS := -1, 0
	turns := 0
	for si < len(s) {
		if turns++; turns == likeTurns {
			turns = 0
			if err := env.Work.Pass(likeTurns); err != nil {
				return false, err
			}
		}
		if pi < len(p) {
			kind, r, next := l.part(p, pi)
			c, w := utf8.DecodeRuneInString(s[si:])
			switch {
			case kind == likeAny:
				anyPi, anyS, pi = next, si, next
				continue
			case kind == likeOne || c == r:
				si, pi = si+w, next
				continue
			}
		}
		if anyPi < 0 {
			return false, nil
		}
		_, w := utf8.DecodeRuneInString(s[anyS:])
		anyS += w
		si, pi = anyS, anyPi
	}
	for pi < len(p) {
		kind, _, next := l.part(p, pi)
		if kind != likeAny {
			return false, nil
		}
		pi = next
	}
	return true, nil
}
