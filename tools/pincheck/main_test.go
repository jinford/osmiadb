package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const hash = "11d5960a326750d5838078e36cf38b85af677262"

// writeTree writes the files into a new directory and returns its path. The
// keys are slash-separated paths.
func writeTree(t *testing.T, files map[string]string) string {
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

func runPincheck(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestPinned(t *testing.T) {
	root := writeTree(t, map[string]string{
		".github/workflows/ci.yml": `jobs:
  a:
    steps:
      - uses: actions/checkout@` + hash + ` # v4.4.0
      - uses: ./.github/actions/go
      - name: Lint
        uses: "golangci/golangci-lint-action@` + hash + `" # v8.0.0
      - uses: docker://alpine@sha256:` + strings.Repeat("a", 64) + `
  b:
    uses: octo/repo/.github/workflows/w.yml@` + hash + ` # v1.0.0
`,
		".github/actions/go/action.yml": `runs:
  steps:
    - uses: actions/cache@` + hash + ` # v4.3.0
`,
	})
	code, stdout, stderr := runPincheck(root)
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("code %d, stdout %q, stderr %q; want 0 and no output", code, stdout, stderr)
	}
}

func TestUnpinned(t *testing.T) {
	root := writeTree(t, map[string]string{
		".github/workflows/ci.yml": `jobs:
  a:
    steps:
      - uses: actions/checkout@v4
      - uses: actions/checkout@` + hash + `
      - uses: actions/checkout@` + hash[:7] + ` # v4.4.0
      - uses: docker://alpine:3
`,
		".github/workflows/stress.yaml": `jobs:
  a:
    uses: octo/repo/.github/workflows/w.yml@main
`,
		".github/actions/go/action.yml": `runs:
  steps:
    - uses: actions/cache@v4
`,
	})
	code, stdout, stderr := runPincheck(root)
	if code != exitUnpinned {
		t.Fatalf("code %d; want %d", code, exitUnpinned)
	}
	got := slices.Collect(strings.Lines(stdout))
	want := []string{
		".github/actions/go/action.yml:3: the action \"actions/cache@v4\" is not named by a full commit hash; name it as owner/repo@<40 hexadecimal digits> # <tag>\n",
		".github/workflows/ci.yml:4: the action \"actions/checkout@v4\" is not named by a full commit hash; name it as owner/repo@<40 hexadecimal digits> # <tag>\n",
		".github/workflows/ci.yml:5: the action \"actions/checkout@" + hash + "\" has no comment with its tag; add # <tag> after it\n",
		".github/workflows/ci.yml:6: the action \"actions/checkout@" + hash[:7] + "\" is not named by a full commit hash; name it as owner/repo@<40 hexadecimal digits> # <tag>\n",
		".github/workflows/ci.yml:7: the image \"docker://alpine:3\" is not named by a digest; name it as image@sha256:<digest>\n",
		".github/workflows/stress.yaml:3: the action \"octo/repo/.github/workflows/w.yml@main\" is not named by a full commit hash; name it as owner/repo@<40 hexadecimal digits> # <tag>\n",
	}
	if !slices.Equal(got, want) {
		t.Errorf("problems:\n%s\nwant:\n%s", strings.Join(got, ""), strings.Join(want, ""))
	}
	if stderr != "pincheck: actions not pinned to a commit: 6\n" {
		t.Errorf("stderr %q", stderr)
	}
}

func TestNoGithubDirectory(t *testing.T) {
	code, stdout, stderr := runPincheck(t.TempDir())
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("code %d, stdout %q, stderr %q; want 0 and no output", code, stdout, stderr)
	}
}

func TestUsage(t *testing.T) {
	code, _, stderr := runPincheck("a", "b")
	if code != exitError || !strings.Contains(stderr, "usage") {
		t.Fatalf("code %d, stderr %q; want %d and the usage", code, stderr, exitError)
	}
}

func TestUnreadableFile(t *testing.T) {
	root := writeTree(t, map[string]string{".github/workflows/ci.yml": "jobs:\n"})
	if err := os.Chmod(filepath.Join(root, ".github/workflows/ci.yml"), 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(filepath.Join(root, ".github/workflows/ci.yml")); err == nil {
		_ = f.Close()
		t.Skip("the file can be read without permission, as by root")
	}
	code, _, stderr := runPincheck(root)
	if code != exitError || !strings.Contains(stderr, "ci.yml") {
		t.Fatalf("code %d, stderr %q; want %d and the name of the file", code, stderr, exitError)
	}
}
