package conformance

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

// The tests in this file check GetServerInfo: the version of the build and
// the level of the finalized features.

// versionVariable is the variable that a release build sets at build time to
// give the binary its version.
const versionVariable = "github.com/jinford/osmiadb/internal/version.version"

func TestGetServerInfoOfABuildWithoutAVersion(t *testing.T) {
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory},
		run: func(t *testing.T, c combination) {
			s := startServer(t)
			checkServerInfo(t, s, c.entryPoint, "0.0")
			t.Logf("covers %s %s", "service", "DatabaseService")
			t.Logf("covers %s %s", "rpc", "DatabaseService.GetServerInfo")
		},
	})
}

func TestGetServerInfoOfAReleaseBuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "osmia-release")
	buildWithVersion(t, path, "26.2")
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory},
		run: func(t *testing.T, c combination) {
			s := startServerAt(t, path)
			checkServerInfo(t, s, c.entryPoint, "26.2")
			t.Logf("covers %s %s", "service", "DatabaseService")
			t.Logf("covers %s %s", "rpc", "DatabaseService.GetServerInfo")
		},
	})
}

// checkServerInfo calls GetServerInfo on s through e. It checks that the
// response has the version want and the feature level 0. Then it stops s, and
// checks that the log line of server_started has the same version.
func checkServerInfo(t *testing.T, s *osmiaServer, e entryPoint, want string) {
	t.Helper()
	got := newClient(t, s, e).getServerInfo(t)
	// The canonical response leaves out the feature level, because it is 0.
	wantOutcome := outcome{method: "GetServerInfo", response: `{"version":"` + want + `"}`}
	if got.response != wantOutcome.response || got.code != 0 {
		t.Fatalf("GetServerInfo = %+v, want %+v", got, wantOutcome)
	}
	t.Logf("covers message GetServerInfoRequest")
	t.Logf("covers message GetServerInfoResponse")
	t.Logf("covers field GetServerInfoResponse.version")
	t.Logf("covers field GetServerInfoResponse.feature_level")
	if code := s.stop(t); code != 0 {
		t.Fatalf("osmia exited with %d after SIGTERM, want 0", code)
	}
	if !slices.ContainsFunc(s.p.logLines(), func(l outputLine) bool {
		return l.fields["event"] == "server_started" && l.fields["version"] == want
	}) {
		t.Errorf("no log line of server_started with the version %q: %q", want, s.p.logLines())
	}
}

// buildWithVersion builds the release build of osmia into the file out, as
// the release build does, and gives it the version v at build time.
func buildWithVersion(t *testing.T, out, v string) {
	t.Helper()
	dependOnSources(t)
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", "-X "+versionVariable+"="+v, "-o", out, osmiaPackage)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s with the version %s: %v\n%s", osmiaPackage, v, err, output)
	}
}

// startServerAt starts the osmia binary at path as startServer starts the
// release build.
func startServerAt(t *testing.T, path string) *osmiaServer {
	t.Helper()
	addr := freeAddress(t)
	s := &osmiaServer{addr: addr}
	s.p = startProgram(t, path, []string{"--in-memory", "--listen", addr}, nil)
	outputCheck.watch(s.p)
	t.Cleanup(func() {
		select {
		case <-s.p.exited:
			return
		default:
		}
		if code := s.stop(t); code != 0 {
			t.Errorf("osmia exited with %d after SIGTERM, want 0", code)
		}
	})
	s.waitForPort(t)
	return s
}
