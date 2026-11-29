package main

import (
	"fmt"
	"regexp"
	"strconv"
)

// listRules holds, by the path of a list, the rules for the whole of the list
// that the schema cannot express. defgen generates nothing when a list breaks
// one of its rules.
var listRules = map[string]func(l *list) error{
	"defs/serverflags.txtpb":     checkServerFlags,
	"defs/serverexitcodes.txtpb": checkServerExitCodes,
}

// serverFlagRE matches the name of a server flag: "--" and then lowercase
// words joined by "-". The configuration file and the environment variables
// take the names of the flags, so a name must give a key of the file and the
// name of a variable.
var serverFlagRE = regexp.MustCompile(`^--[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

func checkServerFlags(l *list) error {
	for i, item := range l.items {
		if !serverFlagRE.MatchString(item[0]) {
			return fmt.Errorf("item %d: the flag %q must be \"--\" and then lowercase words joined by \"-\"", i+1, item[0])
		}
	}
	return nil
}

// maxExitCode is the largest exit code that a process can report.
const maxExitCode = 255

// exitCodeRE matches a decimal number with no leading zero.
var exitCodeRE = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

func checkServerExitCodes(l *list) error {
	for i, item := range l.items {
		n, err := strconv.Atoi(item[0])
		if !exitCodeRE.MatchString(item[0]) || err != nil || n > maxExitCode {
			return fmt.Errorf("item %d: the exit code %q must be a decimal number from 0 to %d with no leading zero", i+1, item[0], maxExitCode)
		}
	}
	return nil
}
