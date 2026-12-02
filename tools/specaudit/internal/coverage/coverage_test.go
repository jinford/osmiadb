package coverage

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/tools/specaudit/internal/lists"
)

// fixture is a module with stand-ins for the generated packages, and with
// code that uses some of their items.
const fixture = "../../testdata/coverage"

// loadFixture loads the fixture with the build tags in tags.
func loadFixture(t *testing.T, items []lists.Item, tags string) *Implementation {
	t.Helper()
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", tags)
	impl, err := Load(fixture, items)
	if err != nil {
		t.Fatal(err)
	}
	return impl
}

func item(kind, name string, attrs ...lists.Attr) lists.Item {
	return lists.Item{Kind: kind, Name: name, Attrs: attrs, File: "list.md", Line: 1}
}

// fixtureItems are the items of the fixture. used tells whether the
// non-generated code under cmd/ and internal/ uses each one.
var fixtureItems = []struct {
	item lists.Item
	used bool
}{
	{item("reason", "INVALID_REQUEST"), true},
	{item("reason", "TX_CONFLICT"), false},             // only a generated file uses it
	{item("grpc_code", "INTERNAL"), false},             // nothing uses it
	{item("metadata", "objectName"), false},            // nothing uses it
	{item("event", "server_started"), true},            // a call
	{item("event", "server_stopped"), false},           // only a test uses it
	{item("metric", "osmia_build_info"), true},         // through the generated function that registers it
	{item("metric", "osmia_rpc_requests_total"), true}, // through a generated function that calls another one
	{item("metric", "osmia_tx_commits_total"), false},  // only through a generated function that reaches every metric
	{item("server_flag", "--in-memory"), true},         // a value
	{item("server_flag", "--data-dir"), false},         // only a generated file uses it
	{item("server_exit_code", "0"), true},              // used under cmd/
	{item("server_exit_code", "2"), false},             // only a test uses it
	{item("endpoint", "/metrics"), true},               // a pattern of http.ServeMux
	{item("endpoint", "/healthz"), false},              // only a generated file has it
	{item("endpoint", "gRPC / HTTP/JSON RPC"), true},   // the handler is registered
	{item("rpc", "DatabaseService.GetServerInfo", lists.Attr{Key: "request", Value: "GetServerInfoRequest"}, lists.Attr{Key: "response", Value: "GetServerInfoResponse"}), true},
	{item("rpc", "DatabaseService.Query", lists.Attr{Key: "response", Value: "stream QueryResponse"}), false}, // from the Unimplemented handler
	{item("field", "GetServerInfoResponse.version"), true},                                                    // a key of a composite literal
	{item("field", "GetServerInfoResponse.extra"), true},                                                      // the response of an implemented RPC
	{item("field", "GetServerInfoResponse.value"), true},
	{item("field", "QueryResponse.rows"), false},
	{item("field", "Value.null", lists.Attr{Key: "oneof", Value: "kind"}), false},
	{item("enum_value", "EmitMutation.OnConflict.ON_CONFLICT_IGNORE", lists.Attr{Key: "number", Value: "1"}), false},
	{item("service", "DatabaseService"), true},              // the handler is registered
	{item("message", "GetServerInfoRequest"), true},         // the request of an implemented RPC
	{item("message", "GetServerInfoResponse"), true},        // the response of an implemented RPC
	{item("message", "Value"), true},                        // the code makes one
	{item("message", "QueryResponse"), false},               // the response of an RPC that is not implemented
	{item("view", "system.server"), false},                  // a kind that the check does not find in the code
	{item("statement", "SELECT"), false},                    // only the parser uses its kind
	{item("statement", "INSERT"), false},                    // only the parser uses its kind
	{item("statement", "DELETE"), true},                     // the type of its node
	{item("statement", "DELETE FROM dead_letters()"), true}, // the type of its node, whose Kind method can return it
	{item("statement", "DROP TABLE"), true},                 // the constant of its kind
	{item("type", "BOOL"), true},
	{item("type", "INT64"), false},                     // only the parser uses it
	{item("type", "DECIMAL(p, s)"), false},             // nothing outside the parser uses it
	{item("type", "Array(T)"), false},                  // nothing outside the parser uses it
	{item("operator", "+"), true},                      // a constant
	{item("operator", "-"), false},                     // only the parser uses it
	{item("operator", "IS [NOT] DISTINCT FROM"), true}, // one of its two constants
	{item("operator", "[NOT] IN"), true},               // the type of its node
	{item("operator", "[NOT] LIKE"), false},            // only the parser uses it
	{item("metadata_value", "limit=row"), true},        // a named constant in the same call as the field
	{item("metadata_value", "limit=request"), false},   // the constant is not in the call that gets the field
}

