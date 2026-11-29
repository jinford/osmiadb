//go:build osmiatest

package vfs_test

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jinford/osmiadb/internal/vfs"
)

func init() {
	disks = append(disks,
		disk{"recording", func(t *testing.T) (vfs.FS, string) {
			r := vfs.NewRecording(vfs.NewMem())
			must(t, vfs.MkdirAll(r, "/test/dir"))
			return r, "/test/dir"
		}},
		disk{"fault", func(t *testing.T) (vfs.FS, string) {
			f := vfs.NewFault(vfs.NewMem(), func(vfs.Class, string) error { return nil })
			must(t, vfs.MkdirAll(f, "/test/dir"))
			return f, "/test/dir"
		}},
	)
}

// crash returns the disk that a crash of r at the boundary leaves.
func crash(t *testing.T, r *vfs.Recording, boundary int, c vfs.Crash) *vfs.Mem {
	t.Helper()
	m, err := r.Crash(boundary, c)
	must(t, err)
	return m
}

// now returns the boundary of r after its last operation.
func now(r *vfs.Recording) int { return len(r.Ops()) }

// tree returns each file and each directory of the disk, by its path. The
// value of a file is its data. The value of a directory is "dir".
func tree(t *testing.T, fsys vfs.FS) map[string]string {
	t.Helper()
	got := map[string]string{}
	var walk func(dir string)
	walk = func(dir string) {
		names, err := fsys.List(dir)
		must(t, err)
		for _, n := range names {
			p := filepath.Join(dir, n)
			info, err := fsys.Stat(p)
			must(t, err)
			if info.IsDir() {
				got[p] = "dir"
				walk(p)
				continue
			}
			got[p] = readFile(t, fsys, p)
		}
	}
	walk("/")
	return got
}

// treeString returns the tree in a form to print.
func treeString(tree map[string]string) string {
	var b strings.Builder
	for _, p := range slices.Sorted(maps.Keys(tree)) {
		fmt.Fprintf(&b, "%s=%q ", p, tree[p])
	}
	return b.String()
}

func wantTree(t *testing.T, what string, fsys vfs.FS, want map[string]string) {
	t.Helper()
	if got := tree(t, fsys); !maps.Equal(got, want) {
		t.Errorf("%s: disk = %s, want %s", what, treeString(got), treeString(want))
	}
}

func TestRecordingLosesUnsyncedWrites(t *testing.T) {
	r := vfs.NewRecording(vfs.NewMem())
	f, err := r.Create("/f")
	must(t, err)
	syncDir(t, r, "/")
	_, err = f.Write([]byte("abc"))
	must(t, err)
	must(t, f.Sync())
	synced := now(r)
	_, err = f.Write([]byte("def"))
	must(t, err)
	must(t, f.Truncate(5))
	unsynced := now(r)

	wantTree(t, "power loss after the sync", crash(t, r, synced, vfs.LoseUnsynced), map[string]string{"/f": "abc"})
	wantTree(t, "power loss after the unsynced write and truncate", crash(t, r, unsynced, vfs.LoseUnsynced), map[string]string{"/f": "abc"})
	wantTree(t, "process crash after the unsynced write and truncate", crash(t, r, unsynced, vfs.KeepUnsynced), map[string]string{"/f": "abcde"})

	must(t, f.Sync())
	closeFile(t, f)
	wantTree(t, "power loss after the second sync", crash(t, r, now(r), vfs.LoseUnsynced), map[string]string{"/f": "abcde"})
}

func TestRecordingTearsWrites(t *testing.T) {
	r := vfs.NewRecording(vfs.NewMem())
	writeFile(t, r, "/f", "aaaaaaaa", true)
	syncDir(t, r, "/")
	f, err := r.OpenReadWrite("/f")
	must(t, err)
	_, err = f.Write([]byte("bbbbbbbbbb"))
	must(t, err)
	closeFile(t, f)
	tear := func(n int) vfs.Crash {
		return func(_ int, op vfs.Op) vfs.Fate {
			if op.Kind == vfs.OpWrite {
				return vfs.Fate{Keep: true, Torn: n}
			}
			return vfs.Fate{}
		}
	}
	wantTree(t, "a write torn after 3 bytes", crash(t, r, now(r), tear(3)), map[string]string{"/f": "bbbaaaaa"})
	wantTree(t, "a write torn after 9 bytes", crash(t, r, now(r), tear(9)), map[string]string{"/f": "bbbbbbbbb"})
}

