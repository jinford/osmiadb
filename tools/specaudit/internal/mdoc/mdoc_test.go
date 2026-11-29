package mdoc

import (
	"slices"
	"strings"
	"testing"
)

const sample = "# Title\n" +
	"\n" +
	"Intro with a [link](other.ja.md#part) and `code`.\n" +
	"\n" +
	"## Part `one`\n" +
	"\n" +
	"* First item\n" +
	"  continues here.\n" +
	"  * Nested item\n" +
	"* **Bold** item\n" +
	"\n" +
	"1. Ordered item\n" +
	"\n" +
	"| Name | Value |\n" +
	"| --- | --- |\n" +
	"| `a\\|b` | one |\n" +
	"| plain | two |\n" +
	"\n" +
	"```sh\n" +
	"# not a heading\n" +
	"```\n" +
	"\n" +
	"### Deep\n" +
	"\n" +
	"Deep text.\n" +
	"\n" +
	"## Part `one`\n" +
	"\n" +
	"Second part.\n"

func TestParseBlocks(t *testing.T) {
	doc, err := Parse("docs/x.ja.md", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		kind    Kind
		level   int
		section string
		text    string
		line    int
	}
	wants := []want{
		{Heading, 1, "Title", "Title", 1},
		{Paragraph, 0, "Title", "Intro with a link and `code`.", 3},
		{Heading, 2, "Title/Part `one`", "Part `one`", 5},
		{ListItem, 1, "Title/Part `one`", "First item continues here.", 7},
		{ListItem, 2, "Title/Part `one`", "Nested item", 9},
		{ListItem, 1, "Title/Part `one`", "Bold item", 10},
		{ListItem, 1, "Title/Part `one`", "Ordered item", 12},
		{Table, 0, "Title/Part `one`", "", 14},
		{Code, 0, "Title/Part `one`", "", 19},
		{Heading, 3, "Title/Part `one`/Deep", "Deep", 23},
		{Paragraph, 0, "Title/Part `one`/Deep", "Deep text.", 25},
		{Heading, 2, "Title/Part `one`", "Part `one`", 27},
		{Paragraph, 0, "Title/Part `one`", "Second part.", 29},
	}
	if len(doc.Blocks) != len(wants) {
		t.Fatalf("got %d blocks, want %d: %+v", len(doc.Blocks), len(wants), doc.Blocks)
	}
	for i, w := range wants {
		b := doc.Blocks[i]
		got := want{b.Kind, b.Level, strings.Join(b.Section, "/"), b.Text.Plain(), b.Line}
		if got != w {
			t.Errorf("block %d = %+v, want %+v", i, got, w)
		}
	}
	table := doc.Blocks[7]
	if h := []string{table.Header[0].Plain(), table.Header[1].Plain()}; !slices.Equal(h, []string{"Name", "Value"}) {
		t.Errorf("header = %q", h)
	}
	if len(table.Rows) != 2 || table.Rows[0].Cells[0].Plain() != "`a|b`" || table.Rows[1].Line != 17 {
		t.Errorf("rows = %+v", table.Rows)
	}
	if code := doc.Blocks[8]; code.Info != "sh" || code.Code != "# not a heading\n" {
		t.Errorf("code block = %q %q", code.Info, code.Code)
	}
	if links := doc.Blocks[1].Text.Links(); !slices.Equal(links, []string{"other.ja.md#part"}) {
		t.Errorf("links = %q", links)
	}
	if spans := doc.Blocks[1].Text.CodeSpans(); !slices.Equal(spans, []string{"code"}) {
		t.Errorf("code spans = %q", spans)
	}
	if got := doc.Blocks[1].Text.Bare(); got != "Intro with a link and code." {
		t.Errorf("bare = %q", got)
	}
	anchors := []string{doc.Blocks[0].Anchor, doc.Blocks[2].Anchor, doc.Blocks[9].Anchor, doc.Blocks[11].Anchor}
	if !slices.Equal(anchors, []string{"title", "part-one", "deep", "part-one-1"}) {
		t.Errorf("anchors = %q", anchors)
	}
}

