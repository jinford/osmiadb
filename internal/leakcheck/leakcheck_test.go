package leakcheck

import (
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestMain(m *testing.M) { os.Exit(Run(m)) }

func TestEveryEntryHasABinaryAndAReason(t *testing.T) {
	for _, a := range allowed {
		if len(a.binaries) == 0 || a.creator == "" || strings.TrimSpace(a.reason) == "" {
			t.Errorf("the entry %q of the allowed goroutines needs binaries, a creator, and a reason", a.creator)
		}
	}
}

func TestStacksHaveAGoroutineThatRemains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stop := make(chan struct{})
		go blockUntil(stop)
		synctest.Wait()
		found := false
		for _, s := range stacks() {
			if strings.HasPrefix(creator(s), "github.com/osmiadb/osmia/internal/leakcheck.TestStacksHaveAGoroutineThatRemains") && strings.Contains(s, "leakcheck.blockUntil(") {
				found = true
			}
		}
		close(stop)
		if !found {
			t.Error("stacks has no goroutine that runs blockUntil")
		}
	})
}

func blockUntil(stop chan struct{}) { <-stop }

const leaked = "goroutine 7 [chan receive]:\nexample.f(...)\n\t/x.go:1 +0x1\ncreated by example.start in goroutine 1\n\t/x.go:2 +0x2"

func TestCheckFailsWhenAGoroutineRemains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out strings.Builder
		looks := 0
		code := check(&out, func() []string { looks++; return []string{leaked} }, nil, time.Second)
		if code != 1 {
			t.Errorf("check returned %d, want 1", code)
		}
		if !strings.Contains(out.String(), "1 goroutines remain") || !strings.Contains(out.String(), leaked) {
			t.Errorf("check wrote %q, want the count and the stack", out.String())
		}
		if want := int(time.Second/poll) + 1; looks != want {
			t.Errorf("check looked at the goroutines %d times in the wait, want %d", looks, want)
		}
	})
}

func TestCheckPassesWhenTheGoroutinesEndInTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var out strings.Builder
		looks := 0
		code := check(&out, func() []string {
			looks++
			if looks < 3 {
				return []string{leaked}
			}
			return nil
		}, nil, time.Second)
		if code != 0 || out.Len() != 0 {
			t.Errorf("check returned %d and wrote %q, want 0 and nothing", code, out.String())
		}
	})
}

func TestCheckPassesWhenAnEntryAllowsTheGoroutine(t *testing.T) {
	var out strings.Builder
	entries := []entry{{creator: "example", reason: "a test of check"}}
	if code := check(&out, func() []string { return []string{leaked} }, entries, 0); code != 0 {
		t.Errorf("check returned %d and wrote %q, want 0", code, out.String())
	}
}

func TestAnEntryAllowsAGoroutineByItsCreator(t *testing.T) {
	entries := []entry{{creator: "net/http", reason: "a test of isAllowed"}}
	cases := []struct {
		stack string
		want  bool
	}{
		{"goroutine 9 [IO wait]:\nnet/http.(*persistConn).readLoop(0xc000123)\n\t/go/src/net/http/transport.go:2300 +0x1a\ncreated by net/http.(*Transport).dialConn in goroutine 8\n\t/go/src/net/http/transport.go:1800 +0x2b", true},
		{"goroutine 9 [select]:\nnet/http.(*Transport).f()\n\t/x.go:1 +0x1\ncreated by example.start in goroutine 1\n\t/x.go:2 +0x2", false},
		{"goroutine 9 [select]:\nexample.loop()\n\t/x.go:1 +0x1\ncreated by net/http/internal.start in goroutine 1\n\t/x.go:2 +0x2", true},
		{"goroutine 9 [select]:\nexample.loop()\n\t/x.go:1 +0x1\ncreated by net/httpx.start in goroutine 1\n\t/x.go:2 +0x2", false},
		{"goroutine 9 [select]:\nexample.loop()\n\t/x.go:1 +0x1", false},
	}
	for _, c := range cases {
		if got := isAllowed(c.stack, entries); got != c.want {
			t.Errorf("isAllowed(%q) = %v, want %v", c.stack, got, c.want)
		}
	}
}

