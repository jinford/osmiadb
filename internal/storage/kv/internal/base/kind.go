package base

import "fmt"

// Kind is the kind of an item. The number of each kind is the byte that the
// files hold, so it does not change.
type Kind uint8

// The kinds of an item. The zero Kind is not a kind.
const (
	// KindValue is an item with a value.
	KindValue Kind = 1
	// KindDelete is a delete mark: the key has no value.
	KindDelete Kind = 2
	// KindValueRef is an item with a reference to a value in a value file.
	KindValueRef Kind = 3
)

// Valid reports whether k is one of the kinds.
func (k Kind) Valid() bool { return k >= KindValue && k <= KindValueRef }

func (k Kind) String() string {
	switch k {
	case KindValue:
		return "value"
	case KindDelete:
		return "delete mark"
	case KindValueRef:
		return "value reference"
	}
	return fmt.Sprintf("kind %d", uint8(k))
}
