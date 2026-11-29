package lists

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jinford/osmiadb/tools/specaudit/internal/mdoc"
)

const repoRoot = "../../../.."

func extractRepo(t *testing.T) []List {
	t.Helper()
	all, err := Extract(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func find(all []List, kind, name string) (Item, bool) {
	for _, l := range all {
		for _, it := range l.Items {
			if it.Kind == kind && it.Name == name {
				return it, true
			}
		}
	}
	return Item{}, false
}

func attr(it Item, key string) []string {
	var out []string
	for _, a := range it.Attrs {
		if a.Key == key {
			out = append(out, a.Value)
		}
	}
	return out
}

func TestEveryListYieldsItems(t *testing.T) {
	all := extractRepo(t)
	if len(all) != 15 {
		t.Errorf("got %d lists, want the 15 rows of the table of lists", len(all))
	}
	for _, l := range all {
		if len(l.Items) == 0 {
			t.Errorf("list %q has no items", l.Name)
		}
	}
	for _, loc := range locations {
		for _, kind := range loc.kinds {
			found := false
			for _, l := range all {
				found = found || slices.ContainsFunc(l.Items, func(it Item) bool { return it.Kind == kind })
			}
			if !found {
				t.Errorf("no item of kind %q from %s", kind, loc.link)
			}
		}
	}
}

func TestKnownItems(t *testing.T) {
	all := extractRepo(t)
	cases := []struct {
		kind, name string
		attrs      map[string]string
	}{
		{"reason", "TX_CONFLICT", map[string]string{"code": "ABORTED"}},
		{"reason", "SIZE_LIMIT_EXCEEDED", map[string]string{"code": "RESOURCE_EXHAUSTED"}},
		{"grpc_code", "UNAUTHENTICATED", nil},
		{"metadata", "objectType", map[string]string{"reasons": "OBJECT_NOT_FOUND,OBJECT_ALREADY_EXISTS,DEPENDENTS_EXIST"}},
		{"metadata", "objectName", map[string]string{"reasons": "OBJECT_NOT_FOUND,OBJECT_ALREADY_EXISTS,DEPENDENTS_EXIST"}},
		{"metadata_value", "objectType=token_issuer", nil},
		{"metadata_value", "limit=event", nil},
		{"event", "server_started", map[string]string{"level": "info", "fields": "version,settings"}},
		{"event", "disk_space_recovered", map[string]string{"fields": "disk_free_bytes,disk_write_stop_bytes"}},
		{"event", "audit", map[string]string{"fields": "statement,role_names,token_name,token_issuer_name,subject,trace_id"}},
		{"metric", "osmia_rpc_requests_total", map[string]string{"labels": "method,grpc_code,reason"}},
		{"metric", "osmia_stream_size_bytes", map[string]string{"labels": "schema_name,stream_name"}},
		{"metric", "osmia_consumer_settled_events_total", map[string]string{"labels": "schema_name,consumer_name,action"}},
		{"endpoint", "/healthz", nil},
		{"view", "system.statement_stats", nil},
		{"column", "system.server.tzdata_version", map[string]string{"type": "STRING"}},
		{"statement", "CREATE TOKEN ISSUER", nil},
		{"statement", "TRUNCATE STREAM", nil},
		{"statement", "DELETE FROM dead_letters()", nil},
		{"reserved_word", "SELECT", nil},
		{"reserved_word", "RETURNING", nil},
		{"type", "Array(T)", nil},
		{"operator", "!=", map[string]string{"alias": "<>"}},
		{"operator", "IS [NOT] DISTINCT FROM", nil},
		{"conditional", "NULLIF(a, b)", nil},
		{"function", "json_value", nil},
		{"function", "last_insert_value", nil},
		{"function", "scheduled_events", nil},
		{"stream_setting", "on_full", map[string]string{"default": "'REJECT'"}},
		{"consumer_setting", "ack_wait", map[string]string{"default": "'30 seconds'"}},
		{"token_issuer_setting", "jwks_url", nil},
		{"limit", "SQL の文", map[string]string{"value": "1 MiB"}},
		{"setting_range", "NAK の DELAY", nil},
		{"type_limit", "`JSON` の入れ子は100段までとする。", nil},
		{"name_rule", "テナント ID", nil},
		{"privilege", "CROSS TENANT SELECT", nil},
		{"builtin_role", "monitor", nil},
		{"server_flag", "--in-memory", map[string]string{"default": "false"}},
		{"server_flag", "--raft-advertise", map[string]string{"default": "the same as --raft-listen"}},
		{"server_exit_code", "2", nil},
		{"cli_command", "osmia dlq redrive", map[string]string{"usage": "osmia dlq redrive <consumer>"}},
		{"cli_flag", "--from", map[string]string{"command": "osmia restore"}},
		{"cli_flag", "--addr", map[string]string{"env": "OSMIA_ADDR"}},
		{"cli_exit_code", "1", nil},
		{"cli_json_field", "drift", map[string]string{"command": "osmia migrate status"}},
		{"service", "DatabaseService", nil},
		{"rpc", "DatabaseService.Transaction", map[string]string{"request": "stream TransactionRequest", "response": "stream TransactionResponse"}},
		{"message", "GetServerInfoResponse", nil},
		{"field", "GetServerInfoResponse.feature_level", map[string]string{"type": "uint32", "number": "2"}},
		{"field", "Value.null", map[string]string{"oneof": "kind"}},
		{"enum", "EmitMutation.OnConflict", nil},
		{"enum_value", "EmitMutation.OnConflict.ON_CONFLICT_IGNORE", map[string]string{"number": "1"}},
		{"invariant", "EL-4", nil},
	}
	for _, c := range cases {
		it, ok := find(all, c.kind, c.name)
		if !ok {
			t.Errorf("no item %s %q", c.kind, c.name)
			continue
		}
		for k, v := range c.attrs {
			if got := attr(it, k); !slices.Contains(got, v) {
				t.Errorf("%s %q: attribute %s = %q, want %q", c.kind, c.name, k, got, v)
			}
		}
	}
	dryRun, _ := find(all, "cli_flag", "--dry-run")
	if got := attr(dryRun, "command"); !slices.Equal(got, []string{"osmia migrate up", "osmia dlq redrive", "osmia dlq delete"}) {
		t.Errorf("--dry-run commands = %q", got)
	}
	count, _ := find(all, "function", "count")
	if got := attr(count, "signature"); !slices.Equal(got, []string{"count(*)", "count([DISTINCT] x)"}) {
		t.Errorf("count signatures = %q", got)
	}
}

func TestMovedListsComeFromTheDefinitionFiles(t *testing.T) {
	all := extractRepo(t)
	cases := []struct{ kind, name, file string }{
		{"server_flag", "--config", "defs/serverflags.txtpb"},
		{"server_flag", "--tls-key", "defs/serverflags.txtpb"},
		{"server_exit_code", "0", "defs/serverexitcodes.txtpb"},
	}
	for _, c := range cases {
		it, ok := find(all, c.kind, c.name)
		if !ok {
			t.Errorf("no item %s %q", c.kind, c.name)
			continue
		}
		if it.File != c.file || it.Line == 0 {
			t.Errorf("%s %q is at %s:%d, want a line of %s", c.kind, c.name, it.File, it.Line, c.file)
		}
	}
}

func TestReadDef(t *testing.T) {
	root := fixture(t, map[string]string{
		"proto/osmia/defs/v1/x.proto": defSchemaSrc,
		"defs/x.txtpb":                defHeader + "items {\n  name: \"a\"\n  note: \"one\"\n}\n\nitems {\n  note: \"two\"\n  name: \"b\\\"c\"\n}\n",
	})
	got, err := readDef(root, "defs/x.txtpb")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].name() != "a" || got[0].fields["note"] != "one" || got[0].line != 5 ||
		got[1].name() != `b"c` || got[1].fields["note"] != "two" || got[1].line != 11 {
		t.Errorf("readDef = %+v", got)
	}
}

const (
	defSchemaSrc = "syntax = \"proto3\";\npackage osmia.defs.v1;\nmessage XList {\n  repeated X items = 1;\n}\nmessage X {\n  string name = 1;\n  string note = 2;\n}\n"
	defHeader    = "# proto-file: osmia/defs/v1/x.proto\n# proto-message: osmia.defs.v1.XList\n\n"
)

func TestReadDefFailures(t *testing.T) {
	cases := []struct {
		name, schema, data, want string
	}{
		{"no definition file", defSchemaSrc, "", "open "},
		{"no header comments", defSchemaSrc, "items {\n  name: \"a\"\n}\n", `defs/x.txtpb: the file must begin with the comments "# proto-file: <file>" and "# proto-message: <message>"`},
		{"a schema that does not compile", "message X {", defHeader, "defs/x.txtpb: compile the schema osmia/defs/v1/x.proto:"},
		{"a missing message", defSchemaSrc, strings.Replace(defHeader, "XList", "YList", 1), "defs/x.txtpb: the schema file osmia/defs/v1/x.proto has no message osmia.defs.v1.YList"},
		{"a list message with two fields", strings.Replace(defSchemaSrc, "items = 1;", "items = 1;\n  string title = 2;", 1), defHeader, "defs/x.txtpb: the message osmia.defs.v1.XList must have exactly one field"},
		{"an item that does not begin with the name", strings.Replace(defSchemaSrc, "string name = 1;\n  string note = 2;", "string note = 2;\n  string name = 1;", 1), defHeader, `defs/x.txtpb: the first field of the message osmia.defs.v1.X must be "string name"`},
		{"a field that is not a string", strings.Replace(defSchemaSrc, "string note", "int32 note", 1), defHeader + "items {\n  name: \"a\"\n}\n", "defs/x.txtpb: the field osmia.defs.v1.X.note must be a string"},
		{"an unknown field", defSchemaSrc, defHeader + "items {\n  name: \"a\"\n  shade: \"dark\"\n}\n", "unknown field: shade"},
		{"an empty name", defSchemaSrc, defHeader + "items {\n  note: \"a\"\n}\n", "defs/x.txtpb: item 1 has an empty name"},
		{"a name that is not on its own line", defSchemaSrc, defHeader + "items { name: \"a\" }\n", `defs/x.txtpb: item 1: the name "a" is not on a line of its own`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"proto/osmia/defs/v1/x.proto": c.schema}
			if c.data != "" {
				files["defs/x.txtpb"] = c.data
			}
			_, err := readDef(fixture(t, files), "defs/x.txtpb")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("readDef error = %v, want %q", err, c.want)
			}
		})
	}
}

