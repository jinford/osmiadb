package main

import (
	"bytes"
	"strings"
	"testing"
)

const keysPath = "defs/keys.txtpb"

func TestRendersTheListOfKeys(t *testing.T) {
	t.Parallel()
	const doc = "docs/design/architecture.ja.md"
	got := readFile(t, "../../"+doc)
	for _, row := range []string{
		"| `table_row` | `01` | table ID, tenant ID, primary key | The row | One row of a table | data |\n",
		"| The definition of one namespace, table, Stream, or Consumer | catalog |\n",
		"| `index_entry` | `02` | table ID, index ID, tenant ID, indexed values, primary key | Empty |",
		"| `id_counter` | `0a` | None | ",
	} {
		if !strings.Contains(got, row) {
			t.Errorf("%s has no row %q", doc, row)
		}
	}
}

func TestGeneratesTheTagAndTheEndOfEachKind(t *testing.T) {
	t.Parallel()
	dir := sourceTree(t)
	replace(t, dir, keysPath, `tag: "02"`, `tag: "02ff"`)
	want, err := listOutputsOf(t, dir)
	if err != nil {
		t.Fatalf("defgen refused the sources: %v", err)
	}
	src := string(want["internal/gen/defs/keys/zz_generated.go"])
	for _, line := range []string{
		`= Kind{f: fields{name: "table_row", tag: "\x01", end: "\x02", catalog: false}}`,
		`= Kind{f: fields{name: "index_entry", tag: "\x02\xff", end: "\x03", catalog: false}}`,
		`= Kind{f: fields{name: "descriptor", tag: "\b", end: "\t", catalog: true}}`,
		"var kinds = []Kind{TableRow, IndexEntry, UniqueEntry, AutoIncrement, IdempotencyKey, Job, StatementStats, Descriptor, Name, IdCounter, ConsumerState, StreamState, Role, Grant, Token, Issuer, TokenHash, ClusterState, StreamEnd}",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("the generated Go code does not contain %q:\n%s", line, src)
		}
	}
}

func TestAcceptsTagsThatBeginWithTheSameByte(t *testing.T) {
	t.Parallel()
	dir := sourceTree(t)
	replace(t, dir, keysPath, `tag: "01"`, `tag: "7f01"`)
	replace(t, dir, keysPath, `tag: "02"`, `tag: "7f02"`)
	if _, err := listOutputsOf(t, dir); err != nil {
		t.Errorf("defgen refused two tags where neither begins the other: %v", err)
	}
}

func TestTagEnd(t *testing.T) {
	tests := []struct{ tag, want []byte }{
		{[]byte{0x00}, []byte{0x01}},
		{[]byte{0x01, 0x02}, []byte{0x01, 0x03}},
		{[]byte{0x01, 0xff}, []byte{0x02}},
		{[]byte{0x01, 0xff, 0xff}, []byte{0x02}},
		{[]byte{0xfe}, []byte{0xff}},
		{[]byte{0xff}, nil},
		{[]byte{0xff, 0xff}, nil},
	}
	for _, tt := range tests {
		tag := bytes.Clone(tt.tag)
		if got := tagEnd(tag); !bytes.Equal(got, tt.want) || (got == nil) != (tt.want == nil) {
			t.Errorf("tagEnd(%x) = %x, want %x", tt.tag, got, tt.want)
		}
		if !bytes.Equal(tag, tt.tag) {
			t.Errorf("tagEnd(%x) changed its argument to %x", tt.tag, tag)
		}
	}
}

func TestRejectsABrokenListOfKeys(t *testing.T) {
	t.Parallel()
	edit := func(old, new string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) { replace(t, dir, keysPath, old, new) }
	}
	// Each needle is the first one in the file.
	tests := []struct {
		name string
		edit func(t *testing.T, dir string)
		want string
	}{
		{
			name: "a tag that begins another tag",
			edit: edit(`tag: "02"`, `tag: "0102"`),
			want: `defs/keys.txtpb: item 2: the kind "index_entry" has the tag 0102, and the kind "table_row" of item 1 has the tag 01; one tag begins the other, so the two kinds can have the same key`,
		},
		{
			name: "a tag that another tag begins",
			edit: edit(`tag: "01"`, `tag: "0201"`),
			want: `defs/keys.txtpb: item 2: the kind "index_entry" has the tag 02, and the kind "table_row" of item 1 has the tag 0201; one tag begins the other, so the two kinds can have the same key`,
		},
		{
			name: "two kinds with the same tag",
			edit: edit(`tag: "02"`, `tag: "01"`),
			want: `defs/keys.txtpb: item 2: the kind "index_entry" has the tag 01, and the kind "table_row" of item 1 has the tag 01; one tag begins the other, so the two kinds can have the same key`,
		},
		{
			name: "a tag with only the byte ff",
			edit: edit(`tag: "01"`, `tag: "ffff"`),
			want: `defs/keys.txtpb: item 1: the tag ffff has only the byte ff, so a scan of the kind "table_row" has no upper bound; give the tag a byte other than ff`,
		},
		{
			name: "an empty tag",
			edit: edit(`tag: "01"`, `tag: ""`),
			want: `defs/keys.txtpb: item 1: the tag "" must be two lowercase hexadecimal digits for each byte, with at least one byte`,
		},
		{
			name: "a tag with an odd number of digits",
			edit: edit(`tag: "01"`, `tag: "010"`),
			want: `defs/keys.txtpb: item 1: the tag "010" must be two lowercase hexadecimal digits for each byte, with at least one byte`,
		},
		{
			name: "a tag with uppercase digits",
			edit: edit(`tag: "01"`, `tag: "0A"`),
			want: `defs/keys.txtpb: item 1: the tag "0A" must be two lowercase hexadecimal digits for each byte, with at least one byte`,
		},
		{
			name: "a kind with no value",
			edit: edit(`value: "The row"`, `value: ""`),
			want: "defs/keys.txtpb: item 1: the field value is empty",
		},
		{
			name: "a kind with no description",
			edit: edit(`description: "One row of a table"`, `description: ""`),
			want: "defs/keys.txtpb: item 1: the field description is empty",
		},
		{
			name: "a kind that gives the identifier of the function KindOf",
			edit: edit(`name: "index_entry"`, `name: "kind_of"`),
			want: `defs/keys.txtpb: item 2: the name "kind_of" gives the Go identifier KindOf, which the function KindOf also gives`,
		},
		{
			name: "an item with another field",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "proto/osmia/defs/v1/keys.proto", "  string description = 5;\n", "  string description = 5;\n  string note = 6;\n")
			},
			want: "defs/keys.txtpb: an item has the fields name string, tag string, parts repeated string, value string, description string, note string, class enum, but an item of this list must have the fields name string, tag string, parts repeated string, value string, description string, class enum",
		},
		{
			name: "a kind with no class",
			edit: edit("  class: KEY_CLASS_DATA\n", ""),
			want: "defs/keys.txtpb: item 1: the field class is not set, or has the zero value of the enum osmia.defs.v1.KeyClass; set one of the other values",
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
