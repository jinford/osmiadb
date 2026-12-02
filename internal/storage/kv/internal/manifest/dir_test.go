package manifest

import (
	"bytes"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/base"
	"github.com/osmiadb/osmia/internal/storage/kv/internal/disk"
)

// TestTheOpenOfANewDirectoryRunsItsStepsInOrder checks each operation of the
// open of a directory that does not exist: it makes the directory and syncs
// the parent, takes the lock, lists the directory, and writes the empty
// manifest of the generation 1 as a switch does.
func TestTheOpenOfANewDirectoryRunsItsStepsInOrder(t *testing.T) {
	ffs := newFaultFS(vfs.NewMem())
	fsys, b := newDisk(ffs)
	d, err := Open(fsys, "kv")
	if err != nil {
		t.Fatal(err)
	}
	defer mustClose(t, d)
	m := Name(1)
	want := []string{
		"stat kv", "mkdir kv", "syncdir .", "lock kv/lock", "list kv",
		"create kv/" + m + ".tmp", "write kv/" + m + ".tmp", "sync kv/" + m + ".tmp", "close kv/" + m + ".tmp",
		"stat kv/" + m, "rename kv/" + m + ".tmp kv/" + m, "syncdir kv",
	}
	if got := ffs.record(); !slices.Equal(got, want) {
		t.Errorf("the open made the operations\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	sameState(t, "the state of a new directory", d.Current(), Empty())
	if got := list(t, ffs, "kv"); !slices.Equal(got, []string{m, LockName}) {
		t.Errorf("the directory has %v", got)
	}
	raw, err := vfs.ReadFile(ffs, "kv/"+m)
	if err != nil || !bytes.Equal(raw, Empty().Encode()) {
		t.Errorf("the manifest of the generation 1 is %x, %v", raw, err)
	}
	if b.count() != 0 {
		t.Errorf("the FS broke: %v", fsys.Err())
	}
}

// filled is a directory "kv" on a Mem with a manifest of the generation 2,
// its files, and other names that the open removes.
type filled struct {
	mem   *vfs.Mem
	state *State // the state of the generation 2
}

func newFilled(t *testing.T) filled {
	t.Helper()
	mem := vfs.NewMem()
	d := mustOpen(t, mem)
	e := newEngine(d, 1)
	e.mustStep(t, change{data: 2, values: 1, applied: "a"})
	s := e.state
	mustClose(t, d)
	put(t, mem, "kv/"+Name(1), Empty().Encode())
	put(t, mem, "kv/"+fileName(base.DataFile, "orphan").String(), []byte("orphan"))
	put(t, mem, "kv/7"+TempSuffix, []byte("temp"))
	put(t, mem, "kv/"+Name(3)+TempSuffix, []byte("manifest temp"))
	put(t, mem, "kv/junk", []byte("junk"))
	for _, dir := range []string{"kv/dir", "kv/dir/sub", "kv/" + TempDir, "kv/" + TempDir + "/sub"} {
		if err := mem.Mkdir(dir); err != nil {
			t.Fatal(err)
		}
	}
	put(t, mem, "kv/dir/sub/f", []byte("f"))
	put(t, mem, "kv/"+TempDir+"/moved", []byte("moved"))
	put(t, mem, "kv/"+TempDir+"/sub/g", []byte("g"))
	return filled{mem: mem, state: s}
}

func TestTheOpenReadsTheHighestGenerationAndRemovesEveryOtherName(t *testing.T) {
	f := newFilled(t)
	ffs := newFaultFS(f.mem)
	d, err := Open(disk.New(ffs, nil), "kv")
	if err != nil {
		t.Fatal(err)
	}
	defer mustClose(t, d)
	sameState(t, "the opened state", d.Current(), f.state)
	if got, want := d.ManifestBytes(), len(f.state.Encode()); got != want {
		t.Errorf("ManifestBytes = %d after the open, want the %d bytes of the manifest", got, want)
	}
	want := append(namesOf(f.state), TempDir)
	slices.Sort(want)
	if got := list(t, f.mem, "kv"); !slices.Equal(got, want) {
		t.Errorf("the directory has\n%v\nwant\n%v", got, want)
	}
	if got := list(t, f.mem, "kv/"+TempDir); len(got) != 0 {
		t.Errorf("the temporary area has %v, want nothing", got)
	}
	ops := ffs.record()
	sync := slices.Index(ops, "syncdir kv")
	first := slices.IndexFunc(ops, func(o string) bool { return strings.HasPrefix(o, "remove ") })
	if sync < 0 || first < 0 || sync > first {
		t.Errorf("the open synced the directory at the operation %d and removed first at %d, want the sync first:\n%s", sync, first, strings.Join(ops, "\n"))
	}
	if !slices.Contains(ops, "syncdir .") {
		t.Errorf("the open of an existing directory did not sync its parent")
	}
	// The open reads the manifest, and only stats the files that it names.
	for _, o := range ops {
		if strings.HasPrefix(o, "open ") && o != "open kv/"+Name(2) {
			t.Errorf("the open read a file other than the manifest: %s", o)
		}
	}
}

// leftByFirstOpen makes the directory "kv" on mem with each name that a
// stop of the first open of a new directory can leave, and an empty
// temporary area: the lock file, and the manifest of the generation 1 under
// its temporary name.
func leftByFirstOpen(t *testing.T, mem *vfs.Mem) {
	t.Helper()
	for _, dir := range []string{"kv", "kv/" + TempDir} {
		if err := mem.Mkdir(dir); err != nil {
			t.Fatal(err)
		}
	}
	put(t, mem, "kv/"+LockName, nil)
	put(t, mem, "kv/"+Name(1)+TempSuffix, []byte("a manifest"))
}

func TestTheOpenOfADirectoryThatAFirstOpenLeftWritesTheEmptyState(t *testing.T) {
	mem := vfs.NewMem()
	leftByFirstOpen(t, mem)
	d := mustOpen(t, mem)
	defer mustClose(t, d)
	sameState(t, "the state of a directory that a first open left", d.Current(), Empty())
	if got := list(t, mem, "kv"); !slices.Equal(got, []string{Name(1), LockName, TempDir}) {
		t.Errorf("the directory has %v", got)
	}
}

// TestADirectoryWithNoManifestAndAnotherNameIsCorruptedData adds to the names
// that a first open leaves one name that a new directory of the storage
// engine does not have. The open stops with the mark of corrupted data, and
// removes nothing: the directory has the same names, and the temporary area
// keeps what it had.
func TestADirectoryWithNoManifestAndAnotherNameIsCorruptedData(t *testing.T) {
	cases := []struct {
		name string
		add  func(t *testing.T, mem *vfs.Mem)
	}{
		{"a data file", func(t *testing.T, mem *vfs.Mem) {
			put(t, mem, "kv/"+fileName(base.DataFile, "left").String(), []byte("left"))
		}},
		{"a value file", func(t *testing.T, mem *vfs.Mem) {
			put(t, mem, "kv/"+fileName(base.ValueFile, "left").String(), []byte("left"))
		}},
		{"a file of another program", func(t *testing.T, mem *vfs.Mem) {
			put(t, mem, "kv/000042.log", []byte("an entry"))
		}},
		{"a directory", func(t *testing.T, mem *vfs.Mem) {
			if err := mem.Mkdir("kv/sub"); err != nil {
				t.Fatal(err)
			}
		}},
		{"a new data file under its temporary name", func(t *testing.T, mem *vfs.Mem) {
			put(t, mem, "kv/1"+TempSuffix, []byte("a new file"))
		}},
		{"a manifest of the generation 2 under its temporary name", func(t *testing.T, mem *vfs.Mem) {
			put(t, mem, "kv/"+Name(2)+TempSuffix, []byte("a manifest"))
		}},
		{"a file in the temporary area", func(t *testing.T, mem *vfs.Mem) {
			put(t, mem, "kv/"+TempDir+"/1"+TempSuffix, []byte("a moved memtable"))
		}},
		{"a file in place of the temporary area", func(t *testing.T, mem *vfs.Mem) {
			if err := mem.Remove("kv/" + TempDir); err != nil {
				t.Fatal(err)
			}
			put(t, mem, "kv/"+TempDir, []byte("not a directory"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mem := vfs.NewMem()
			leftByFirstOpen(t, mem)
			c.add(t, mem)
			before, inTemp := list(t, mem, "kv"), tempNames(t, mem)
			fsys, b := newDisk(mem)
			if _, err := Open(fsys, "kv"); !errors.Is(err, diskerr.ErrDataCorrupted) {
				t.Fatalf("Open = %v, want corrupted data", err)
			}
			if b.count() != 1 {
				t.Errorf("the FS broke %d times, want once", b.count())
			}
			if got := list(t, mem, "kv"); !slices.Equal(got, before) {
				t.Errorf("the failed open changed the directory from %v to %v", before, got)
			}
			if got := tempNames(t, mem); !slices.Equal(got, inTemp) {
				t.Errorf("the failed open changed the temporary area from %v to %v", inTemp, got)
			}
		})
	}
}

// tempNames returns the names in the temporary area of the directory "kv"
// on mem, or nil when it is not a directory.
func tempNames(t *testing.T, mem *vfs.Mem) []string {
	t.Helper()
	info, err := mem.Stat("kv/" + TempDir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		return nil
	}
	return list(t, mem, "kv/"+TempDir)
}

// TestAManifestThatFailsACheckStopsTheOpen breaks the manifest of the
// generation 2 in each way that the open checks. The open stops with the
// mark of corrupted data, does not go back to the manifest of the
// generation 1, and removes nothing.
func TestAManifestThatFailsACheckStopsTheOpen(t *testing.T) {
	cases := []struct {
		name   string
		damage func(t *testing.T, mem *vfs.Mem, s *State)
	}{
		{"a changed byte", func(t *testing.T, mem *vfs.Mem, _ *State) {
			raw, err := vfs.ReadFile(mem, "kv/"+Name(2))
			if err != nil {
				t.Fatal(err)
			}
			raw[len(raw)/2] ^= 1
			replace(t, mem, "kv/"+Name(2), raw)
		}},
		{"no byte", func(t *testing.T, mem *vfs.Mem, _ *State) { replace(t, mem, "kv/"+Name(2), nil) }},
		{"a newer format version", func(t *testing.T, mem *vfs.Mem, _ *State) {
			replace(t, mem, "kv/"+Name(2), (&manifest{}).header(2).emptyLevels(0).u32(0).seal())
		}},
		{"another generation", func(t *testing.T, mem *vfs.Mem, _ *State) {
			replace(t, mem, "kv/"+Name(2), Empty().Encode())
		}},
		{"a file that does not exist", func(t *testing.T, mem *vfs.Mem, s *State) {
			if err := mem.Remove("kv/" + s.Files()[0].Name.String()); err != nil {
				t.Fatal(err)
			}
		}},
		{"a file of another size", func(t *testing.T, mem *vfs.Mem, s *State) {
			replace(t, mem, "kv/"+s.Files()[1].Name.String(), []byte("short"))
		}},
		{"a directory in place of a file", func(t *testing.T, mem *vfs.Mem, s *State) {
			p := "kv/" + s.Files()[2].Name.String()
			if err := mem.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := mem.Mkdir(p); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mem := vfs.NewMem()
			d := mustOpen(t, mem)
			e := newEngine(d, 2)
			e.mustStep(t, change{data: 2, values: 1})
			s := e.state
			mustClose(t, d)
			put(t, mem, "kv/"+Name(1), Empty().Encode())
			put(t, mem, "kv/junk", []byte("junk"))
			c.damage(t, mem, s)
			before := list(t, mem, "kv")
			fsys, b := newDisk(mem)
			if _, err := Open(fsys, "kv"); !errors.Is(err, diskerr.ErrDataCorrupted) {
				t.Fatalf("Open = %v, want corrupted data", err)
			}
			if b.count() != 1 {
				t.Errorf("the FS broke %d times, want once", b.count())
			}
			if got := list(t, mem, "kv"); !slices.Equal(got, before) {
				t.Errorf("the failed open changed the directory from %v to %v", before, got)
			}
			// The lock is free again.
			if _, err := disk.New(mem, nil).Lock("kv/" + LockName); err != nil {
				t.Errorf("the failed open kept the lock: %v", err)
			}
		})
	}
}

// replace replaces the file at path on fsys with data.
func replace(t testing.TB, fsys vfs.FS, path string, data []byte) {
	t.Helper()
	if err := fsys.Remove(path); err != nil {
		t.Fatal(err)
	}
	put(t, fsys, path, data)
}

func TestTheOpenOfAFileInPlaceOfTheDirectoryIsCorruptedData(t *testing.T) {
	mem := vfs.NewMem()
	put(t, mem, "kv", []byte("a file"))
	fsys, b := newDisk(mem)
	if _, err := Open(fsys, "kv"); !errors.Is(err, diskerr.ErrDataCorrupted) || b.count() != 1 {
		t.Fatalf("Open = %v with %d breaks, want corrupted data and one break", err, b.count())
	}
}

func TestASecondOpenOfTheDirectoryFailsOnTheLock(t *testing.T) {
	mem := vfs.NewMem()
	d := mustOpen(t, mem)
	fsys, b := newDisk(mem)
	if _, err := Open(fsys, "kv"); !errors.Is(err, diskerr.ErrWriteFailed) || b.count() != 1 {
		t.Fatalf("the second Open = %v with %d breaks, want a failed write and one break", err, b.count())
	}
	mustClose(t, d)
	mustClose(t, mustOpen(t, mem))
}

// TestTheSwitchRunsItsStepsInOrder checks each operation of a switch that
// renames two new files and drops a file.
func TestTheSwitchRunsItsStepsInOrder(t *testing.T) {
	ffs := newFaultFS(vfs.NewMem())
	d, err := Open(disk.New(ffs, nil), "kv")
	if err != nil {
		t.Fatal(err)
	}
	defer mustClose(t, d)
	e := newEngine(d, 3)
	e.mustStep(t, change{data: 1})
	old := e.state
	dropped := dataNames(old)[0]
	next, news, err := e.next(change{data: 1, values: 1, drop: []base.FileName{dropped}})
	if err != nil {
		t.Fatal(err)
	}
	start := len(ffs.record())
	var atSwap []string
	err = d.Switch(next, news, func() {
		atSwap = list(t, ffs, "kv")
		if d.Current() != next {
			t.Errorf("the current state at the swap is not the next state")
		}
		e.state = next
	})
	if err != nil {
		t.Fatal(err)
	}
	m1, m2 := "kv/"+Name(old.Generation()), "kv/"+Name(next.Generation())
	var want []string
	for _, f := range news {
		want = append(want, "stat "+f.Temp)
	}
	for _, f := range news {
		want = append(want, "stat "+d.Path(f.Name), "rename "+f.Temp+" "+d.Path(f.Name))
	}
	want = append(want, "syncdir kv",
		"create "+m2+".tmp", "write "+m2+".tmp", "sync "+m2+".tmp", "close "+m2+".tmp",
		"stat "+m2, "rename "+m2+".tmp "+m2, "syncdir kv",
		"list kv", // the list in the swap
		"remove "+m1, "remove "+d.Path(dropped))
	if got := ffs.record()[start:]; !slices.Equal(got, want) {
		t.Errorf("the switch made the operations\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !slices.Contains(atSwap, Name(old.Generation())) || !slices.Contains(atSwap, Name(next.Generation())) {
		t.Errorf("at the swap, the directory has %v, want both manifests", atSwap)
	}
	if got := list(t, ffs, "kv"); !slices.Equal(got, namesOf(next)) {
		t.Errorf("after the switch, the directory has %v, want %v", got, namesOf(next))
	}
	if e.state != next || d.Current() != next {
		t.Errorf("the switch did not change the state")
	}
}

// TestTheSwitchRefusesADefect gives Switch each call that is a defect of the
// caller. The switch breaks the FS with an error that has no mark of the
// disk, does not call swap, and changes nothing on the disk.
func TestTheSwitchRefusesADefect(t *testing.T) {
	cases := []struct {
		name string
		call func(t *testing.T, e *engine) (*State, []NewFile)
	}{
		{"a state of another generation", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			return mustBuild(t, next.Edit()), news
		}},
		{"a new file that the state does not name", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			extra, _, err := e.write(base.DataFile)
			if err != nil {
				t.Fatal(err)
			}
			return next, append(news, extra)
		}},
		{"a new file that the current state names", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			return next, append(news, NewFile{Temp: news[0].Temp, Name: dataNames(e.state)[0]})
		}},
		{"a file of the state that is neither old nor new", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 2})
			return next, news[:1]
		}},
		{"a new file twice", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			return next, append(news, news[0])
		}},
		{"a new file of another size", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			b := next.Edit()
			b.s.gen--
			r := *next.Runs(0)[len(next.Runs(0))-1]
			r.files = slices.Clone(r.files)
			r.files[0].Size++
			b.SetRuns(0, append(slices.Clone(next.Runs(0)[:len(next.Runs(0))-1]), &r))
			return mustBuild(t, b), news
		}},
		{"another size for a file of the current state", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{})
			b := next.Edit()
			b.s.gen--
			r := *next.Runs(0)[0]
			r.files = slices.Clone(r.files)
			r.files[0].Size++
			b.SetRuns(0, []*Run{&r})
			return mustBuild(t, b), news
		}},
		{"a temporary name out of the directory", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			news[0].Temp = "elsewhere/1" + TempSuffix
			return next, news
		}},
		{"a temporary name with no suffix", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			news[0].Temp = strings.TrimSuffix(news[0].Temp, TempSuffix)
			return next, news
		}},
		{"a temporary name with no file", func(t *testing.T, e *engine) (*State, []NewFile) {
			next, news := mustNext(t, e, change{data: 1})
			news[0].Temp = "kv/999" + TempSuffix
			return next, news
		}},
		{"no state", func(t *testing.T, e *engine) (*State, []NewFile) { return nil, nil }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ffs := newFaultFS(vfs.NewMem())
			fsys, b := newDisk(ffs)
			d, err := Open(fsys, "kv")
			if err != nil {
				t.Fatal(err)
			}
			e := newEngine(d, 4)
			e.mustStep(t, change{data: 1})
			cur := e.state
			next, news := c.call(t, e)
			before := list(t, ffs, "kv")
			start := len(ffs.record())
			swapped := false
			err = d.Switch(next, news, func() { swapped = true })
			if err == nil || errors.Is(err, diskerr.ErrWriteFailed) || errors.Is(err, diskerr.ErrDataCorrupted) {
				t.Fatalf("Switch = %v, want a defect with no mark of the disk", err)
			}
			if swapped || d.Current() != cur || b.count() != 1 {
				t.Errorf("the switch called swap %t, changed the current state %t, and broke the FS %d times", swapped, d.Current() != cur, b.count())
			}
			if got := changesIn(ffs.record()[start:]); len(got) != 0 {
				t.Errorf("the refused switch changed the disk: %v", got)
			}
			if got := list(t, ffs, "kv"); !slices.Equal(got, before) {
				t.Errorf("the refused switch changed the directory from %v to %v", before, got)
			}
			if err := d.Close(); !errors.Is(err, fsys.Err()) {
				t.Errorf("Close after the break = %v, want the first error", err)
			}
		})
	}
}