func TestServerFlagsAreNotCLIFlags(t *testing.T) {
	all := extractRepo(t)
	for _, name := range []string{"--in-memory", "--backup-url", "--backup-retention"} {
		if _, ok := find(all, "cli_flag", name); ok {
			t.Errorf("server flag %s is a CLI flag", name)
		}
	}
	if it, ok := find(all, "cli_flag", "--data-dir"); !ok || !slices.Contains(attr(it, "command"), "osmia restore") {
		t.Errorf("--data-dir of the CLI = %+v, %v", it, ok)
	}
}

// fixture writes the files under a new root and returns the root.
func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func listTable(rows ...string) string {
	return "# Plan\n\n## 検証\n\n#### 一覧の項目\n\n| 一覧 | 場所 |\n| --- | --- |\n" + strings.Join(rows, "\n") + "\n"
}

func TestExtractFailures(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name:  "no table of lists",
			files: map[string]string{"docs/roadmap.ja.md": "# Plan\n\nNothing.\n"},
			want:  []string{`docs/roadmap.ja.md has no heading with the anchor "一覧の項目"`},
		},
		{
			name:  "a list links to no place",
			files: map[string]string{"docs/roadmap.ja.md": listTable("| 予約語 | なし |")},
			want:  []string{`list "予約語" links to no place`},
		},
		{
			name: "a place has no extractor",
			files: map[string]string{
				"docs/roadmap.ja.md":    listTable("| 新しい一覧 | [新しい](design/new.ja.md#一覧) |"),
				"docs/design/new.ja.md": "# New\n\n## 一覧\n",
			},
			want: []string{`list "新しい一覧" links to design/new.ja.md#一覧, and no extractor reads that place`},
		},
		{
			name: "an extractor is not used",
			files: map[string]string{
				"docs/roadmap.ja.md":    listTable("| 予約語 | [予約語](design/sql.ja.md#予約語) |"),
				"docs/design/sql.ja.md": "# SQL\n\n### 予約語\n\n`SELECT`、`FROM`\n",
			},
			want: []string{"the extractor for design/operations.ja.md#監視指標 is not used"},
		},
		{
			name: "the linked heading does not exist",
			files: map[string]string{
				"docs/roadmap.ja.md":    listTable("| 予約語 | [予約語](design/sql.ja.md#予約語) |"),
				"docs/design/sql.ja.md": "# SQL\n\n### Keywords\n",
			},
			want: []string{`list "予約語" at design/sql.ja.md#予約語: docs/design/sql.ja.md has no heading with the anchor "予約語"`},
		},
		{
			name: "a place yields no item",
			files: map[string]string{
				"docs/roadmap.ja.md":    listTable("| 予約語 | [予約語](design/sql.ja.md#予約語) |"),
				"docs/design/sql.ja.md": "# SQL\n\n### 予約語\n\nThe list moved.\n",
			},
			want: []string{`list "予約語" at design/sql.ja.md#予約語: found no item of kind "reserved_word"`},
		},
		{
			name: "the linked document does not exist",
			files: map[string]string{
				"docs/roadmap.ja.md": listTable("| 予約語 | [予約語](design/sql.ja.md#予約語) |"),
			},
			want: []string{`list "予約語" at design/sql.ja.md#予約語: open`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Extract(fixture(t, c.files))
			if err == nil {
				t.Fatal("Extract succeeded")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}

func parse(t *testing.T, src string) *mdoc.Doc {
	t.Helper()
	doc, err := mdoc.Parse("docs/x.ja.md", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func run(t *testing.T, src string, f func(*extraction)) ([]Item, error) {
	t.Helper()
	doc := parse(t, src)
	x := &extraction{doc: doc, blocks: doc.Blocks}
	f(x)
	return x.items, x.err
}

func names(items []Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Kind+":"+it.Name)
	}
	return out
}

func TestProtoList(t *testing.T) {
	src := "# API\n\n```protobuf\n" +
		"syntax = \"proto3\";\n" +
		"service S {\n" +
		"  rpc Get(GetRequest) returns (stream GetResponse); // comment\n" +
		"}\n" +
		"message GetRequest {\n" +
		"  message Inner {}\n" +
		"  enum Mode {\n" +
		"    MODE_A = 0;\n" +
		"  }\n" +
		"  oneof which {\n" +
		"    string a = 1;\n" +
		"  }\n" +
		"  map<string, string> labels = 2;\n" +
		"  repeated Inner inner = 3;\n" +
		"}\n" +
		"```\n"
	items, err := run(t, src, protoList)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"service:S", "rpc:S.Get", "message:GetRequest", "message:GetRequest.Inner",
		"enum:GetRequest.Mode", "enum_value:GetRequest.Mode.MODE_A",
		"field:GetRequest.a", "field:GetRequest.labels", "field:GetRequest.inner",
	}
	if got := names(items); !slices.Equal(got, want) {
		t.Errorf("items = %q, want %q", got, want)
	}
	if got := attr(items[7], "type"); !slices.Equal(got, []string{"map<string, string>"}) {
		t.Errorf("map type = %q", got)
	}
}

func TestProtoListErrors(t *testing.T) {
	cases := map[string]string{
		"message M {\n  string a = ;\n}\n": `docs/x.ja.md:5: cannot read the Protobuf line "string a = ;"`,
		"message M {\n  string a = 1;\n":   "docs/x.ja.md:3: message M has no closing brace",
		"}\n":                              "docs/x.ja.md:4: a closing brace has no opening brace",
	}
	for code, want := range cases {
		_, err := run(t, "# API\n\n```protobuf\n"+code+"```\n", protoList)
		if err == nil || err.Error() != want {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}

func TestHelpers(t *testing.T) {
	doc := parse(t, "`a`、`b`（`c`、d）、e (f、g)\n")
	var got []string
	for _, s := range segments(doc.Blocks[0].Text) {
		got = append(got, s.Plain())
	}
	if want := []string{"`a`", "`b`（`c`、d）", "e (f、g)"}; !slices.Equal(got, want) {
		t.Errorf("segments = %q, want %q", got, want)
	}
	out, in := splitParens(doc.Blocks[0].Text)
	if out.Plain() != "`a`、`b`、e" || in.Plain() != "`c`、df、g" {
		t.Errorf("splitParens = %q, %q", out.Plain(), in.Plain())
	}
	if got := expandVerbs("CREATE / ALTER / DROP TOKEN ISSUER"); !slices.Equal(got, []string{"CREATE TOKEN ISSUER", "ALTER TOKEN ISSUER", "DROP TOKEN ISSUER"}) {
		t.Errorf("expandVerbs = %q", got)
	}
	if got := oneOf(parse(t, "上限。`row`、`event` のどれか。`x` は違う\n").Blocks[0].Text); !slices.Equal(got, []string{"row", "event"}) {
		t.Errorf("oneOf = %q", got)
	}
	lines := []struct {
		line, command string
		flags         []string
	}{
		{"osmia restore --from <URL> [--to-time <時刻>] --data-dir <dir>", "osmia restore", []string{"--from", "--to-time", "--data-dir"}},
		{"osmia sql -c \"SELECT 1\" --format json", "osmia sql", []string{"-c", "--format"}},
		{"--format json", "", []string{"--format"}},
		{"up --dry-run", "", []string{"--dry-run"}},
		{"osmia --listen 0.0.0.0:7600", "osmia", []string{"--listen"}},
		{"SELECT -1", "", nil},
		{"a - b", "", nil},
	}
	for _, c := range lines {
		command, flags := parseCommandLine(c.line)
		if command != c.command || !slices.Equal(flags, c.flags) {
			t.Errorf("parseCommandLine(%q) = %q, %q", c.line, command, flags)
		}
	}
}

func TestViewListRejectsColumnsOutsideAView(t *testing.T) {
	_, err := run(t, "# Views\n\n## Other\n\n| 列 | 型 |\n| --- | --- |\n| a | b |\n", viewList)
	if err == nil || !strings.Contains(err.Error(), "docs/x.ja.md:5: a table of columns is not under the heading of a view") {
		t.Errorf("error = %v", err)
	}
}

func TestAddRejectsEmptyName(t *testing.T) {
	_, err := run(t, "| ロール | 内容 |\n| --- | --- |\n|  | x |\n", firstColumn("builtin_role", "ロール"))
	if err == nil || !strings.Contains(err.Error(), `found an item of kind "builtin_role" with an empty name`) {
		t.Errorf("error = %v", err)
	}
}
