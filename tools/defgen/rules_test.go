package main

import (
	"slices"
	"testing"
)

func TestMetricRows(t *testing.T) {
	t.Parallel()
	l := &list{
		path:   "defs/metrics.txtpb",
		fields: []string{"name", "type", "labels", "description", "nodes"},
		items: [][]string{
			{"osmia_a_total", "counter", "method, reason", "The number of a | b", "all"},
			{"osmia_b", "gauge", "", "Always 1", "leader"},
		},
	}
	got, err := l.rows([]string{"| 指標 | 種類 | ラベル | 内容 | 返すノード |", "| --- | --- | --- | --- | --- |"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"| 指標 | 種類 | ラベル | 内容 | 返すノード |",
		"| --- | --- | --- | --- | --- |",
		"| `osmia_a_total` | counter | `method`, `reason` | The number of a \\| b | all |",
		"| `osmia_b` | gauge | — | Always 1 | leader |",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}
