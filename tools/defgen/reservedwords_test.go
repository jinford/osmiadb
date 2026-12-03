package main

import (
	"strings"
	"testing"
)

const reservedWordsPath = "defs/reservedwords.txtpb"

func TestRendersTheReservedWords(t *testing.T) {
	t.Parallel()
	const doc = "docs/design/sql.ja.md"
	got := readFile(t, "../../"+doc)
	const want = "<!-- defgen begin: defs/reservedwords.txtpb -->\n`ALL`、`AND`、`ARRAY`、"
	if !strings.Contains(got, want) {
		t.Errorf("%s has no line of the reserved words that begins with %q", doc, want)
	}
}

func TestGeneratesTheLengthOfTheLongestReservedWord(t *testing.T) {
	t.Parallel()
	dir := sourceTree(t)
	replace(t, dir, reservedWordsPath, `name: "ALL"`, `name: "ALL_THE_LONGEST"`)
	want, err := listOutputsOf(t, dir)
	if err != nil {
		t.Fatalf("defgen refused the sources: %v", err)
	}
	src := string(want["internal/gen/defs/reservedwords/zz_generated.go"])
	for _, line := range []string{
		"const MaxLen = 15\n",
		`"ALL_THE_LONGEST": "ALL_THE_LONGEST",`,
		`"WITH":            "WITH",`,
		"\t\"ALL_THE_LONGEST\",\n",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("the generated Go code does not contain %q:\n%s", line, src)
		}
	}
}

func TestRejectsABrokenListOfReservedWords(t *testing.T) {
	t.Parallel()
	edit := func(old, new string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) { replace(t, dir, reservedWordsPath, old, new) }
	}
	// Each needle is the first one in the file.
	tests := []struct {
		name string
		edit func(t *testing.T, dir string)
		want string
	}{
		{
			name: "a word in lower case",
			edit: edit(`name: "AND"`, `name: "and"`),
			want: `defs/reservedwords.txtpb: item 2: the word "and" must be uppercase letters, digits, and "_", and begin with a letter`,
		},
		{
			name: "a word that begins with a digit",
			edit: edit(`name: "AND"`, `name: "1AND"`),
			want: `defs/reservedwords.txtpb: item 2: the word "1AND" must be uppercase letters`,
		},
		{
			name: "an empty word",
			edit: edit(`name: "AND"`, `name: ""`),
			want: `defs/reservedwords.txtpb: item 2: the word "" must be uppercase letters`,
		},
		{
			name: "a word that is not unique",
			edit: edit(`name: "AND"`, `name: "ALL"`),
			want: `defs/reservedwords.txtpb: item 2: the word "ALL" is not unique`,
		},
		{
			name: "a retired word",
			edit: edit("\nwords {", "\nretired: \"AND\"\nwords {"),
			want: `defs/reservedwords.txtpb: item 2 of words: the name "AND" is retired`,
		},
		{
			name: "a word with another field",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "proto/osmia/defs/v1/reservedwords.proto", "  string name = 1;\n", "  string name = 1;\n  string note = 2;\n")
			},
			want: "defs/reservedwords.txtpb: the message osmia.defs.v1.ReservedWord must have exactly these fields, in this order: string name",
		},
		{
			name: "a range that names a table",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "docs/design/sql.ja.md", "<!-- defgen begin: defs/reservedwords.txtpb -->", "<!-- defgen begin: defs/reservedwords.txtpb#words -->")
				replace(t, dir, "docs/design/sql.ja.md", "<!-- defgen end: defs/reservedwords.txtpb -->", "<!-- defgen end: defs/reservedwords.txtpb#words -->")
			},
			want: `the source defs/reservedwords.txtpb#words names a table, but the list defs/reservedwords.txtpb has one table; remove "#words"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := sourceTree(t)
			tt.edit(t, dir)
			wantRefused(t, dir, tt.want)
		})
	}
}