func TestSection(t *testing.T) {
	doc, err := Parse("docs/x.ja.md", []byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	blocks, ok := doc.Section("part-one")
	if !ok || len(blocks) != 9 || blocks[len(blocks)-1].Text.Plain() != "Deep text." {
		t.Errorf("section part-one = %d blocks, ok %v", len(blocks), ok)
	}
	if blocks, ok := doc.Section(""); !ok || len(blocks) != len(doc.Blocks) {
		t.Errorf("whole document = %d blocks, ok %v", len(blocks), ok)
	}
	if _, ok := doc.Section("missing"); ok {
		t.Error("a missing anchor selected a section")
	}
	if h, ok := doc.Heading("deep"); !ok || h.Text.Plain() != "Deep" {
		t.Errorf("heading deep = %+v, %v", h, ok)
	}
}

func TestGeneratedRanges(t *testing.T) {
	src := "# T\n\nBefore.\n\n" +
		"<!-- defgen begin: defs/reasons.txtpb -->\n" +
		"| A | B |\n| --- | --- |\n| 1 | 2 |\n" +
		"<!-- defgen end: defs/reasons.txtpb -->\n\n" +
		"Between.\n\n" +
		"<!-- defgen begin: proto/osmia/v1/x.proto -->\n" +
		"```protobuf\nmessage M {}\n```\n" +
		"<!-- defgen end: proto/osmia/v1/x.proto -->\n\n" +
		"<!-- an ordinary comment -->\n\n" +
		"After.\n"
	doc, err := Parse("docs/x.ja.md", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var outside, inside []string
	for _, b := range doc.Blocks {
		text := b.Text.Plain()
		switch b.Kind {
		case Table:
			text = b.Header[0].Plain()
			for _, r := range b.Rows {
				if r.Generated != b.Generated {
					t.Errorf("row at line %d: generated %v, table %v", r.Line, r.Generated, b.Generated)
				}
			}
		case Code:
			text = b.Code
		case Heading, Paragraph, ListItem:
		}
		if b.Generated {
			inside = append(inside, text)
		} else {
			outside = append(outside, text)
		}
	}
	if want := []string{"A", "message M {}\n"}; !slices.Equal(inside, want) {
		t.Errorf("generated blocks = %q, want %q", inside, want)
	}
	if want := []string{"T", "Before.", "Between.", "After."}; !slices.Equal(outside, want) {
		t.Errorf("other blocks = %q, want %q", outside, want)
	}
}

func TestGeneratedRangeErrors(t *testing.T) {
	cases := []struct {
		name, src, want string
	}{
		{"no end", "# T\n\n<!-- defgen begin: defs/a.txtpb -->\n\nText.\n", "docs/x.ja.md:3: generated range of defs/a.txtpb has no end marker"},
		{"no begin", "# T\n\n<!-- defgen end: defs/a.txtpb -->\n", "docs/x.ja.md:3: generated range of defs/a.txtpb ends without a begin marker"},
		{"nested", "<!-- defgen begin: defs/a.txtpb -->\n\n<!-- defgen begin: defs/b.txtpb -->\n", "docs/x.ja.md:3: generated range begins inside the generated range that begins at line 1"},
		{"other source", "<!-- defgen begin: defs/a.txtpb -->\n\n<!-- defgen end: defs/b.txtpb -->\n", "docs/x.ja.md:3: generated range of defs/b.txtpb ends, and the range that begins at line 1 is of defs/a.txtpb"},
		{"malformed", "<!-- defgen start defs/a.txtpb -->\n", `docs/x.ja.md:1: comment "defgen start defs/a.txtpb" starts with "defgen", and is not "defgen begin: <source>" or "defgen end: <source>"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse("docs/x.ja.md", []byte(c.src))
			if err == nil || err.Error() != c.want {
				t.Errorf("error = %v, want %q", err, c.want)
			}
		})
	}
	if _, err := Parse("docs/x.ja.md", []byte("<!-- BEGIN GENERATED -->\n\nText.\n")); err != nil {
		t.Errorf("a comment that is not a defgen marker: %v", err)
	}
}

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Milestone 0：準備":              "milestone-0準備",
		"冪等キー（idempotency_key）":       "冪等キーidempotency_key",
		"ACK / NAK / TERM":            "ack--nak--term",
		"バックグラウンドの INSERT ... SELECT": "バックグラウンドの-insert--select",
		"バックアップ・復旧・スナップショット統一":        "バックアップ復旧スナップショット統一",
		"system.queries と KILL QUERY": "systemqueries-と-kill-query",
		"event の一覧":                   "event-の一覧",
	}
	for in, want := range cases {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestResolveLink(t *testing.T) {
	cases := []struct {
		from, dest, file, anchor string
		ok                       bool
	}{
		{"docs/roadmap.ja.md", "design/api.ja.md#エラー", "docs/design/api.ja.md", "エラー", true},
		{"docs/roadmap.ja.md", "#検証ハーネス", "docs/roadmap.ja.md", "検証ハーネス", true},
		{"docs/design/api.ja.md", "../principles.ja.md", "docs/principles.ja.md", "", true},
		{"docs/roadmap.ja.md", "../AGENTS.md", "AGENTS.md", "", true},
		{"docs/roadmap.ja.md", "https://example.com/x#y", "", "", false},
	}
	for _, c := range cases {
		file, anchor, ok := ResolveLink(c.from, c.dest)
		if file != c.file || anchor != c.anchor || ok != c.ok {
			t.Errorf("ResolveLink(%q, %q) = %q, %q, %v", c.from, c.dest, file, anchor, ok)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(t.TempDir(), "docs/missing.ja.md"); err == nil {
		t.Error("loading a missing file succeeded")
	}
}
