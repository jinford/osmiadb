// Package events is a stub of the generated package of the events.
package events

import "log/slog"

type Record struct{}

func (r Record) Event() string { return "" }

func ServerStarted(version, address string, settings []slog.Attr) Record { return Record{} }

func DiskSpaceLow(diskFreeBytes, diskWriteStopBytes uint64) Record { return Record{} }

func Name(e string) string { return e }
