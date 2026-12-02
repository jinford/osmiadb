package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// listRule holds the rules of one list that the types of its schema cannot
// express.
type listRule struct {
	// fields are the fields that an item must have, in order. Only the name
	// and the kind of each field count.
	fields []field
	// check checks the items. It runs after the generic checks pass.
	check func(l *list) error
}

// listRules maps the name of a list to its rules. A list that is not in the
// map has only the generic rules.
var listRules = map[string]listRule{
	"keys": {
		fields: []field{
			{name: "name", kind: stringField},
			{name: "tag", kind: stringField},
			{name: "parts", kind: stringsField},
			{name: "value", kind: stringField},
			{name: "description", kind: stringField},
			{name: "encodings", kind: stringsField},
			{name: "class", kind: enumField},
		},
		check: checkKeys,
	},
	"metrics": {
		fields: []field{
			{name: "name", kind: stringField},
			{name: "type", kind: enumField},
			{name: "labels", kind: stringsField},
			{name: "description", kind: stringField},
			{name: "nodes", kind: enumField},
		},
		check: checkMetrics,
	},
}

// linkRE matches a Markdown link. The text of a definition file goes to the
// output of programs, so it must not link to the specification.
var linkRE = regexp.MustCompile(`\]\(`)

// checkRules checks the rules of the list that apply to its fields and its
// items.
func (l *list) checkRules() error {
	for i, item := range l.items {
		for j, v := range item {
			if slices.ContainsFunc(v.texts(), linkRE.MatchString) {
				return fmt.Errorf("%s: item %d: the field %s has a Markdown link, but the text of a definition file must not link to the specification", l.path, i+1, l.fields[j].name)
			}
		}
	}
	r, ok := listRules[l.name()]
	if !ok {
		return nil
	}
	sameField := func(a, b field) bool { return a.name == b.name && a.kind == b.kind }
	if !slices.EqualFunc(l.fields, r.fields, sameField) {
		return fmt.Errorf("%s: an item has the fields %s, but an item of this list must have the fields %s", l.path, describeFields(l.fields), describeFields(r.fields))
	}
	return r.check(l)
}

// describeFields returns the names and the kinds of the fields, such as
// "name string, labels repeated string".
func describeFields(fields []field) string {
	kinds := map[fieldKind]string{stringField: "string", stringsField: "repeated string", enumField: "enum"}
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = f.name + " " + kinds[f.kind]
	}
	return strings.Join(out, ", ")
}

// value returns the value in item of the field with the name.
func (l *list) value(item []value, name string) value {
	return item[slices.IndexFunc(l.fields, func(f field) bool { return f.name == name })]
}

// The types of the metrics, as a cell of the table shows them.
const (
	metricCounter   = "counter"
	metricHistogram = "histogram"
)

var (
	// metricNameRE matches the name of a metric. Each part between the
	// underscores is one word.
	metricNameRE = regexp.MustCompile(`^osmia_[a-z0-9]+(_[a-z0-9]+)*$`)
	// processMetrics are the standard metrics of a process, with their types.
	// They keep their standard names, which do not begin with "osmia_".
	processMetrics = map[string]string{
		"process_start_time_seconds":    "gauge",
		"process_cpu_seconds_total":     metricCounter,
		"process_resident_memory_bytes": "gauge",
		"process_open_fds":              "gauge",
		"process_max_fds":               "gauge",
	}
	// labelNameRE matches the name of a label.
	labelNameRE = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)
	// baseUnits are the units that a metric uses.
	baseUnits = []string{"seconds", "bytes"}
	// otherUnits are units that a metric does not use, because it uses the
	// base units.
	otherUnits = []string{
		"nanoseconds", "microseconds", "milliseconds", "ns", "us", "ms",
		"minutes", "hours", "days",
		"bits", "kilobytes", "megabytes", "gigabytes", "kibibytes", "mebibytes", "gibibytes",
		"kb", "mb", "gb", "kib", "mib", "gib",
	}
)

// checkMetrics checks the naming rules of the metrics and their labels.
func checkMetrics(l *list) error {
	for i, item := range l.items {
		if err := checkMetric(l, item); err != nil {
			return fmt.Errorf("%s: item %d: the metric %q %w", l.path, i+1, item[0].str, err)
		}
	}
	return nil
}

// checkMetric checks one metric. Its error completes a sentence that begins
// with the name of the metric.
func checkMetric(l *list, item []value) error {
	name, typ := item[0].str, shortName(l.value(item, "type").enum)
	if want, ok := processMetrics[name]; ok {
		if typ != want || len(l.value(item, "labels").strs) > 0 {
			return fmt.Errorf("is a standard metric of the process, so it must be a %s with no labels", want)
		}
	} else if !metricNameRE.MatchString(name) {
		return fmt.Errorf("must begin with \"osmia_\" and be lowercase letters and digits, with one \"_\" between the words, unless it is a standard metric of the process")
	}
	words := strings.Split(name, "_")
	total := words[len(words)-1] == "total"
	switch {
	case typ == metricCounter && !total:
		return fmt.Errorf("is a counter, so its name must end with \"_total\"")
	case typ != metricCounter && total:
		return fmt.Errorf("is a %s, so its name must not end with \"_total\"; only the name of a counter ends with it", typ)
	}
	last := len(words) - 1
	if total {
		last--
	}
	for i, w := range words {
		switch {
		case slices.Contains(otherUnits, w):
			return fmt.Errorf("has the unit %q in its name; use seconds or bytes", w)
		case slices.Contains(baseUnits, w) && i != last:
			return fmt.Errorf("has the unit %q in its name, but the unit must be the last word of the name, before \"_total\" in a counter", w)
		}
	}
	if err := checkLabels(typ, l.value(item, "labels").strs); err != nil {
		return err
	}
	if l.value(item, "description").str == "" {
		return fmt.Errorf("has no description; /metrics returns the description in the HELP line")
	}
	return nil
}

// checkLabels checks the labels of a metric of the type typ.
func checkLabels(typ string, labels []string) error {
	seen := map[string]bool{}
	for _, label := range labels {
		switch {
		case !labelNameRE.MatchString(label):
			return fmt.Errorf("has the label %q, but a label must be lowercase letters and digits, with one \"_\" between the words", label)
		case seen[label]:
			return fmt.Errorf("has the label %q twice", label)
		case slices.Contains(strings.Split(label, "_"), "tenant"):
			return fmt.Errorf("has the label %q, but a label must not hold a tenant ID", label)
		case typ == metricHistogram && label == "le":
			return fmt.Errorf("is a histogram, so it must not have the label \"le\"; the buckets of a histogram use it")
		}
		seen[label] = true
	}
	return nil
}