func allFixtureItems() []lists.Item {
	var out []lists.Item
	for _, f := range fixtureItems {
		out = append(out, f.item)
	}
	return out
}

func TestLoadFindsTheItemsThatTheCodeUses(t *testing.T) {
	impl := loadFixture(t, allFixtureItems(), "")
	for _, f := range fixtureItems {
		k := Key{f.item.Kind, f.item.Name}
		if got := impl.used[k]; got != f.used {
			t.Errorf("used[%s] = %v, want %v", k, got, f.used)
		}
	}
	if len(impl.unresolved) != 0 {
		t.Errorf("unresolved = %q, want none", impl.unresolved)
	}
	if len(impl.Reverse) != 0 {
		t.Errorf("Reverse = %q, want none", impl.Reverse)
	}
	if len(impl.Unimplemented) != 1 || !strings.Contains(impl.Unimplemented[0], filepath.Join("internal", "server", "server.go")) {
		t.Errorf("Unimplemented = %q, want the one place in internal/server/server.go", impl.Unimplemented)
	}
	if impl.supported["view"] || !impl.supported["rpc"] || !impl.supported["statement"] {
		t.Errorf("supported = %v, want rpc and statement, and not view", impl.supported)
	}
	if impl.Module != "example.com/fx" {
		t.Errorf("Module = %q, want example.com/fx", impl.Module)
	}
}

func TestLoadFindsWhatNoListHas(t *testing.T) {
	impl := loadFixture(t, allFixtureItems(), "-tags=bad")
	want := []string{
		"sets the reason of an ErrorInfo to the constant \"MADE_UP\"",
		"sets the reason of an ErrorInfo to the constant \"ALSO_MADE_UP\"",
		"calls slog Info,",
		"calls slog WarnContext,",
		"calls slog Log with the constant level slog.LevelError",
		"calls log Printf,",
		"passes the constant gRPC code connect.CodeInternal to connect.NewError",
	}
	if len(impl.Reverse) != len(want) {
		t.Errorf("Reverse has %d places, want %d: %q", len(impl.Reverse), len(want), impl.Reverse)
	}
	for _, w := range want {
		if !slices.ContainsFunc(impl.Reverse, func(r string) bool {
			return strings.Contains(r, filepath.Join("internal", "bad", "bad.go")) && strings.Contains(r, w)
		}) {
			t.Errorf("Reverse has no place in internal/bad/bad.go that %s: %q", w, impl.Reverse)
		}
	}
}

func TestLoadFindsAFieldThatTheListDoesNotHave(t *testing.T) {
	var items []lists.Item
	for _, it := range allFixtureItems() {
		if it.Name != "Value.null" {
			items = append(items, it)
		}
	}
	impl := loadFixture(t, items, "")
	if len(impl.Reverse) != 1 || !strings.Contains(impl.Reverse[0], "the message Value, which an RPC of the list returns, has the field null, and the list does not have it") {
		t.Errorf("Reverse = %q, want the field Value.null", impl.Reverse)
	}
}

func TestLoadFindsAResponseWithoutGoType(t *testing.T) {
	items := []lists.Item{item("rpc", "DatabaseService.Query", lists.Attr{Key: "response", Value: "NoSuchResponse"})}
	impl := loadFixture(t, items, "")
	if len(impl.Reverse) != 1 || !strings.Contains(impl.Reverse[0], "has no Go type for the message NoSuchResponse") {
		t.Errorf("Reverse = %q, want the message without a Go type", impl.Reverse)
	}
}