func TestRecordingLosesCreationsBeforeADirectorySync(t *testing.T) {
	r := vfs.NewRecording(vfs.NewMem())
	must(t, r.Mkdir("/d"))
	syncDir(t, r, "/")
	must(t, r.Mkdir("/d/sub"))
	writeFile(t, r, "/d/f", "data", true)
	must(t, r.Link("/d/f", "/d/g"))
	lost := now(r)
	syncDir(t, r, "/d")
	kept := now(r)

	wantTree(t, "power loss before the sync of /d", crash(t, r, lost, vfs.LoseUnsynced), map[string]string{"/d": "dir"})
	wantTree(t, "process crash before the sync of /d", crash(t, r, lost, vfs.KeepUnsynced), map[string]string{
		"/d": "dir", "/d/sub": "dir", "/d/f": "data", "/d/g": "data",
	})
	wantTree(t, "power loss after the sync of /d", crash(t, r, kept, vfs.LoseUnsynced), map[string]string{
		"/d": "dir", "/d/sub": "dir", "/d/f": "data", "/d/g": "data",
	})

	// A removal is a change of a name too.
	must(t, r.Remove("/d/g"))
	wantTree(t, "power loss before the sync of a removal", crash(t, r, now(r), vfs.LoseUnsynced), map[string]string{
		"/d": "dir", "/d/sub": "dir", "/d/f": "data", "/d/g": "data",
	})
}

func TestRecordingLosesRenamesBeforeADirectorySync(t *testing.T) {
	r := vfs.NewRecording(vfs.NewMem())
	writeFile(t, r, "/meta", "old", true)
	writeFile(t, r, "/meta.tmp", "new", true)
	syncDir(t, r, "/")
	must(t, r.Rename("/meta.tmp", "/meta"))
	renamed := now(r)
	syncDir(t, r, "/")

	wantTree(t, "power loss before the sync of the directory", crash(t, r, renamed, vfs.LoseUnsynced), map[string]string{"/meta": "old", "/meta.tmp": "new"})
	wantTree(t, "process crash before the sync of the directory", crash(t, r, renamed, vfs.KeepUnsynced), map[string]string{"/meta": "new"})
	wantTree(t, "power loss after the sync of the directory", crash(t, r, now(r), vfs.LoseUnsynced), map[string]string{"/meta": "new"})
}

func TestRecordingMakesEachNameOfARenameDurableInItsOwnDirectory(t *testing.T) {
	r := vfs.NewRecording(vfs.NewMem())
	must(t, r.Mkdir("/a"))
	must(t, r.Mkdir("/b"))
	writeFile(t, r, "/a/f", "f", true)
	syncDir(t, r, "/a")
	syncDir(t, r, "/")
	must(t, r.Rename("/a/f", "/b/f"))
	syncDir(t, r, "/b")
	wantTree(t, "power loss after the sync of only the new directory", crash(t, r, now(r), vfs.LoseUnsynced), map[string]string{
		"/a": "dir", "/b": "dir", "/a/f": "f", "/b/f": "f",
	})
	syncDir(t, r, "/a")
	wantTree(t, "power loss after the sync of both directories", crash(t, r, now(r), vfs.LoseUnsynced), map[string]string{
		"/a": "dir", "/b": "dir", "/b/f": "f",
	})
}

// replaceAtomically replaces the data of the file at name with data: it
// writes a temporary file, syncs it, renames it over name, and syncs the
// directory. It skips the sync of the file when syncFile is false.
func replaceAtomically(t *testing.T, fsys vfs.FS, name, data string, syncFile bool) {
	t.Helper()
	writeFile(t, fsys, name+".tmp", data, syncFile)
	must(t, fsys.Rename(name+".tmp", name))
	syncDir(t, fsys, filepath.Dir(name))
}

func TestRecordingRebuildsTheDiskAtEveryBoundary(t *testing.T) {
	start := vfs.NewMem()
	writeFile(t, start, "/meta", "old", false)
	r := vfs.NewRecording(start)
	replaceAtomically(t, r, "/meta", "new", true)

	var kinds []vfs.OpKind
	for _, op := range r.Ops() {
		kinds = append(kinds, op.Kind)
	}
	if want := []vfs.OpKind{vfs.OpCreate, vfs.OpWrite, vfs.OpSync, vfs.OpRename, vfs.OpSyncDir}; !slices.Equal(kinds, want) {
		t.Fatalf("recording = %v, want %v", r.Ops(), want)
	}
	for b := 0; b <= now(r); b++ {
		for name, c := range map[string]vfs.Crash{"power loss": vfs.LoseUnsynced, "process crash": vfs.KeepUnsynced} {
			got := readFile(t, crash(t, r, b, c), "/meta")
			if got != "old" && got != "new" {
				t.Errorf("%s at boundary %d: /meta = %q, want the old or the new data", name, b, got)
			}
		}
	}
	if got := readFile(t, crash(t, r, now(r), vfs.LoseUnsynced), "/meta"); got != "new" {
		t.Errorf("power loss after the last sync: /meta = %q, want %q", got, "new")
	}

	// Without the sync of the file, the rename can reach the disk before the
	// data does.
	r = vfs.NewRecording(start)
	replaceAtomically(t, r, "/meta", "new", false)
	if got := readFile(t, crash(t, r, now(r), vfs.LoseUnsynced), "/meta"); got != "" {
		t.Errorf("power loss after a rename of an unsynced file: /meta = %q, want empty", got)
	}
}

