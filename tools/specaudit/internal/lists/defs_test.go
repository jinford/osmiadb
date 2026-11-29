package lists

import (
	"slices"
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
