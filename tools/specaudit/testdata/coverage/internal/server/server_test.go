package server

import (
	"testing"

	"example.com/fx/internal/gen/defs/events"
	"example.com/fx/internal/gen/defs/serverexitcodes"
)

func TestUses(t *testing.T) {
	_ = events.ServerStopped()
	_ = serverexitcodes.Code2
}
