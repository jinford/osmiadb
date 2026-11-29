// Command osmia is the single OsmiaDB binary. It runs the server and the CLI.
package main

import (
	"fmt"
	"os"
)

// exitUsage is the exit code for a command that this binary does not provide.
const exitUsage = 2

func main() {
	if _, err := fmt.Fprintln(os.Stderr, "osmia: the server and the CLI subcommands are not implemented"); err != nil {
		os.Exit(1)
	}
	os.Exit(exitUsage)
}
