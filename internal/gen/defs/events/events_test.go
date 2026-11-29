package events

import (
	"log/slog"
	"slices"
	"testing"
)

func TestRecordOfAnEvent(t *testing.T) {
	r := DiskSpaceLow(slog.Int64Value(10), slog.Int64Value(20))
	if r.Event() != "disk_space_low" || r.Level() != slog.LevelWarn {
		t.Errorf("DiskSpaceLow gives the event %q at the level %v", r.Event(), r.Level())
	}
	want := []slog.Attr{slog.Int64("disk_free_bytes", 10), slog.Int64("disk_write_stop_bytes", 20)}
	if got := r.Fields(); !slices.EqualFunc(got, want, slog.Attr.Equal) {
		t.Errorf("DiskSpaceLow gives the fields %v, want %v", got, want)
	}
	r.Fields()[0] = slog.Int64("changed", 0)
	if got := r.Fields(); !slices.EqualFunc(got, want, slog.Attr.Equal) {
		t.Errorf("a change to the result of Fields changed the record: %v", got)
	}
}

func TestRecordOfAnEventWithNoFields(t *testing.T) {
	r := BugDetected()
	if r.Event() != "bug_detected" || r.Level() != slog.LevelError || len(r.Fields()) != 0 {
		t.Errorf("BugDetected gives %q at the level %v with the fields %v", r.Event(), r.Level(), r.Fields())
	}
}

func TestZeroRecordHasNoEvent(t *testing.T) {
	var r Record
	if r.Event() != "" || len(r.Fields()) != 0 {
		t.Errorf("the zero Record has the event %q and the fields %v", r.Event(), r.Fields())
	}
}