func TestLoadReportsAnItemWithoutGeneratedIdentifier(t *testing.T) {
	cases := []struct {
		it   lists.Item
		want string
	}{
		{item("reason", "NO_SUCH"), "has no identifier NoSuch"},
		{item("metadata", "noSuch"), "has no identifier MetadataNoSuch"},
		{item("event", "no_such"), "has no identifier NoSuch"},
		{item("server_flag", "--no-such"), "has no identifier NoSuch"},
		{item("server_exit_code", "9"), "has no identifier Code9"},
		{item("rpc", "DatabaseService.NoSuch"), "has no method NoSuch"},
		{item("rpc", "NoService"), "has no service"},
		{item("service", "NoSuchService"), "has no identifier RegisterNoSuchServiceHandler"},
		{item("message", "NoSuchMessage"), "has no Go type for the message NoSuchMessage"},
		{item("rpc", "NoSuchService.Query"), "has no identifier NoSuchServiceHandler"},
		{item("field", "GetServerInfoResponse.no_such"), "has no field with the Protobuf name no_such"},
		{item("field", "NoSuchMessage.version"), "has no Go type for the message NoSuchMessage"},
		{item("field", "nodot"), "has no message"},
		{item("enum_value", "EmitMutation.OnConflict.X"), "has no constant with the number \"\""},
		{item("enum_value", "NoSuchEnum.X"), "has no Go type for the enum NoSuchEnum"},
		{item("enum_value", "nodot"), "has no enum"},
		{item("metric", "osmia_no_such"), "has no identifier OsmiaNoSuch"},
		{item("rpc", "DatabaseServiceHandler.GetServerInfo"), "has no identifier DatabaseServiceHandlerHandler"},
		{item("rpc", "UnimplementedDatabaseService.Query"), "is not an interface"},
		{item("grpc_code", "NOT_A_CODE"), "has no identifier NotACode"},
		{item("field", "GetServerInfoResponse.state"), "has no field with the Protobuf name state"},
		{item("statement", "NO SUCH"), `has no statement with the name "NO SUCH"`},
		{item("type", "Nullable(T)"), `has no type with the name "NULLABLE"`},
		{item("operator", "<=>"), `has no identifier of the parser for the operator "<=>"`},
		{item("operator", "<"), "has no identifier OpLt"},
		{item("metadata_value", "limit"), "is not <field>=<value>"},
		{item("metadata_value", "noSuch=x"), "has no identifier MetadataNoSuch"},
		{item("server_flag", "--in-memory"), ""},
		{item("endpoint", "/no-such"), ""},
	}
	var items []lists.Item
	for _, c := range cases {
		items = append(items, c.it)
	}
	impl := loadFixture(t, items, "")
	for _, c := range cases {
		k, want := Key{c.it.Kind, c.it.Name}, c.want
		got, ok := impl.unresolved[k]
		if want == "" {
			if ok {
				t.Errorf("unresolved[%s] = %q, want none", k, got)
			}
			continue
		}
		if !strings.Contains(got, want) {
			t.Errorf("unresolved[%s] = %q, want it to contain %q", k, got, want)
		}
	}
}

func TestLoadFailures(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	if _, err := Load(t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "read the module path") {
		t.Errorf("Load of a root without go.mod returned %v, want an error about the module path", err)
	}

	noModule := t.TempDir()
	writeFile(t, noModule, "go.mod", "go 1.27\n")
	if _, err := Load(noModule, nil); err == nil || !strings.Contains(err.Error(), "has no module line") {
		t.Errorf("Load of a go.mod without a module line returned %v, want an error about the module line", err)
	}

	noParser := t.TempDir()
	writeFile(t, noParser, "go.mod", "module example.com/noparser\n\ngo 1.27\n")
	writeFile(t, noParser, "cmd/a/main.go", "package main\n\nfunc main() {}\n")
	writeFile(t, noParser, "internal/a/a.go", "package a\n")
	impl, err := Load(noParser, []lists.Item{item("statement", "SELECT"), item("operator", "+")})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []Key{{"statement", "SELECT"}, {"operator", "+"}} {
		if got := impl.unresolved[k]; !strings.Contains(got, "the package example.com/noparser/internal/queryprocessor/sql/syntax does not exist") {
			t.Errorf("unresolved[%s] = %q, want an error about the missing parser", k, got)
		}
	}

	broken := t.TempDir()
	writeFile(t, broken, "go.mod", "module example.com/broken\n\ngo 1.27\n")
	writeFile(t, broken, "internal/a/a.go", "package a\n\nvar X int = \"not an int\"\n")
	if _, err := Load(broken, nil); err == nil || !strings.Contains(err.Error(), "example.com/broken/internal/a") {
		t.Errorf("Load of a package that does not compile returned %v, want an error that names the package", err)
	}
}

func writeFile(t *testing.T, root, name, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNames(t *testing.T) {
	for name, want := range map[string]string{
		"TX_CONFLICT":      "TxConflict",
		"server_started":   "ServerStarted",
		"in-memory":        "InMemory",
		"osmia_build_info": "OsmiaBuildInfo",
	} {
		if got := goName(name); got != want {
			t.Errorf("goName(%q) = %q, want %q", name, got, want)
		}
	}
	if got := camelName("leaderAddress"); got != "LeaderAddress" {
		t.Errorf("camelName(%q) = %q, want %q", "leaderAddress", got, "LeaderAddress")
	}
}
