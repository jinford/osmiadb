package lists

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	defsv1 "github.com/osmiadb/osmia/internal/gen/osmia/defs/v1"
)

// metricsFile is the definition file of the metrics, from the root.
const metricsFile = "defs/metrics.txtpb"

// metricList adds each metric of the definition file, with its type and its
// labels.
func metricList(x *extraction) {
	var list defsv1.MetricList
	lines, ok := x.readDefs(metricsFile, &list)
	if !ok {
		return
	}
	for _, m := range list.GetMetrics() {
		typ := strings.ToLower(strings.TrimPrefix(m.GetType().String(), "METRIC_TYPE_"))
		x.addDef(metricsFile, lines, "metric", m.GetName(), Attr{"type", typ}, Attr{"labels", join(m.GetLabels())})
	}
}

// authFailuresFile is the definition file of the causes of a failed
// authentication, from the root.
const authFailuresFile = "defs/authfailures.txtpb"

// authFailureList adds each cause of a failed authentication of the
// definition file.
func authFailureList(x *extraction) {
	var list defsv1.AuthFailureList
	lines, ok := x.readDefs(authFailuresFile, &list)
	if !ok {
		return
	}
	for _, c := range list.GetCauses() {
		x.addDef(authFailuresFile, lines, "auth_failure", c.GetName())
	}
}

// eventsFile is the definition file of the log events, from the root.
const eventsFile = "defs/events.txtpb"

// eventList adds each event of the definition file, with its level and its
// fields.
func eventList(x *extraction) {
	var list defsv1.EventList
	lines, ok := x.readDefs(eventsFile, &list)
	if !ok {
		return
	}
	for _, e := range list.GetEvents() {
		level := strings.ToLower(strings.TrimPrefix(e.GetLevel().String(), "LEVEL_"))
		var fields []string
		for _, f := range e.GetFields() {
			fields = append(fields, f.GetName())
		}
		x.addDef(eventsFile, lines, "event", e.GetName(), Attr{"level", level}, Attr{"fields", join(fields)})
	}
}

// serverFlagsFile is the definition file of the server flags, from the root.
const serverFlagsFile = "defs/serverflags.txtpb"

// serverFlagList adds each server flag of the definition file, with its
// default value.
func serverFlagList(x *extraction) {
	var list defsv1.ServerFlagList
	lines, ok := x.readDefs(serverFlagsFile, &list)
	if !ok {
		return
	}
	for _, f := range list.GetFlags() {
		def := f.GetDefaultValue()
		switch {
		case f.GetDefaultSameAs() != "":
			def = "the same as " + f.GetDefaultSameAs()
		case def == "":
			def = "none"
		}
		x.addDef(serverFlagsFile, lines, "server_flag", f.GetName(), Attr{"default", def})
	}
}

// serverFlagNames returns the names of the server flags.
func (x *extraction) serverFlagNames() (map[string]bool, bool) {
	var list defsv1.ServerFlagList
	if _, ok := x.readDefs(serverFlagsFile, &list); !ok {
		return nil, false
	}
	names := map[string]bool{}
	for _, f := range list.GetFlags() {
		names[f.GetName()] = true
	}
	return names, true
}

// exitCodesFile is the definition file of the exit codes of the server, from
// the root.
const exitCodesFile = "defs/serverexitcodes.txtpb"

// GoRuntime is the attribute of an exit code that the Go runtime sets. No
// code of the server uses it.
var GoRuntime = Attr{"set_by", "go_runtime"}

// exitCodeList adds each exit code of the definition file.
func exitCodeList(x *extraction) {
	var list defsv1.ServerExitCodeList
	lines, ok := x.readDefs(exitCodesFile, &list)
	if !ok {
		return
	}
	for _, c := range list.GetExitCodes() {
		code := strconv.FormatUint(uint64(c.GetCode()), 10)
		var attrs []Attr
		if c.GetGoRuntime() {
			attrs = append(attrs, GoRuntime)
		}
		x.addDefAt(exitCodesFile, lines, "code: "+code, "server_exit_code", code, attrs...)
	}
}

// reasonsFile is the definition file of the errors that the server returns,
// from the root.
const reasonsFile = "defs/reasons.txtpb"

// errorList adds the errors and the fields of their metadata from the
// definition file. An error with no reason is a gRPC code that identifies an
// error by itself, so the place of an error is the line that starts it.
func errorList(x *extraction) {
	var list defsv1.ReasonList
	lines, ok := x.readDefs(reasonsFile, &list)
	if !ok {
		return
	}
	starts := itemStarts(lines, "errors")
	if len(starts) != len(list.GetErrors()) {
		x.fail(fmt.Errorf("%s: found %d lines that start an item of errors, but the file has %d errors; start each item on its own line, at the top level", reasonsFile, len(starts), len(list.GetErrors())))
		return
	}
	for i, e := range list.GetErrors() {
		code := e.GetCode().String()
		if e.GetName() == "" {
			x.addAt(reasonsFile, starts[i], "grpc_code", code)
			continue
		}
		x.addAt(reasonsFile, starts[i], "reason", e.GetName(), Attr{"code", code})
	}
	for _, f := range list.GetMetadataFields() {
		reasons := f.GetReasons()
		if len(reasons) == 0 {
			reasons = []string{f.GetErrorsWithField()}
		}
		x.addDef(reasonsFile, lines, "metadata", f.GetName(), Attr{"reasons", join(reasons)})
		for _, v := range f.GetValues() {
			x.addDefAt(reasonsFile, lines, "name: "+strconv.Quote(f.GetName()), "metadata_value", f.GetName()+"="+v)
		}
	}
}

// itemStarts returns the lines that start an item of the repeated field at
// the top level of a definition file: the lines that begin with the name of
// the field and "{".
func itemStarts(lines []string, field string) []int {
	var out []int
	for i, l := range lines {
		if rest, ok := strings.CutPrefix(l, field); ok && strings.HasPrefix(strings.TrimSpace(rest), "{") {
			out = append(out, i+1)
		}
	}
	return out
}

// readDefs reads the definition file at p, a path from the root, into msg.
// It returns the lines of the file.
func (x *extraction) readDefs(p string, msg proto.Message) ([]string, bool) {
	data, err := os.ReadFile(filepath.Join(x.docs.root, filepath.FromSlash(p)))
	if err == nil {
		err = prototext.Unmarshal(data, msg)
	}
	if err != nil {
		x.fail(fmt.Errorf("read the definition file %s: %w", p, err))
		return nil, false
	}
	return strings.Split(string(data), "\n"), true
}

// addDef adds an item of the definition file p. The place of the item is
// the line that gives its name.
func (x *extraction) addDef(p string, lines []string, kind, name string, attrs ...Attr) {
	x.addDefAt(p, lines, "name: "+strconv.Quote(name), kind, name, attrs...)
}

// addDefAt adds an item of the definition file p. The place of the item is
// the first line that is want.
func (x *extraction) addDefAt(p string, lines []string, want, kind, name string, attrs ...Attr) {
	line := 0
	for i, l := range lines {
		if strings.TrimSpace(l) == want {
			line = i + 1
			break
		}
	}
	if line == 0 {
		x.fail(fmt.Errorf("%s: found no line %q for the item %q", p, want, name))
		return
	}
	x.addAt(p, line, kind, name, attrs...)
}
