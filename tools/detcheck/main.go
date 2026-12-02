// Command detcheck checks that the code of the State Machine does nothing
// whose result changes from run to run, where the type checker and the lint
// configuration cannot see it. It reports:
//
//   - a go statement, because the order in which goroutines run changes from
//     run to run,
//   - a select statement, because select picks among the ready cases at
//     random,
//   - a range over a map, because the order of a map changes from run to
//     run,
//   - a use of maps.Keys, maps.Values, or maps.All, except as the argument of
//     slices.Sorted, slices.SortedFunc, or slices.SortedStableFunc, for the
//     same reason.
//
// It checks every package that it gets. Run it on the packages of the State
// Machine:
//
//	go run ./tools/detcheck ./internal/storage/statemachine/...
//
// To check the files of the test-only build, set GOFLAGS=-tags=osmiatest.
// The exit code is 0 when it finds nothing, 3 when it reports a finding, and
// 1 when it cannot check the packages.
package main

import "golang.org/x/tools/go/analysis/singlechecker"

func main() { singlechecker.Main(Analyzer) }
