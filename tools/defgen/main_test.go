package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// defgenBin is the path of the defgen binary that the tests run.
var defgenBin string

func TestMain(m *testing.M) {
	os.Exit(testMain(m))
}

func testMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "defgen-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	code := buildAndRun(m, dir)
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return code
}

func buildAndRun(m *testing.M, dir string) int {
	defgenBin = filepath.Join(dir, "defgen")
	if out, err := exec.Command("go", "build", "-o", defgenBin, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build defgen: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}

// newTree returns a new directory that holds a copy of the repository and the
// fixture in testdata/tree. The fixture adds the list defs/colors.txtpb, its
// schema, and docs/colors.md.
func newTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	copyDir(t, filepath.Join("..", ".."), dir)
	copyDir(t, filepath.Join("testdata", "tree"), dir)
	return dir
}

// generatedTree returns a new tree in which defgen has generated every output.
func generatedTree(t *testing.T) string {
	t.Helper()
	dir := newTree(t)
	if code, out := runDefgen(t, dir); code != 0 {
		t.Fatalf("defgen exited with %d:\n%s", code, out)
	}
	return dir
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if d.Name() == ".git" || rel == "bin" {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// runDefgen runs defgen in dir, and returns its exit code and its output.
func runDefgen(t *testing.T, dir string, args ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(defgenBin, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, out.String()
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), out.String()
	default:
		t.Fatal(err)
		return 0, ""
	}
}

// snapshot returns the content of every file in dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		files[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// replace replaces old with new in one file of dir. old must be in the file.
func replace(t *testing.T, dir, name, old, new string) {
	t.Helper()
	content := readFile(t, filepath.Join(dir, filepath.FromSlash(name)))
	if !strings.Contains(content, old) {
		t.Fatalf("%s does not contain %q", name, old)
	}
	writeFile(t, dir, name, strings.Replace(content, old, new, 1))
}

func TestGenerateFreshTree(t *testing.T) {
	t.Parallel()
	dir := newTree(t)

	code, out := runDefgen(t, dir)
	if code != 0 {
		t.Fatalf("defgen exited with %d:\n%s", code, out)
	}
	for _, name := range []string{"docs/colors.md", "internal/gen/defs/colors/zz_generated.go"} {
		if !strings.Contains(out, "defgen: wrote "+name+"\n") {
			t.Errorf("the output does not report that defgen wrote %s:\n%s", name, out)
		}
		got := readFile(t, filepath.Join(dir, filepath.FromSlash(name)))
		if want := readFile(t, filepath.Join("testdata", "want", filepath.FromSlash(name))); got != want {
			t.Errorf("%s:\ngot:\n%s\nwant:\n%s", name, got, want)
		}
	}
	vet := exec.Command("go", "vet", "./internal/gen/defs/...")
	vet.Dir = dir
	if out, err := vet.CombinedOutput(); err != nil {
		t.Errorf("go vet on the generated Go code of the list: %v\n%s", err, out)
	}

	before := snapshot(t, dir)
	if code, out := runDefgen(t, dir, "-check"); code != 0 || out != "" {
		t.Errorf("defgen -check on a fresh tree exited with %d:\n%s", code, out)
	}
	if code, out := runDefgen(t, dir); code != 0 || out != "" {
		t.Errorf("defgen on a fresh tree exited with %d:\n%s", code, out)
	}
	if !maps.Equal(before, snapshot(t, dir)) {
		t.Error("defgen changed a fresh tree")
	}
}

func TestCheckFailsWhenAnOutputDiffers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(t *testing.T, dir string)
		want []string // the lines that defgen -check writes, in order
	}{
		{
			name: "a hand edit in the range of a proto file",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "docs/design/api.ja.md", "rpc Query(QueryRequest)", "rpc Select(QueryRequest)")
			},
			want: []string{"docs/design/api.ja.md differs from a fresh generation"},
		},
		{
			name: "a hand edit in the range of a list",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "docs/colors.md", "The color of a clear sky", "The color of the sea")
			},
			want: []string{"docs/colors.md differs from a fresh generation"},
		},
		{
			name: "a hand edit in the generated Go code of the API",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "api/go/osmia/v1/test_service.pb.go", "package osmiav1", "package osmiav1 // edited")
			},
			want: []string{"api/go/osmia/v1/test_service.pb.go differs from a fresh generation"},
		},
		{
			name: "a hand edit in the generated Go code of a list",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "internal/gen/defs/colors/zz_generated.go", `"red"`, `"blue"`)
			},
			want: []string{"internal/gen/defs/colors/zz_generated.go differs from a fresh generation"},
		},
		{
			name: "a generated Go file that no source generates",
			edit: func(t *testing.T, dir string) {
				writeFile(t, dir, "api/go/osmia/v1/removed.pb.go", "// Code generated by protoc-gen-go. DO NOT EDIT.\n\npackage osmiav1\n")
			},
			want: []string{"api/go/osmia/v1/removed.pb.go is generated code that no source generates"},
		},
		{
			name: "a change in a proto file",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "proto/osmia/v1/test_service.proto", "A positive duration.", "A duration that is more than zero.")
			},
			want: []string{
				"api/go/osmia/v1/test_service.pb.go differs from a fresh generation",
				"docs/design/api.ja.md differs from a fresh generation",
			},
		},
		{
			name: "a change in a list",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "defs/colors.txtpb", "The color of a clear sky", "The color of the sea")
			},
			want: []string{
				"docs/colors.md differs from a fresh generation",
				"internal/gen/defs/colors/zz_generated.go differs from a fresh generation",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := generatedTree(t)
			tt.edit(t, dir)
			before := snapshot(t, dir)

			code, out := runDefgen(t, dir, "-check")
			if code != exitFailure {
				t.Errorf("defgen -check exited with %d, want %d", code, exitFailure)
			}
			var want strings.Builder
			for _, w := range tt.want {
				want.WriteString("defgen: " + w + "\n")
			}
			want.WriteString("defgen: run \"go run ./tools/defgen\" to regenerate the outputs\n")
			if out != want.String() {
				t.Errorf("defgen -check wrote:\n%s\nwant:\n%s", out, want.String())
			}
			if !maps.Equal(before, snapshot(t, dir)) {
				t.Error("defgen -check changed the tree")
			}

			if code, out := runDefgen(t, dir); code != 0 {
				t.Fatalf("defgen exited with %d:\n%s", code, out)
			}
			if code, out := runDefgen(t, dir, "-check"); code != 0 {
				t.Errorf("defgen -check after defgen exited with %d:\n%s", code, out)
			}
		})
	}
}

