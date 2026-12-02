package keyenc

import "github.com/osmiadb/osmia/internal/gen/defs/keys"

// HasFirstPart reports whether Group has a choice for the first part of the
// kind k.
func HasFirstPart(k keys.Kind) bool {
	_, ok := firstParts[k]
	return ok
}
