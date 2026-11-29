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
	// fields are the names of the fields that an item must have, in order.
	fields []string
	// check checks the items. It runs after the generic checks pass.
	check func(l *list) error
	// cell returns the Markdown of one cell of the table. It returns "" to
	// keep the generic form of the cell.
	cell func(field, value string) string
}

// listRules maps the name of a list to its rules. A list that is not in the
// map has only the generic rules.
var listRules = map[string]listRule{
	"metrics": {
		fields: []string{"name", "type", "labels", "description", "nodes"},
		check:  checkMetrics,
		cell:   metricCell,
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
			if linkRE.MatchString(v) {
				return fmt.Errorf("%s: item %d: the field %s has a Markdown link, but the text of a definition file must not link to the specification", l.path, i+1, l.fields[j])
			}
		}
	}
	r, ok := listRules[l.name()]
	if !ok {
		return nil
	}
	if !slices.Equal(l.fields, r.fields) {
		return fmt.Errorf("%s: an item has the fields %s, but an item of this list must have the fields %s", l.path, strings.Join(l.fields, ", "), strings.Join(r.fields, ", "))
	}
	return r.check(l)
}

// value returns the field of item with the name field.
func (l *list) value(item []string, field string) string {
	return item[slices.Index(l.fields, field)]
}

// The Prometheus types of the metrics.
const (
	metricGauge     = "gauge"
	metricCounter   = "counter"
	metricHistogram = "histogram"
)

var (
	// metricNameRE matches the name of a metric. Each part between the
	// underscores is one word.
	metricNameRE = regexp.MustCompile(`^osmia_[a-z0-9]+(_[a-z0-9]+)*$`)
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
	// metricNodes are the values of the field nodes.
	metricNodes = []string{"all", "leader"}
)

// labelSeparator separates the names of the labels in the field labels.
const labelSeparator = ", "

// checkMetrics checks the naming rules of the metrics, their types, their
// labels, and the nodes that return them.
func checkMetrics(l *list) error {
	for i, item := range l.items {
		if err := checkMetric(l, item); err != nil {
			return fmt.Errorf("%s: item %d: the metric %q %w", l.path, i+1, item[0], err)
		}
	}
	return nil
}

// checkMetric checks one metric. Its error completes a sentence that begins
// with the name of the metric.
func checkMetric(l *list, item []string) error {
	name, typ := item[0], l.value(item, "type")
	if !metricNameRE.MatchString(name) {
		return fmt.Errorf("must begin with \"osmia_\" and be lowercase letters and digits, with one \"_\" between the words")
	}
	switch typ {
	case metricGauge, metricCounter, metricHistogram:
	default:
		return fmt.Errorf("has the type %q, but the type must be %q, %q, or %q", typ, metricGauge, metricCounter, metricHistogram)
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
	if err := checkLabels(typ, l.value(item, "labels")); err != nil {
		return err
	}
	if l.value(item, "description") == "" {
		return fmt.Errorf("has no description; /metrics returns the description in the HELP line")
	}
	if nodes := l.value(item, "nodes"); !slices.Contains(metricNodes, nodes) {
		return fmt.Errorf("has the nodes %q, but the nodes must be %q or %q", nodes, metricNodes[0], metricNodes[1])
	}
	return nil
}

// checkLabels checks the field labels of a metric of the type typ.
func checkLabels(typ, labels string) error {
	if labels == "" {
		return nil
	}
	seen := map[string]bool{}
	for label := range strings.SplitSeq(labels, labelSeparator) {
		switch {
		case !labelNameRE.MatchString(label):
			return fmt.Errorf("has the labels %q, but the labels must be lowercase names separated by %q", labels, labelSeparator)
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

// metricCell writes each label as a code span, and "—" when the metric has
// no label.
func metricCell(field, value string) string {
	if field != "labels" {
		return ""
	}
	if value == "" {
		return "—"
	}
	return "`" + strings.ReplaceAll(value, labelSeparator, "`"+labelSeparator+"`") + "`"
}
