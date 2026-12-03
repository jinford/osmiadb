package bind

// The functions of the strings and the bytes.

func init() {
	register(
		function{name: "byte_length"},
		function{name: "char_length"},
		function{name: "lower"},
		function{name: "substring"},
		function{name: "trim"},
		function{name: "upper"},
	)
}
