package server

import (
	"errors"

	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/gen/defs/serverflags"
)

// withInMemory returns d for a server that starts with the settings of d.
// When the settings have --in-memory, it gives the server a virtual clock
// that starts at the time of the clock of d. It fails when --in-memory comes
// with a setting that needs data that persists.
func withInMemory(d Deps) (Deps, error) {
	if !d.Config.InMemory {
		return d, nil
	}
	if d.Config.BackupURL != "" {
		return Deps{}, errors.New(serverflags.InMemory.Name() + " cannot be used with " + serverflags.BackupUrl.Name() + ", because a server that does not persist data has no data to back up")
	}
	if d.Config.RaftListen != "" {
		return Deps{}, errors.New(serverflags.InMemory.Name() + " cannot be used with " + serverflags.RaftListen.Name() + ", because a node that does not persist data loses the records that Raft needs at each restart")
	}
	d.Clock = clock.NewVirtual(d.Clock)
	return d, nil
}
