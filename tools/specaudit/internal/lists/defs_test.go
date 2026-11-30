package lists

import (
	"slices"
	"strings"
	"testing"
)

func TestEventListReadsTheDefinitionFile(t *testing.T) {
	src := "# proto-file: osmia/defs/v1/events.proto\n# proto-message: osmia.defs.v1.EventList\n\n" +
		"events {\n  name: \"a_started\"\n  level: LEVEL_WARN\n  description: \"A\"\n" +
		"  fields { name: \"x_id\" type: TYPE_STRING }\n  fields { name: \"y\" type: TYPE_UNSIGNED_INTEGER }\n}\n" +
		"events {\n  name: \"b_stopped\"\n  level: LEVEL_INFO\n  description: \"B\"\n}\n"
	items, err := runDefs(t, map[string]string{eventsFile: src}, eventList)
	if err != nil {
		t.Fatal(err)
	}
	want := []Item{
		{Kind: "event", Name: "a_started", Attrs: []Attr{{"level", "warn"}, {"fields", "x_id,y"}}, File: eventsFile, Line: 5},
		{Kind: "event", Name: "b_stopped", Attrs: []Attr{{"level", "info"}}, File: eventsFile, Line: 12},
	}
	if !slices.EqualFunc(items, want, func(a, b Item) bool {
		return a.Kind == b.Kind && a.Name == b.Name && slices.Equal(a.Attrs, b.Attrs) && a.File == b.File && a.Line == b.Line
	}) {
		t.Errorf("got %+v, want %+v", items, want)
	}
}

func TestMovedListsComeFromTheDefinitionFiles(t *testing.T) {
	all := extractRepo(t)
	cases := []struct {
		kind, name, file, def string
	}{
		{"server_flag", "--config", serverFlagsFile, "none"},
		{"server_flag", "--data-dir", serverFlagsFile, "./osmia-data"},
		{"server_flag", "--raft-advertise", serverFlagsFile, "the same as --raft-listen"},
		{"server_exit_code", "0", exitCodesFile, ""},
		{"event", "audit", eventsFile, ""},
	}
	for _, c := range cases {
		it, ok := find(all, c.kind, c.name)
		if !ok {
			t.Errorf("no item %s %q", c.kind, c.name)
			continue
		}
		if it.File != c.file || it.Line == 0 {
			t.Errorf("%s %q is at %s:%d, want a line of %s", c.kind, c.name, it.File, it.Line, c.file)
		}
		if got := attr(it, "default"); c.def != "" && !slices.Equal(got, []string{c.def}) {
			t.Errorf("%s %q has the default %q, want %q", c.kind, c.name, got, c.def)
		}
	}
}

func TestExitCodeListFailures(t *testing.T) {
	src := "exit_codes {\n  code: 3\n  meaning: \"x\"\n}\n"
	if items, err := runDefs(t, map[string]string{exitCodesFile: src}, exitCodeList); err != nil || len(items) != 1 || items[0].Line != 2 {
		t.Errorf("exitCodeList = %+v, %v", items, err)
	}
	src = "exit_codes {\n  code: 2\n  meaning: \"x\"\n  go_runtime: true\n}\n"
	if items, err := runDefs(t, map[string]string{exitCodesFile: src}, exitCodeList); err != nil || len(items) != 1 || !slices.Contains(items[0].Attrs, GoRuntime) {
		t.Errorf("exitCodeList of a code of the Go runtime = %+v, %v, want the attribute %v", items, err, GoRuntime)
	}
	_, err := runDefs(t, map[string]string{exitCodesFile: "exit_codes { code: 3 }\n"}, exitCodeList)
	if err == nil || !strings.Contains(err.Error(), `defs/serverexitcodes.txtpb: found no line "code: 3" for the item "3"`) {
		t.Errorf("error = %v", err)
	}
}

func TestServerFlagNamesNeedTheDefinitionFile(t *testing.T) {
	_, err := runDefs(t, map[string]string{}, cliFlags)
	if err == nil || !strings.Contains(err.Error(), "read the definition file defs/serverflags.txtpb: open") {
		t.Errorf("error = %v", err)
	}
}