// mustNext writes the new files of the change, and returns the next state.
func mustNext(t *testing.T, e *engine, c change) (*State, []NewFile) {
	t.Helper()
	next, news, err := e.next(c)
	if err != nil {
		t.Fatal(err)
	}
	return next, news
}

func TestNoSwitchWithoutTheSwapFunction(t *testing.T) {
	fsys, b := newDisk(vfs.NewMem())
	d, err := Open(fsys, "kv")
	if err != nil {
		t.Fatal(err)
	}
	e := newEngine(d, 5)
	next, news := mustNext(t, e, change{data: 1})
	if err := d.Switch(next, news, nil); err == nil || b.count() != 1 {
		t.Fatalf("Switch with no swap = %v with %d breaks, want a defect", err, b.count())
	}
	if err := d.Close(); err == nil {
		t.Errorf("Close after the break returned no error")
	}
}

// TestAFileAtTheFinalNameOfANewFileIsADefect puts a file at the final name
// of a new data file, and at the name of the next manifest. The switch stops
// with a defect before it renames over the file.
func TestAFileAtTheFinalNameOfANewFileIsADefect(t *testing.T) {
	for _, what := range []string{"data file", "manifest"} {
		t.Run(what, func(t *testing.T) {
			mem := vfs.NewMem()
			fsys, b := newDisk(mem)
			d, err := Open(fsys, "kv")
			if err != nil {
				t.Fatal(err)
			}
			e := newEngine(d, 6)
			next, news := mustNext(t, e, change{data: 1})
			at := d.Path(news[0].Name)
			if what == "manifest" {
				at = "kv/" + Name(next.Generation())
			}
			put(t, mem, at, []byte("there"))
			swapped := false
			err = d.Switch(next, news, func() { swapped = true })
			if err == nil || errors.Is(err, diskerr.ErrWriteFailed) || errors.Is(err, diskerr.ErrDataCorrupted) || !strings.Contains(err.Error(), "exists already") {
				t.Fatalf("Switch = %v, want a defect that the name exists", err)
			}
			if swapped || b.count() != 1 {
				t.Errorf("the switch called swap %t and broke the FS %d times", swapped, b.count())
			}
			if raw, err := vfs.ReadFile(mem, at); err != nil || string(raw) != "there" {
				t.Errorf("the switch replaced the file at the final name: %q, %v", raw, err)
			}
			if err := d.Close(); !errors.Is(err, fsys.Err()) {
				t.Errorf("Close after the break = %v, want the first error", err)
			}
		})
	}
}

func TestCreateTempMakesNamesThatTheOpenRemoves(t *testing.T) {
	mem := vfs.NewMem()
	d := mustOpen(t, mem)
	var names []string
	for i := range 4 {
		var name string
		if i%2 == 0 {
			w, err := d.CreateTemp()
			if err != nil {
				t.Fatal(err)
			}
			name = w.Name()
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
		} else {
			// A name of TempPath is a name that CreateTemp does not make,
			// and the caller makes the file.
			p, err := d.TempPath()
			if err != nil {
				t.Fatal(err)
			}
			name = p
			f, err := mem.Create(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if filepath.Dir(name) != "kv" || !strings.HasSuffix(name, TempSuffix) || slices.Contains(names, name) {
			t.Errorf("the temporary name %d is %s, after %v", i, name, names)
		}
		names = append(names, name)
	}
	mustClose(t, d)
	d = mustOpen(t, mem)
	defer mustClose(t, d)
	if got := list(t, mem, "kv"); !slices.Equal(got, namesOf(Empty())) {
		t.Errorf("after the open, the directory has %v", got)
	}
}
