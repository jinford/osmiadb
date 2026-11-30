package withmain

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	os.Exit(m.Run()) // want `runs the tests through`
}

func TestA(t *testing.T) {}
