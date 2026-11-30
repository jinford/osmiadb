package harness

import (
	"bufio"
	"bytes"
	"encoding/json/v2"
	"fmt"

	"github.com/jinford/osmiadb/internal/gen/defs/events"
	"github.com/jinford/osmiadb/internal/gen/defs/serverexitcodes"
)

// Stop is the record of how the DB ended in one run.
type Stop struct {
	// Want is the event that the table of the cases where the DB stops gives
	// for the faults that the run injected. It is empty when the run
	// injected no fault after which the DB stops.
	Want string `json:"want,omitempty"`
	// Stopped says that the DB stopped by itself.
	Stopped bool `json:"stopped"`
	// Killed says that the harness ended the process with SIGKILL. A kill
	// is not a stop.
	Killed bool `json:"killed,omitempty"`
	// ExitCode is the exit code of the process. It has a meaning only when
	// Stopped is true and the DB ran in its own process.
	ExitCode int `json:"exit_code,omitzero"`
	// Lines are the log lines of the process, in order.
	Lines []LogLine `json:"lines,omitempty"`
	// Cause says what the harness saw when the DB stopped.
	Cause string `json:"cause,omitempty"`
}

// LogLine is one log line of the process.
type LogLine struct {
	Level string `json:"level"`
	Event string `json:"event,omitempty"`
	// Text is the whole line.
	Text string `json:"text"`
}

// ParseLogLines reads the log lines that the process wrote to its stdout.
// Each line is one JSON object. It fails on a line that is not one.
func ParseLogLines(out []byte) ([]LogLine, error) {
	var lines []LogLine
	s := bufio.NewScanner(bytes.NewReader(out))
	s.Buffer(nil, 64<<20)
	for n := 1; s.Scan(); n++ {
		if len(bytes.TrimSpace(s.Bytes())) == 0 {
			continue
		}
		var l struct {
			Level string `json:"level"`
			Event string `json:"event"`
		}
		if err := json.Unmarshal(s.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("log line %d is not a JSON object with a string level and a string event: %w", n, err)
		}
		lines = append(lines, LogLine{Level: l.Level, Event: l.Event, Text: s.Text()})
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("read the log lines: %w", err)
	}
	return lines, nil
}

// The events of the cases where the DB stops, and the events of a stop that
// SIGTERM asks for.
var (
	stopEvents = map[string]bool{
		events.DataCorrupted("").Event():  true,
		events.WriteFailed("").Event():    true,
		events.BugDetected("").Event():    true,
		events.AuditWriteFailed().Event(): true,
	}
	asked = []string{events.ServerStopping().Event(), events.ServerStopped().Event()}
)

// CheckStop checks EL-3 on the record s of a stop. When the run injected a
// fault after which the DB stops, the DB stopped by itself with the exit code
// 1, and its last log line, which is its only error line, has the event of
// the case. When the run injected no such fault, the DB did not stop by
// itself. A stop that the design does not define is a violation of no single
// invariant.
func CheckStop(s Stop) []Violation {
	el3 := func(format string, args ...any) []Violation {
		return []Violation{{Check: CheckNameStop, Invariant: "EL-3", Message: fmt.Sprintf(format, args...)}}
	}
	if s.Want == "" {
		if s.Stopped {
			return []Violation{{Check: CheckNameStop, Message: fmt.Sprintf("the DB stopped by itself, and the run injected no fault after which the DB stops: %s", s.Cause)}}
		}
		return nil
	}
	if !stopEvents[s.Want] {
		return el3("the run expects a stop with the event %q, which is not the event of a case where the DB stops", s.Want)
	}
	if !s.Stopped {
		return el3("the DB did not stop after a fault of the case of %s", s.Want)
	}
	if want := serverexitcodes.Code1.Code(); s.ExitCode != want {
		return el3("the DB stopped after a fault of the case of %s with the exit code %d, want %d", s.Want, s.ExitCode, want)
	}
	var errorLines []LogLine
	for _, l := range s.Lines {
		if l.Level == "error" {
			errorLines = append(errorLines, l)
		}
		for _, a := range asked {
			if l.Event == a {
				return el3("the DB stopped by itself after a fault of the case of %s, and wrote the line of %s, which only a stop that SIGTERM asks for writes", s.Want, a)
			}
		}
	}
	if len(errorLines) != 1 || errorLines[0].Event != s.Want {
		return el3("the DB stopped after a fault of the case of %s, and wrote %d error lines, want 1 line of %s: %q", s.Want, len(errorLines), s.Want, errorLines)
	}
	if last := s.Lines[len(s.Lines)-1]; last.Text != errorLines[0].Text {
		return el3("the last log line of the DB is %s, want the line of %s", last.Text, s.Want)
	}
	return nil
}
