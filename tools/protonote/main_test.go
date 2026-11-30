package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

func runProtonote(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

const baseEntry = `syntax = "proto3";

package internal.v1;

import "google/protobuf/timestamp.proto";

message Entry {
  google.protobuf.Timestamp leader_time = 1;
  repeated Effect effects = 2;
  message Inner {
    uint64 a = 1;
  }
}

message Effect {
  oneof kind {
    TablePut table_put = 1;
  }
}

message TablePut {
  bytes key = 1;
}
`

func base(t *testing.T) string {
	return writeTree(t, map[string]string{"proto/internal/v1/entry.proto": baseEntry})
}

func TestUnchanged(t *testing.T) {
	code, stdout, stderr := runProtonote(base(t), base(t))
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("code %d, stdout %q, stderr %q; want 0 and no output", code, stdout, stderr)
	}
}

func TestAddedFieldsWithNotes(t *testing.T) {
	after := strings.Replace(baseEntry, "  repeated Effect effects = 2;\n", `  repeated Effect effects = 2;
  // The host that wrote the entry.
  // Skip: the State Machine never reads it, so an old binary writes the
  // same state.
  string host = 3;
`, 1)
	after = strings.Replace(after, "    TablePut table_put = 1;\n", `    TablePut table_put = 1;
    // Skip: an old binary refuses an entry with a kind that it does not know.
    TableDrop table_drop = 2;
`, 1)
	after += `
// A message that the base does not have: its fields need no note.
message TableDrop {
  bytes prefix = 1;
}
`
	code, stdout, stderr := runProtonote(base(t), writeTree(t, map[string]string{"proto/internal/v1/entry.proto": after}))
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("code %d, stdout %q, stderr %q; want 0 and no output", code, stdout, stderr)
	}
}

func TestAddedFieldsWithoutNotes(t *testing.T) {
	after := strings.Replace(baseEntry, "  repeated Effect effects = 2;\n", `  repeated Effect effects = 2;
  // The host that wrote the entry.
  string host = 3;
  // Skip:
  string empty = 4;
`, 1)
	after = strings.Replace(after, "    uint64 a = 1;\n", "    uint64 a = 1;\n    uint64 b = 2;\n", 1)
	after = strings.Replace(after, "  bytes key = 1;\n", "  bytes value = 2;\n", 1)
	code, stdout, stderr := runProtonote(base(t), writeTree(t, map[string]string{"proto/internal/v1/entry.proto": after}))
	if code != exitMissing {
		t.Fatalf("code %d, stderr %q; want %d", code, stderr, exitMissing)
	}
	want := []string{
		"proto/internal/v1/entry.proto:11: the field host = 3 is new in the message internal.v1.Entry",
		"proto/internal/v1/entry.proto:13: the field empty = 4 is new in the message internal.v1.Entry",
		"proto/internal/v1/entry.proto:16: the field b = 2 is new in the message internal.v1.Entry.Inner",
		"proto/internal/v1/entry.proto:27: the field value = 2 is new in the message internal.v1.TablePut",
	}
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("stdout:\n%s\nwant %d lines", stdout, len(want))
	}
	for i, w := range want {
		if !strings.HasPrefix(lines[i], w+", and its comment has no line that starts with \"Skip:\"") {
			t.Errorf("line %d: %q; want the prefix %q", i, lines[i], w)
		}
	}
	if stderr != "protonote: added fields without a note: 4\n" {
		t.Errorf("stderr %q", stderr)
	}
}

func TestBaseWithoutInternalEncoding(t *testing.T) {
	code, stdout, stderr := runProtonote(t.TempDir(), base(t))
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("code %d, stdout %q, stderr %q; want 0 and no output", code, stdout, stderr)
	}
}

func TestDoesNotCompile(t *testing.T) {
	broken := writeTree(t, map[string]string{"proto/internal/v1/entry.proto": "syntax = \"proto3\";\nmessage {\n"})
	code, _, stderr := runProtonote(base(t), broken)
	if code != exitError || !strings.Contains(stderr, "entry.proto") {
		t.Fatalf("code %d, stderr %q; want %d and the name of the file", code, stderr, exitError)
	}
}

func TestUsage(t *testing.T) {
	code, _, stderr := runProtonote()
	if code != exitError || !strings.Contains(stderr, "usage") {
		t.Fatalf("code %d, stderr %q; want %d and the usage", code, stderr, exitError)
	}
}