func TestRejectsABrokenSource(t *testing.T) {
	t.Parallel()
	const (
		colorsDoc     = "docs/colors.md"
		colorsList    = "defs/colors.txtpb"
		colorsSchema  = "proto/osmia/defs/v1/colors.proto"
		colorsBegin   = "<!-- defgen begin: defs/colors.txtpb -->\n"
		colorsEnd     = "<!-- defgen end: defs/colors.txtpb -->\n"
		metricsList   = "defs/metrics.txtpb"
		metricsSchema = "proto/osmia/defs/v1/metrics.proto"
	)
	// metricEdit replaces the first old with new in the list of metrics.
	metricEdit := func(old, new string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) { replace(t, dir, metricsList, old, new) }
	}
	// appendRange adds a range for source to the end of docs/colors.md.
	appendRange := func(source string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			replace(t, dir, colorsDoc, colorsEnd, colorsEnd+"\n<!-- defgen begin: "+source+" -->\n<!-- defgen end: "+source+" -->\n")
		}
	}
	tests := []struct {
		name string
		edit func(t *testing.T, dir string)
		want string
	}{
		{
			name: "a marker that is not valid",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsDoc, colorsEnd, "<!-- defgen end defs/colors.txtpb -->\n")
			},
			want: "docs/colors.md:8: the defgen marker is not valid",
		},
		{
			name: "a range inside a range",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsDoc, colorsEnd, colorsBegin+colorsEnd) },
			want: "docs/colors.md:8: a range begins inside the range for defs/colors.txtpb that begins on line 5",
		},
		{
			name: "an end with no begin",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsDoc, colorsBegin, "") },
			want: "docs/colors.md:7: the range for defs/colors.txtpb ends, but it does not begin",
		},
		{
			name: "an end with another source",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsDoc, colorsEnd, "<!-- defgen end: defs/other.txtpb -->\n")
			},
			want: "docs/colors.md:8: the range for defs/colors.txtpb that begins on line 5 ends with the source defs/other.txtpb",
		},
		{
			name: "a begin with no end",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsDoc, colorsEnd, "") },
			want: "docs/colors.md:5: the range for defs/colors.txtpb does not end",
		},
		{
			name: "a source outside the root",
			edit: appendRange("../go.mod.proto"),
			want: `docs/colors.md:10: the source "../go.mod.proto" is not a path from the root of the repository`,
		},
		{
			name: "a proto file that does not exist",
			edit: appendRange("proto/osmia/v1/missing.proto"),
			want: "docs/colors.md:10: open proto/osmia/v1/missing.proto:",
		},
		{
			name: "a source of an unknown kind",
			edit: appendRange("go.mod"),
			want: "docs/colors.md:10: defgen cannot make a range from go.mod; the source must be a .proto or a .txtpb file",
		},
		{
			name: "a .txtpb file that is not a list",
			edit: appendRange("defs/missing.txtpb"),
			want: "docs/colors.md:10: defs/missing.txtpb is not a list in defs",
		},
		{
			name: "a table range with no header row",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsDoc, "| Name | Description | Shade | Aliases |\n| --- | --- | --- | --- |\n", "")
			},
			want: "docs/colors.md:5: the range for defs/colors.txtpb must begin with the header row and the delimiter row of the table",
		},
		{
			name: "a header row with too many columns",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsDoc, "| Name | Description | Shade | Aliases |\n| --- | --- | --- | --- |\n", "| Name | Description | Shade | Aliases | Hue |\n| --- | --- | --- | --- | --- |\n")
			},
			want: "docs/colors.md:5: the header row has 5 columns, but an item of defs/colors.txtpb has 4 fields",
		},
		{
			name: "a list with no header comments",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, "# proto-message: osmia.defs.v1.ColorList\n", "")
			},
			want: `defs/colors.txtpb: the file must begin with the comments "# proto-file: <file>" and "# proto-message: <message>"`,
		},
		{
			name: "a list that names a missing message",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, "osmia.defs.v1.ColorList", "osmia.defs.v1.Missing")
			},
			want: "defs/colors.txtpb: the schema file osmia/defs/v1/colors.proto has no message osmia.defs.v1.Missing",
		},
		{
			name: "a list with an unknown field",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, `name: "red"`, `name: "red"`+"\n  hue: \"warm\"")
			},
			want: "unknown field: hue",
		},
		{
			name: "a list with a line break in a field",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, "The color of a clear sky", `The color of\na clear sky`)
			},
			want: "defs/colors.txtpb: item 2: the field description has a line break, but an item must fit in one row of a table",
		},
		{
			name: "a list with a name that is not valid",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, `name: "red"`, `name: "1st"`) },
			want: `defs/colors.txtpb: item 1: the name "1st" must be letters and digits`,
		},
		{
			name: "a list with a name that is not unique",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, `name: "light_blue"`, `name: "red"`) },
			want: `defs/colors.txtpb: item 2: the name "red" is not unique`,
		},
		{
			name: "a list with two names that give one Go identifier",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, `name: "red"`, `name: "light-blue"`) },
			want: `defs/colors.txtpb: item 2: the name "light_blue" gives the Go identifier LightBlue, which "light-blue" also gives`,
		},
		{
			name: "a list with a name that gives the identifier of the item type",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, `name: "red"`, `name: "item"`) },
			want: `defs/colors.txtpb: item 1: the name "item" gives the Go identifier Item, which the type Item also gives`,
		},
		{
			name: "a list with a name that is not a Go package name",
			edit: func(t *testing.T, dir string) {
				writeFile(t, dir, "defs/light_colors.txtpb", readFile(t, filepath.Join(dir, colorsList)))
			},
			want: "defs/light_colors.txtpb: the name of a list must be lowercase letters and digits",
		},
		{
			name: "a schema with two fields in the list message",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsSchema, "repeated Color colors = 1;", "repeated Color colors = 1;\n  string title = 2;")
			},
			want: "defs/colors.txtpb: the message osmia.defs.v1.ColorList must have exactly one field, a repeated message that holds the items",
		},
		{
			name: "a schema whose item does not begin with the name",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsSchema, "string name = 1;\n  string description = 2;", "string description = 2;\n  string name = 1;")
			},
			want: `defs/colors.txtpb: the first field of the message osmia.defs.v1.Color must be "string name"`,
		},
		{
			name: "a schema with a field that is not a string",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsSchema, "string description = 2;", "int32 description = 2;")
			},
			want: "defs/colors.txtpb: the field osmia.defs.v1.Color.description must be a string, a repeated string, or an enum, because it fills one cell of a table",
		},
		{
			name: "a list with a Markdown link in a field",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, "The color of a clear sky", "The color of a [clear sky](sky.md)")
			},
			want: "defs/colors.txtpb: item 2: the field description has a Markdown link, but the text of a definition file must not link to the specification",
		},
		{
			name: "a metrics schema with other fields",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, metricsSchema, "MetricNodes nodes = 5;", "MetricNodes nodes = 5;\n  string unit = 6;")
			},
			want: "defs/metrics.txtpb: an item has the fields name string, type enum, labels repeated string, description string, nodes enum, unit string, but an item of this list must have the fields name string, type enum, labels repeated string, description string, nodes enum",
		},
		{
			name: "a metric without the prefix",
			edit: metricEdit(`name: "osmia_build_info"`, `name: "build_info"`),
			want: `defs/metrics.txtpb: item 1: the metric "build_info" must begin with "osmia_"`,
		},
		{
			name: "a metric name with an uppercase letter",
			edit: metricEdit(`name: "osmia_build_info"`, `name: "osmia_buildInfo"`),
			want: `defs/metrics.txtpb: item 1: the metric "osmia_buildInfo" must begin with "osmia_" and be lowercase letters and digits`,
		},
		{
			name: "a counter without _total",
			edit: metricEdit(`name: "osmia_tx_commits_total"`, `name: "osmia_tx_commits"`),
			want: `defs/metrics.txtpb: item 12: the metric "osmia_tx_commits" is a counter, so its name must end with "_total"`,
		},
		{
			name: "a gauge with _total",
			edit: metricEdit(`name: "osmia_queries_active"`, `name: "osmia_queries_total"`),
			want: `defs/metrics.txtpb: item 15: the metric "osmia_queries_total" is a gauge, so its name must not end with "_total"`,
		},
		{
			name: "a metric with another unit",
			edit: metricEdit(`name: "osmia_backup_lag_seconds"`, `name: "osmia_backup_lag_milliseconds"`),
			want: `defs/metrics.txtpb: item 6: the metric "osmia_backup_lag_milliseconds" has the unit "milliseconds" in its name; use seconds or bytes`,
		},
		{
			name: "a metric with the unit before the end",
			edit: metricEdit(`name: "osmia_backup_lag_seconds"`, `name: "osmia_backup_seconds_lag"`),
			want: `defs/metrics.txtpb: item 6: the metric "osmia_backup_seconds_lag" has the unit "seconds" in its name, but the unit must be the last word of the name`,
		},
		{
			name: "a counter with the unit after _total",
			edit: metricEdit(`name: "osmia_tx_commits_total"`, `name: "osmia_tx_commits_total_bytes"`),
			want: `defs/metrics.txtpb: item 12: the metric "osmia_tx_commits_total_bytes" is a counter, so its name must end with "_total"`,
		},
		{
			name: "a metric with a tenant label",
			edit: metricEdit(`labels: "version"`, `labels: "version"`+"\n  labels: \"tenant_id\""),
			want: `defs/metrics.txtpb: item 1: the metric "osmia_build_info" has the label "tenant_id", but a label must not hold a tenant ID`,
		},
		{
			name: "a metric with a label twice",
			edit: metricEdit(`labels: "version"`, `labels: "version"`+"\n  labels: \"version\""),
			want: `defs/metrics.txtpb: item 1: the metric "osmia_build_info" has the label "version" twice`,
		},
		{
			name: "a histogram with the label le",
			edit: metricEdit(`labels: "method"`+"\n  description: \"The time", `labels: "le"`+"\n  description: \"The time"),
			want: `defs/metrics.txtpb: item 11: the metric "osmia_rpc_request_duration_seconds" is a histogram, so it must not have the label "le"`,
		},
		{
			name: "a metric with no description",
			edit: metricEdit(`description: "Always 1"`, `description: ""`),
			want: `defs/metrics.txtpb: item 1: the metric "osmia_build_info" has no description`,
		},
		{
			name: "a metric label that is not a name",
			edit: metricEdit(`labels: "version"`, `labels: "Version"`),
			want: `defs/metrics.txtpb: item 1: the metric "osmia_build_info" has the label "Version", but a label must be lowercase letters and digits`,
		},
		{
			name: "a list with a line break in a repeated string",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, `aliases: "scarlet"`, `aliases: "scar\nlet"`)
			},
			want: "defs/colors.txtpb: item 1: the field aliases has a line break, but an item must fit in one row of a table",
		},
		{
			name: "a list with a Markdown link in a repeated string",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, `aliases: "scarlet"`, `aliases: "[scarlet](red.md)"`)
			},
			want: "defs/colors.txtpb: item 1: the field aliases has a Markdown link",
		},
		{
			name: "a list with an enum that is not set",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, "  shade: COLOR_SHADE_VERY_LIGHT\n", "") },
			want: "defs/colors.txtpb: item 2: the field shade is not set, or has the zero value of the enum osmia.defs.v1.ColorShade; set one of the other values",
		},
		{
			name: "a list with the zero value of an enum",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsList, "COLOR_SHADE_DARK", "COLOR_SHADE_UNSPECIFIED")
			},
			want: "defs/colors.txtpb: item 1: the field shade is not set, or has the zero value of the enum osmia.defs.v1.ColorShade",
		},
		{
			name: "a list with an enum value that is not in the enum",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, "COLOR_SHADE_DARK", "COLOR_SHADE_PALE") },
			want: "invalid value for enum type: COLOR_SHADE_PALE",
		},
		{
			name: "a list with an enum number that is not in the enum",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, "COLOR_SHADE_DARK", "7") },
			want: "defs/colors.txtpb: item 1: the field shade has the number 7, which is not a value of the enum osmia.defs.v1.ColorShade",
		},
		{
			name: "a schema with an enum value without the prefix",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsSchema, "COLOR_SHADE_DARK = 1;", "DARK = 1;") },
			want: `defs/colors.txtpb: the value DARK of the enum osmia.defs.v1.ColorShade must begin with "COLOR_SHADE_", because a cell of the table shows the value without it`,
		},
		{
			name: "a schema with a repeated enum",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsSchema, "ColorShade shade = 3;", "repeated ColorShade shade = 3;")
			},
			want: "defs/colors.txtpb: the field osmia.defs.v1.Color.shade must be a string, a repeated string, or an enum",
		},
		{
			name: "a schema whose name is repeated",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, colorsSchema, "string name = 1;", "repeated string name = 1;")
			},
			want: `defs/colors.txtpb: the first field of the message osmia.defs.v1.Color must be "string name"`,
		},
		{
			name: "a list with an enum value that gives the Go identifier of an item",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsList, `name: "red"`, `name: "color_shade_dark"`) },
			want: `defs/colors.txtpb: item 1: the name "color_shade_dark" gives the Go identifier ColorShadeDark, which the value COLOR_SHADE_DARK of the enum osmia.defs.v1.ColorShade also gives`,
		},
		{
			name: "a schema with an enum that gives the identifier of the item type",
			edit: func(t *testing.T, dir string) {
				for _, n := range []string{"ColorShade shade", "enum ColorShade", "COLOR_SHADE_UNSPECIFIED", "COLOR_SHADE_DARK", "COLOR_SHADE_VERY_LIGHT"} {
					m := strings.NewReplacer("ColorShade", "Item", "COLOR_SHADE", "ITEM").Replace(n)
					content := readFile(t, filepath.Join(dir, colorsSchema))
					writeFile(t, dir, colorsSchema, strings.ReplaceAll(content, n, m))
				}
				content := readFile(t, filepath.Join(dir, colorsList))
				writeFile(t, dir, colorsList, strings.ReplaceAll(content, "COLOR_SHADE_", "ITEM_"))
			},
			want: "defs/colors.txtpb: the enum osmia.defs.v1.Item gives the Go identifier Item, which the type Item also gives",
		},
		{
			name: "a schema that does not compile",
			edit: func(t *testing.T, dir string) { replace(t, dir, colorsSchema, "message Color {", "message Color") },
			want: "defgen: go tool buf build --as-file-descriptor-set --output",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := newTree(t)
			tt.edit(t, dir)
			before := snapshot(t, dir)

			code, out := runDefgen(t, dir)
			if code != exitFailure {
				t.Errorf("defgen exited with %d, want %d:\n%s", code, exitFailure, out)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("the output does not contain %q:\n%s", tt.want, out)
			}
			if !maps.Equal(before, snapshot(t, dir)) {
				t.Error("defgen changed the tree")
			}
		})
	}
}

func TestRejectsAnUnknownArgument(t *testing.T) {
	t.Parallel()
	dir := newTree(t)
	before := snapshot(t, dir)
	code, out := runDefgen(t, dir, "docs")
	if code != exitUsage || out != "defgen: unexpected argument \"docs\"\n" {
		t.Errorf("defgen docs exited with %d:\n%s", code, out)
	}
	if !maps.Equal(before, snapshot(t, dir)) {
		t.Error("defgen changed the tree")
	}
}
