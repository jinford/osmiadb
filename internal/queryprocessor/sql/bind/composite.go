package bind

// The parts of the values of an Array, a Struct, and a Map: the subscript
// [i] of an Array and [k] of a Map, the fields of a Struct, and the
// functions of the arrays.

func init() {
	register(
		function{name: "has"},
		function{name: "has_all"},
		function{name: "has_any"},
		function{name: "length"},
	)
}

// indexRule returns the rule of the postfix operator [i]. It fails with
// UNIMPLEMENTED: this server does not run it.
func indexRule() (postfixRule, error) {
	return nil, notBuilt("this server does not build arrays")
}