func TestRecordingAsksTheCrashOnlyAboutOperationsThatWereNotDurable(t *testing.T) {
	r := vfs.NewRecording(vfs.NewMem())
	writeFile(t, r, "/f", "durable", true) // 0 create, 1 write, 2 sync
	syncDir(t, r, "/")                     // 3 syncdir
	writeFile(t, r, "/g", "lost", false)   // 4 create, 5 write
	f, err := r.OpenReadWrite("/f")
	must(t, err)
	must(t, f.Truncate(1)) // 6 truncate
	must(t, f.Sync())      // 7 sync
	closeFile(t, f)
	var asked []int
	crash(t, r, now(r), func(i int, op vfs.Op) vfs.Fate {
		asked = append(asked, i)
		return vfs.Fate{}
	})
	if want := []int{4, 5}; !slices.Equal(asked, want) {
		t.Errorf("the crash was asked about the operations %v, want %v", asked, want)
	}
}

func TestRecordingKeepsTheDiskNowWhenACrashKeepsEverything(t *testing.T) {
	start := vfs.NewMem()
	writeFile(t, start, "/start", "start", false)
	r := vfs.NewRecording(start)
	must(t, vfs.MkdirAll(r, "/a/b"))
	writeFile(t, r, "/a/b/f", "0123456789", false)
	must(t, r.Link("/a/b/f", "/a/g"))
	f, err := r.OpenReadWrite("/a/g")
	must(t, err)
	_, err = f.WriteAt([]byte("xy"), 12)
	must(t, err)
	must(t, f.Truncate(13))
	closeFile(t, f)
	must(t, r.Rename("/a/b", "/c"))
	must(t, r.Remove("/start"))
	writeFile(t, r, "/start", "again", false)
	l, err := r.Lock("/LOCK")
	must(t, err)

	wantTree(t, "the last boundary", crash(t, r, now(r), vfs.KeepUnsynced), tree(t, r))
	wantTree(t, "the first boundary", crash(t, r, 0, vfs.LoseUnsynced), map[string]string{"/start": "start"})
	if n := len(r.Ops()); n == 0 {
		t.Fatal("the recording is empty")
	}

	// The disk after a crash has no locks.
	m := crash(t, r, now(r), vfs.KeepUnsynced)
	l2, err := m.Lock("/LOCK")
	must(t, err)
	closeFile(t, l2)
	closeFile(t, l)
}

func TestRecordingStartsFromACopy(t *testing.T) {
	start := vfs.NewMem()
	writeFile(t, start, "/f", "start", false)
	r := vfs.NewRecording(start)
	writeFile(t, start, "/g", "later", false)
	writeFile(t, r, "/h", "recorded", false)
	wantTree(t, "the start", start, map[string]string{"/f": "start", "/g": "later"})
	wantTree(t, "the recording", r, map[string]string{"/f": "start", "/h": "recorded"})
	wantTree(t, "power loss", crash(t, r, now(r), vfs.LoseUnsynced), map[string]string{"/f": "start"})
}

func TestRecordingRejectsABoundaryOrAFateThatDoesNotFit(t *testing.T) {
	r := vfs.NewRecording(vfs.NewMem())
	writeFile(t, r, "/f", "data", false)
	for _, b := range []int{-1, now(r) + 1} {
		_, err := r.Crash(b, vfs.LoseUnsynced)
		fails(t, fmt.Sprintf("Crash at boundary %d", b), err)
	}
	for name, fate := range map[string]vfs.Fate{
		"a torn write that is lost":    {Torn: 2},
		"a write torn after all bytes": {Keep: true, Torn: 4},
		"a write torn after -1 bytes":  {Keep: true, Torn: -1},
	} {
		_, err := r.Crash(now(r), func(_ int, op vfs.Op) vfs.Fate {
			if op.Kind == vfs.OpWrite {
				return fate
			}
			return vfs.Fate{}
		})
		fails(t, name, err)
	}
	_, err := r.Crash(now(r), func(int, vfs.Op) vfs.Fate { return vfs.Fate{Keep: true, Torn: 1} })
	fails(t, "a torn creation", err)
}
