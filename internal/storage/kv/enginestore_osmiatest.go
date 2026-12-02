//go:build osmiatest

package kv

import "github.com/osmiadb/osmia/internal/storage/kv/internal/engine"

// skipReport is the deliberate defect of the tests that makes the owner
// goroutine end after a break without OnBroken. Only the test-only build
// has it.
var skipReport bool

// SetStepHook sets the function that the storage engine of each Store of the
// process calls before each step, with the name of its kind in
// StepKindNames, and after the step with "". It runs on the goroutine of
// the step. A nil fn removes it. Only the test-only build has it.
func SetStepHook(fn func(kind string)) {
	if fn == nil {
		engine.SetStepHook(nil)
		return
	}
	engine.SetStepHook(func(k engine.StepKind) {
		name := ""
		if i, ok := kindIndex(k); ok {
			name = StepKindNames[i]
		}
		fn(name)
	})
}