func TestAnEntryAppliesOnlyToItsBinaries(t *testing.T) {
	for _, a := range allowed {
		for _, pkg := range a.binaries {
			if !slices.ContainsFunc(allowedIn(pkg), func(b entry) bool { return b.creator == a.creator }) {
				t.Errorf("allowedIn(%s) has no entry for %s", pkg, a.creator)
			}
		}
	}
	if got := allowedIn("github.com/osmiadb/osmia/internal/server"); slices.ContainsFunc(got, func(b entry) bool { return strings.Contains(b.creator, "kv_test") }) {
		t.Errorf("allowedIn(internal/server) = %v, want no entry of the tests of internal/storage/kv", got)
	}
	if got := allowedIn("github.com/osmiadb/osmia/internal/vfs"); len(got) != 0 {
		t.Errorf("allowedIn(internal/vfs) = %v, want no entries", got)
	}
}

func TestPackageOfAFunction(t *testing.T) {
	cases := map[string]string{
		"github.com/osmiadb/osmia/internal/storage/kv_test.TestMain": "github.com/osmiadb/osmia/internal/storage/kv",
		"github.com/osmiadb/osmia/internal/server.TestMain":          "github.com/osmiadb/osmia/internal/server",
		"github.com/osmiadb/osmia/tools/defgen.setUpAndRun":          "github.com/osmiadb/osmia/tools/defgen",
		"github.com/osmiadb/osmia/internal/leakcheck.(*T).m":         "github.com/osmiadb/osmia/internal/leakcheck",
	}
	for fn, want := range cases {
		if got := packageOf(fn); got != want {
			t.Errorf("packageOf(%q) = %q, want %q", fn, got, want)
		}
	}
}

// TestTheFuzzingEntryAllowsTheGoroutineOfTheFuzzingEngine checks the entry
// that Run adds with -test.fuzz against the stack of the goroutine that the
// fuzzing engine leaves.
func TestTheFuzzingEntryAllowsTheGoroutineOfTheFuzzingEngine(t *testing.T) {
	const stack = `goroutine 20 [syscall]:
os/signal.signal_recv()
	/go/src/runtime/sigqueue.go:152 +0x98
os/signal.loop()
	/go/src/os/signal/signal_unix.go:23 +0x13
created by os/signal.Notify.func2.1 in goroutine 33
	/go/src/os/signal/signal.go:164 +0x1f`
	if !isAllowed(stack, []entry{fuzzing}) {
		t.Error("the entry of fuzzing does not allow the goroutine of os/signal")
	}
	if isAllowed(stack, allowedIn("github.com/osmiadb/osmia/internal/server")) {
		t.Error("the entries of a binary allow the goroutine of os/signal without -test.fuzz")
	}
}

// TestNoEntryAllowsAGoroutineOfTheStoreOnTheStorageEngine checks the entries
// of the test binary of internal/storage/kv: they allow the goroutines of the
// store on Pebble that a broken store leaves, and not the owner goroutine of
// the store on the storage engine, which ends after a break.
func TestNoEntryAllowsAGoroutineOfTheStoreOnTheStorageEngine(t *testing.T) {
	entries := allowedIn("github.com/osmiadb/osmia/internal/storage/kv")
	created := func(fn string) string {
		return "goroutine 9 [select]:\nexample.loop()\n\t/x.go:1 +0x1\ncreated by " + fn + " in goroutine 1\n\t/x.go:2 +0x2"
	}
	cases := map[string]bool{
		"github.com/osmiadb/osmia/internal/storage/kv.Open.func1":                  true,
		"github.com/osmiadb/osmia/internal/storage/kv.(*pebbleStore).wait.func1":   true,
		"github.com/osmiadb/osmia/internal/storage/kv.OpenEngine":                  false,
		"github.com/osmiadb/osmia/internal/storage/kv.(*EngineStore).run":          false,
		"github.com/osmiadb/osmia/internal/storage/kv/internal/engine.(*Engine).x": false,
	}
	for fn, want := range cases {
		if got := isAllowed(created(fn), entries); got != want {
			t.Errorf("a goroutine created by %s is allowed: %v, want %v", fn, got, want)
		}
	}
}
