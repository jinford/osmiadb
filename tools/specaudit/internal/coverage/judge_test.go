package coverage

import (
	"strings"
	"testing"

	"github.com/osmiadb/osmia/tools/specaudit/internal/lists"
)

func readScope(t *testing.T, s string) *Scope {
	t.Helper()
	scope, err := ReadScope(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func TestReadScope(t *testing.T) {
	s := readScope(t, `
[[item]]
kind = "rpc"
name = "DatabaseService.GetServerInfo"
milestone = 1

[[item]]
kind = "reason"
name = "TX_CONFLICT"
milestone = 3

[[item]]
kind = "reason"
name = "INVALID_REQUEST"
`)
	if got := len(s.keys()); got != 3 {
		t.Errorf("the scope names %d items, want 3", got)
	}
	if got := s.upTo(2); len(got) != 1 || got[0] != (Key{"rpc", "DatabaseService.GetServerInfo"}) {
		t.Errorf("upTo(2) = %v, want only the RPC", got)
	}
	if got := s.Count(3); got != 2 {
		t.Errorf("Count(3) = %d, want 2", got)
	}
	if got := s.Count(0); got != 0 {
		t.Errorf("Count(0) = %d, want 0", got)
	}
	var none *Scope
	if none.Count(5) != 0 || len(none.keys()) != 0 {
		t.Error("a nil scope has items")
	}
}

func TestBuildScope(t *testing.T) {
	old := readScope(t, "[[item]]\nkind = \"reason\"\nname = \"A\"\nmilestone = 2\n\n[[item]]\nkind = \"reason\"\nname = \"GONE\"\nmilestone = 1\n\n[[item]]\nkind = \"reason\"\nname = \"UNSET\"\n")
	items := []lists.Item{{Kind: "reason", Name: "B"}, {Kind: "reason", Name: "A"}, {Kind: "reason", Name: "B"}}
	merged, dropped := BuildScope(items, old)
	want := []ScopeEntry{{Key{"reason", "B"}, 0}, {Key{"reason", "A"}, 2}}
	if got := merged.Entries(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("merged = %v, want %v", got, want)
	}
	if len(dropped) != 1 || dropped[0] != (ScopeEntry{Key{"reason", "GONE"}, 1}) {
		t.Errorf("dropped = %v, want only reason GONE", dropped)
	}
	data, err := merged.Encode()
	if err != nil {
		t.Fatal(err)
	}
	again, err := ReadScope(strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Entries(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("the encoded scope reads as %v, want %v", got, want)
	}
	if fresh, none := BuildScope(items[:1], nil); len(fresh.Entries()) != 1 || none != nil {
		t.Errorf("BuildScope without an old scope = %v, %v", fresh.Entries(), none)
	}
}

func TestReadScopeFailures(t *testing.T) {
	for want, s := range map[string]string{
		"unknown key":                            "[[item]]\nkind = \"rpc\"\nname = \"A.B\"\nmilestone = 1\nnote = \"x\"\n",
		"item 1 has no kind":                     "[[item]]\nname = \"A.B\"\nmilestone = 1\n",
		"item 1 (rpc) has no name":               "[[item]]\nkind = \"rpc\"\nmilestone = 1\n",
		"has the milestone 0":                    "[[item]]\nkind = \"rpc\"\nname = \"A.B\"\nmilestone = 0\n",
		"item 2 names rpc A.B, which an earlier": "[[item]]\nkind = \"rpc\"\nname = \"A.B\"\nmilestone = 1\n[[item]]\nkind = \"rpc\"\nname = \"A.B\"\nmilestone = 2\n",
		"toml":                                   "[[item]\n",
	} {
		_, err := ReadScope(strings.NewReader(s))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ReadScope(%q) = %v, want an error with %q", s, err, want)
		}
	}
}

const (
	module      = "example.com/fx"
	conformance = module + "/test/conformance"
)

// events returns lines of go test -json output.
func events(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func TestReadResults(t *testing.T) {
	out := events(
		`{"Action":"run","Package":"example.com/fx/test/conformance","Test":"TestA"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:10: covers reason INVALID_REQUEST\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:11: covers endpoint gRPC / HTTP/JSON RPC\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:12: something else\n"}`,
		`{"Action":"pass","Package":"example.com/fx/test/conformance","Test":"TestA"}`,
		// A test that fails covers nothing.
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestB/grpc","Output":"    b_test.go:5: covers event server_started\n"}`,
		`{"Action":"fail","Package":"example.com/fx/test/conformance","Test":"TestB/grpc"}`,
		// A test outside the conformance tests covers nothing.
		`{"Action":"output","Package":"example.com/fx/internal/server","Test":"TestC","Output":"    c_test.go:5: covers event server_stopped\n"}`,
		`{"Action":"pass","Package":"example.com/fx/internal/server","Test":"TestC"}`,
		// A package under the conformance tests is a conformance test.
		`{"Action":"output","Package":"example.com/fx/test/conformance/sub","Test":"TestD","Output":"    d_test.go:5: covers rpc DatabaseService.GetServerInfo\n"}`,
		`{"Action":"pass","Package":"example.com/fx/test/conformance/sub","Test":"TestD"}`,
		// A test that does not end covers nothing.
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestE","Output":"    e_test.go:5: covers metric osmia_build_info\n"}`,
		``,
		`{"Action":"pass","Package":"example.com/fx/test/conformance"}`,
	)
	res, err := ReadResults(strings.NewReader(out), module)
	if err != nil {
		t.Fatal(err)
	}
	want := map[Key]bool{
		{"reason", "INVALID_REQUEST"}:            true,
		{"endpoint", "gRPC / HTTP/JSON RPC"}:     true,
		{"rpc", "DatabaseService.GetServerInfo"}: true,
	}
	if len(res.covered) != len(want) {
		t.Errorf("covered = %v, want %v", res.covered, want)
	}
	for k := range want {
		if !res.covered[k] {
			t.Errorf("covered has no %s", k)
		}
	}
	if len(res.claims) != 3 || res.claims[0].test != conformance+".TestA" {
		t.Errorf("claims = %v, want 3 claims, the first of TestA", res.claims)
	}
}

func TestReadResultsFailures(t *testing.T) {
	for want, out := range map[string]string{
		"line 1 is not a test event": "not json\n",
		`must be "covers <kind> <name>"`: events(
			`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:10: covers reason\n"}`,
		),
	} {
		_, err := ReadResults(strings.NewReader(out), module)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ReadResults(%q) = %v, want an error with %q", out, err, want)
		}
	}
}

func TestJudge(t *testing.T) {
	items := []lists.Item{
		item("reason", "INVALID_REQUEST"),
		item("reason", "TX_CONFLICT"),
		item("event", "server_started"),
		item("rpc", "DatabaseService.GetServerInfo"),
		item("statement", "SELECT"),
		item("reason", "NO_SUCH"),
		item("reason", "NO_SUCH"), // the same item, from another place
		// The Go runtime sets this exit code, so no code uses it.
		item("server_exit_code", "2", lists.GoRuntime),
	}
	impl := &Implementation{
		used:       map[Key]bool{{"reason", "INVALID_REQUEST"}: true, {"event", "server_started"}: true},
		unresolved: map[Key]string{{"reason", "NO_SUCH"}: "the generated package has no identifier NoSuch"},
		supported:  map[string]bool{"reason": true, "event": true, "rpc": true, "server_exit_code": true},
		Reverse:    []string{"bad.go:1:1: calls slog Info"},
	}
	scope := readScope(t, `
[[item]]
kind = "reason"
name = "INVALID_REQUEST"
milestone = 1

[[item]]
kind = "event"
name = "server_started"
milestone = 1

[[item]]
kind = "rpc"
name = "DatabaseService.GetServerInfo"
milestone = 1

[[item]]
kind = "server_exit_code"
name = "2"
milestone = 1

[[item]]
kind = "statement"
name = "SELECT"
milestone = 1

[[item]]
kind = "reason"
name = "NO_SUCH"
milestone = 1

[[item]]
kind = "reason"
name = "TX_CONFLICT"
milestone = 3

[[item]]
kind = "reason"
name = "NOT_IN_A_LIST"
milestone = 2
`)
	res, err := ReadResults(strings.NewReader(events(
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:1: covers reason INVALID_REQUEST\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:2: covers rpc DatabaseService.GetServerInfo\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:3: covers reason MADE_UP\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:4: covers server_exit_code 2\n"}`,
		`{"Action":"pass","Package":"example.com/fx/test/conformance","Test":"TestA"}`,
	)), module)
	if err != nil {
		t.Fatal(err)
	}
	got := Input{Milestone: 1, Items: items, Scope: scope, Impl: impl, Results: res}.Judge()
	want := []string{
		"list.md:1: reason NO_SUCH: the generated package has no identifier NoSuch",
		"the scope names reason NOT_IN_A_LIST, and no list has that item",
		`list.md:1: event server_started: no conformance test that passed wrote the log line "covers event server_started"`,
		"list.md:1: rpc DatabaseService.GetServerInfo: is not in the implementation: no non-generated code under cmd/ or internal/ uses it",
		`list.md:1: statement SELECT: the check cannot find an item of the kind "statement" in the implementation`,
		"example.com/fx/test/conformance.TestA covers reason MADE_UP, and no list has that item",
		"bad.go:1:1: calls slog Info",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Judge() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Without test results, no item in the scope is covered.
	got = Input{Milestone: 1, Items: items[:1], Scope: readScope(t, "[[item]]\nkind = \"reason\"\nname = \"INVALID_REQUEST\"\nmilestone = 1\n"), Impl: impl}.Judge()
	if len(got) != 2 || !strings.Contains(got[0], "no conformance test that passed") {
		t.Errorf("Judge() without results = %q, want the item without a test and the reverse place", got)
	}

	// An item that is used and covered passes, and an item of a later
	// milestone is not checked.
	impl.Reverse = nil
	res, err = ReadResults(strings.NewReader(events(
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:1: covers reason INVALID_REQUEST\n"}`,
		`{"Action":"pass","Package":"example.com/fx/test/conformance","Test":"TestA"}`,
	)), module)
	if err != nil {
		t.Fatal(err)
	}
	got = Input{Milestone: 2, Items: items[:2], Scope: readScope(t, "[[item]]\nkind = \"reason\"\nname = \"INVALID_REQUEST\"\nmilestone = 1\n[[item]]\nkind = \"reason\"\nname = \"TX_CONFLICT\"\nmilestone = 3\n"), Impl: impl, Results: res}.Judge()
	if len(got) != 0 {
		t.Errorf("Judge() = %q, want no problem", got)
	}
}

func TestJudgeBoundsInvariantsAndParts(t *testing.T) {
	items := []lists.Item{
		item("limit", "SQL の文"),
		item("limit", "ヘッダ"),
		item("setting_range", "max_deliver"),
		item("invariant", "EL-1"),
		item("invariant", "EL-2"),
		item("service", "DatabaseService"),
		item("rpc", "DatabaseService.GetServerInfo", lists.Attr{Key: "request", Value: "GetServerInfoRequest"}, lists.Attr{Key: "response", Value: "GetServerInfoResponse"}),
		item("message", "GetServerInfoRequest"),
		item("message", "Value"),
		item("message", "QueryResponse"),
		item("field", "Value.null"),
	}
	var scope strings.Builder
	used := map[Key]bool{}
	for _, it := range items {
		scope.WriteString("[[item]]\nkind = \"" + it.Kind + "\"\nname = \"" + it.Name + "\"\nmilestone = 1\n\n")
		used[Key{it.Kind, it.Name}] = true
	}
	impl := &Implementation{
		used:      used,
		supported: map[string]bool{"service": true, "rpc": true, "message": true, "field": true},
	}
	res, err := ReadResults(strings.NewReader(events(
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:1: covers limit/at SQL の文\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:2: covers limit/over SQL の文\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:3: covers limit/at ヘッダ\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:4: covers rpc DatabaseService.GetServerInfo\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:5: covers field Value.null\n"}`,
		`{"Action":"pass","Package":"example.com/fx/test/conformance","Test":"TestA"}`,
		// The output check covers an invariant from outside the conformance
		// tests, and covers nothing else there.
		`{"Action":"output","Package":"example.com/fx/test/outputcheck","Test":"TestOutput","Output":"    o_test.go:1: covers invariant EL-1\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/outputcheck","Test":"TestOutput","Output":"    o_test.go:2: covers setting_range/at max_deliver\n"}`,
		`{"Action":"output","Package":"example.com/fx/test/outputcheck","Test":"TestOutput","Output":"    o_test.go:3: covers message QueryResponse\n"}`,
		`{"Action":"pass","Package":"example.com/fx/test/outputcheck","Test":"TestOutput"}`,
		// A package outside the module covers nothing.
		`{"Action":"output","Package":"example.org/other","Test":"TestX","Output":"    x_test.go:1: covers invariant EL-2\n"}`,
		`{"Action":"pass","Package":"example.org/other","Test":"TestX"}`,
	)), module)
	if err != nil {
		t.Fatal(err)
	}
	got := Input{Milestone: 1, Items: items, Scope: readScope(t, scope.String()), Impl: impl, Results: res}.Judge()
	want := []string{
		`list.md:1: limit ヘッダ: is not in the implementation: no conformance test that passed wrote the log line "covers limit/over ヘッダ", which shows that a value beyond the bound fails`,
		`list.md:1: setting_range max_deliver: is not in the implementation: no conformance test that passed wrote the log line "covers setting_range/over max_deliver", which shows that a value beyond the bound fails`,
		`list.md:1: setting_range max_deliver: no conformance test that passed wrote the log line "covers setting_range/at max_deliver", which shows that a value at the bound passes`,
		`list.md:1: invariant EL-2: no test that passed wrote the log line "covers invariant EL-2"`,
		`list.md:1: message QueryResponse: no conformance test that passed wrote the log line "covers message QueryResponse"`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Judge() =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReadResultsRejectsABoundOfAnotherKind(t *testing.T) {
	for _, text := range []string{"covers reason/at TX_CONFLICT", "covers limit/under SQL の文"} {
		out := events(`{"Action":"output","Package":"example.com/fx/test/conformance","Test":"TestA","Output":"    a_test.go:1: ` + text + `\n"}`)
		_, err := ReadResults(strings.NewReader(out), module)
		if err == nil || !strings.Contains(err.Error(), `have the boundary values "at" and "over"`) {
			t.Errorf("ReadResults(%q) = %v, want an error about the boundary values", text, err)
		}
	}
}
