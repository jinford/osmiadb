package lists

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// eventsRun runs eventList on a root that holds only the definition file of
// the events, with the content data.
func eventsRun(t *testing.T, data string) ([]Item, error) {
	t.Helper()
	root := fixture(t, map[string]string{eventsFile: data})
	x := &extraction{docs: &docSet{root: root}}
	eventList(x)
	return x.items, x.err
}

func TestEventListReadsTheDefinitionFile(t *testing.T) {
	items, err := eventsRun(t, "# proto-file: osmia/defs/v1/events.proto\n"+
		"# proto-message: osmia.defs.v1.EventList\n\n"+
		"events {\n  name: \"a_started\"\n  level: LEVEL_WARN\n  description: \"A { brace, a \\\" quote, and a } brace\"\n"+
		"  fields { name: \"x_id\" note: \"a } brace\" }\n  fields { name: \"y\" }\n}\n"+
		"# A comment with a { brace.\n"+
		"events <\n  name: 'b_stopped'\n  level: LEVEL_INFO\n  description: 'It\\'s { open'\n>\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []Item{
		{Kind: "event", Name: "a_started", Attrs: []Attr{{"level", "warn"}, {"fields", "x_id,y"}}, File: eventsFile, Line: 4},
		{Kind: "event", Name: "b_stopped", Attrs: []Attr{{"level", "info"}}, File: eventsFile, Line: 12},
	}
	if !slices.EqualFunc(items, want, func(a, b Item) bool {
		return a.Kind == b.Kind && a.Name == b.Name && slices.Equal(a.Attrs, b.Attrs) && a.File == b.File && a.Line == b.Line
	}) {
		t.Errorf("items = %+v, want %+v", items, want)
	}
}

func TestEventListOfTheRepository(t *testing.T) {
	it, ok := find(extractRepo(t), "event", "server_started")
	if !ok {
		t.Fatal("no event server_started")
	}
	data, err := os.ReadFile(filepath.Join(repoRoot, eventsFile))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	if it.File != eventsFile || it.Line < 1 || it.Line >= len(lines) || lines[it.Line-1] != "events {" || lines[it.Line] != `  name: "server_started"` {
		t.Errorf("server_started is at %s:%d, which is not the start of its item", it.File, it.Line)
	}
}

func TestEventListFailures(t *testing.T) {
	t.Run("no definition file", func(t *testing.T) {
		x := &extraction{docs: &docSet{root: t.TempDir()}}
		eventList(x)
		if x.err == nil || !strings.Contains(x.err.Error(), "events.txtpb") {
			t.Errorf("error = %v", x.err)
		}
	})
	t.Run("a definition file that does not parse", func(t *testing.T) {
		_, err := eventsRun(t, "events { name: \"a\" color: \"red\" }\n")
		if err == nil || !strings.Contains(err.Error(), "defs/events.txtpb: ") || !strings.Contains(err.Error(), "color") {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("an event with no name", func(t *testing.T) {
		_, err := eventsRun(t, "events { level: LEVEL_INFO }\n")
		if err == nil || !strings.Contains(err.Error(), `defs/events.txtpb:1: found an item of kind "event" with an empty name`) {
			t.Errorf("error = %v", err)
		}
	})
}
