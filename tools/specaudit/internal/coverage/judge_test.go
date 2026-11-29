package coverage

import (
	"strings"
	"testing"

	"github.com/jinford/osmiadb/tools/specaudit/internal/lists"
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

const conformance = "example.com/fx/test/conformance"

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
	res, err := ReadResults(strings.NewReader(out), conformance)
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
		_, err := ReadResults(strings.NewReader(out), conformance)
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
	}
	impl := &Implementation{
		used:       map[Key]bool{{"reason", "INVALID_REQUEST"}: true, {"event", "server_started"}: true},
		unresolved: map[Key]string{{"reason", "NO_SUCH"}: "the generated package has no identifier NoSuch"},
		supported:  map[string]bool{"reason": true, "event": true, "rpc": true},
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
		`{"Action":"pass","Package":"example.com/fx/test/conformance","Test":"TestA"}`,
	)), conformance)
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
	)), conformance)
	if err != nil {
		t.Fatal(err)
	}
	got = Input{Milestone: 2, Items: items[:2], Scope: readScope(t, "[[item]]\nkind = \"reason\"\nname = \"INVALID_REQUEST\"\nmilestone = 1\n[[item]]\nkind = \"reason\"\nname = \"TX_CONFLICT\"\nmilestone = 3\n"), Impl: impl, Results: res}.Judge()
	if len(got) != 0 {
		t.Errorf("Judge() = %q, want no problem", got)
	}
}
