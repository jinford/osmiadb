package engine

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/storage/kv/internal/manifest"
)

// CheckFiles returns an error unless the directory of e holds exactly the
// manifest of the current state, the files that it names and the files that
// the states of the snapshots open name, the lock file, and the temporary
// area when it exists. The temporary area must hold exactly the files of the
// moved memtables that the snapshots open hold.
func CheckFiles(e *Engine, open []*Snapshot) error { return e.checkFiles(open) }

func (e *Engine) checkFiles(open []*Snapshot) error {
	e.mu.Lock()
	cur := e.state
	e.mu.Unlock()
	names, err := e.fs.List(e.path)
	if err != nil {
		return err
	}
	want := map[string]bool{manifest.Name(cur.Generation()): true, manifest.LockName: true}
	for _, f := range cur.Files() {
		want[f.Name.String()] = true
	}
	for _, s := range open {
		for _, f := range s.state.Files() {
			want[f.Name.String()] = true
		}
	}
	if err := e.checkTemp(names, open); err != nil {
		return err
	}
	var extra []string
	for _, n := range names {
		if !want[n] && n != manifest.TempDir {
			extra = append(extra, n)
		}
		delete(want, n)
	}
	if len(extra) > 0 || len(want) > 0 {
		var missing []string
		for n := range want {
			missing = append(missing, n)
		}
		slices.Sort(missing)
		return fmt.Errorf("the directory %s has the names %q that nothing keeps, and lacks the names %q", e.path, extra, missing)
	}
	return nil
}
