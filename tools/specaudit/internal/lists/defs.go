package lists

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/encoding/prototext"

	defsv1 "github.com/jinford/osmiadb/internal/gen/osmia/defs/v1"
)

// eventsFile is the definition file of the log events, from the root of the
// repository.
const eventsFile = "defs/events.txtpb"

// eventList adds the events of the definition file of the log events. The
// place in the documents holds the table that is generated from that file.
func eventList(x *extraction) {
	data, err := os.ReadFile(filepath.Join(x.docs.root, filepath.FromSlash(eventsFile)))
	if err != nil {
		x.fail(err)
		return
	}
	var list defsv1.EventList
	if err := prototext.Unmarshal(data, &list); err != nil {
		x.fail(fmt.Errorf("%s: %w", eventsFile, err))
		return
	}
	// EventList has one field, a repeated message, so each message at the
	// top level of the file is one event.
	lines := itemLines(string(data))
	for i, e := range list.GetEvents() {
		level := strings.ToLower(strings.TrimPrefix(e.GetLevel().String(), "LEVEL_"))
		var fields []string
		for _, f := range e.GetFields() {
			fields = append(fields, f.GetName())
		}
		x.addAt(eventsFile, lines[i], "event", e.GetName(), Attr{"level", level}, Attr{"fields", join(fields)})
	}
}

// itemLines returns the line of the opening brace of each message at the top
// level of a file in the Protobuf text format.
func itemLines(data string) []int {
	var lines []int
	depth, line := 0, 1
	var quote byte // the quote of the open string, or 0 outside a string
	comment := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		switch {
		case c == '\n':
			line++
			comment = false
		case comment:
		case quote != 0 && c == '\\':
			i++
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			comment = true
		case c == '{' || c == '<':
			if depth == 0 {
				lines = append(lines, line)
			}
			depth++
		case c == '}' || c == '>':
			depth--
		}
	}
	return lines
}
