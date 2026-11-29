// Command osmia is the single OsmiaDB binary. It runs the server and the CLI.
package main

import (
	"fmt"
	"os"

	"github.com/jinford/osmiadb/internal/testport"
)

// exitUsage is the exit code for a command that this binary does not provide,
// and for a start that fails.
const exitUsage = 2

func main() {
	if err := testport.Start(); err != nil {
		exit(exitUsage, "osmia: "+err.Error())
	}
	exit(exitUsage, "osmia: the server and the CLI subcommands are not implemented")
}

// exit writes msg to stderr, and ends the process with code.
func exit(code int, msg string) {
	if _, err := fmt.Fprintln(os.Stderr, msg); err != nil {
		os.Exit(1)
	}
	os.Exit(code)
}
