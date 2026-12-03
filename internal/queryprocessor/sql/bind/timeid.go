package bind

// The functions of the time and of the IDs.

func init() {
	register(
		function{name: "now"},
		function{name: "uuidv4", volatile: true},
		function{name: "uuidv7", volatile: true},
	)
}
