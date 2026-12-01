package exec

import (
	"fmt"
	"unicode/utf8"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// nameMaxBytes is the limit of the length of the name of an object, in
// bytes.
const nameMaxBytes = 63

// checkName returns INVALID_VALUE when name, the name that a statement gives
// to a new object of the type objectType, breaks the rule of the names of
// objects: at most nameMaxBytes bytes of lowercase letters, digits, and _,
// with a lowercase letter or _ first. The rule holds for a name in quotes
// too, and the server does not read an uppercase letter as its lowercase
// letter. The parser gives no empty name.
func checkName(objectType, name string) error {
	if len(name) > nameMaxBytes {
		start := name[:nameMaxBytes]
		for !utf8.ValidString(start) {
			start = start[:len(start)-1]
		}
		//msgcheck:allow the type of an object is a constant of the callers, and the message holds the start of the name of an object, which the rule allows
		return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s that begins with %q has %d bytes, more than the limit of %d bytes of a name", objectType, start, len(name), nameMaxBytes))
	}
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case 'a' <= c && c <= 'z', c == '_', '0' <= c && c <= '9' && i > 0:
		case '0' <= c && c <= '9':
			//msgcheck:allow the type of an object is a constant of the callers, and the name of an object is allowed in an error
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s %q begins with a digit; a name begins with a lowercase letter or _", objectType, name))
		case 'A' <= c && c <= 'Z':
			//msgcheck:allow the type of an object is a constant of the callers, and the name of an object is allowed in an error
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s %q has an uppercase letter; write the name in lowercase", objectType, name))
		default:
			//msgcheck:allow the type of an object is a constant of the callers, and the name of an object is allowed in an error
			return dberr.New(reasons.InvalidValue, fmt.Sprintf("the name of the %s %q has a character that is not a lowercase letter, a digit, or _", objectType, name))
		}
	}
	return nil
}
