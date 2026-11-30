package main

import (
	"os"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/leakcheck"
)

func TestMain(m *testing.M) { os.Exit(leakcheck.Run(m)) }

const doc = "# 内部アーキテクチャ\n\n### ディレクトリ構成\n\n" +
	"* `internal/` の依存方向は、次の表のとおりとする。\n\n" +
	"| 層 | パッケージ |\n| --- | --- |\n" +
	"| 1 | `server` |\n| 2 | `loglayer`、`config` |\n| 3 | `statemachine` |\n| 4 | `vfs` |\n| テスト | `testworkers` |\n\n" +
	"## 次の節\n\n| 層 | パッケージ |\n| --- | --- |\n| 1 | `other` |\n"

func TestParseLayersReadsTheTableOfTheSection(t *testing.T) {
	layers, err := parseLayers([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Layer{
		"server": {Rank: 1}, "loglayer": {Rank: 2}, "config": {Rank: 2},
		"statemachine": {Rank: 3}, "vfs": {Rank: 4}, "testworkers": {Test: true},
	}
	if len(layers) != len(want) {
		t.Fatalf("parseLayers = %v, want %v", layers, want)
	}
	for name, l := range want {
		if layers[name] != l {
			t.Errorf("the layer of %s is %+v, want %+v", name, layers[name], l)
		}
	}
}

func TestParseLayersRefusesABrokenTable(t *testing.T) {
	cases := map[string]string{
		"no table":       "### ディレクトリ構成\n\ntext\n",
		"a bad layer":    "### ディレクトリ構成\n\n| 層 | パッケージ |\n| --- | --- |\n| top | `server` |\n",
		"a layer 0":      "### ディレクトリ構成\n\n| 層 | パッケージ |\n| --- | --- |\n| 0 | `server` |\n",
		"no package":     "### ディレクトリ構成\n\n| 層 | パッケージ |\n| --- | --- |\n| 1 | server |\n",
		"two rows":       "### ディレクトリ構成\n\n| 層 | パッケージ |\n| --- | --- |\n| 1 | `server` |\n| 2 | `server` |\n",
		"three cells":    "### ディレクトリ構成\n\n| 層 | パッケージ |\n| --- | --- |\n| 1 | `server` | x |\n",
		"other sections": "### 別の節\n\n| 層 | パッケージ |\n| --- | --- |\n| 1 | `server` |\n",
	}
	for name, src := range cases {
		if layers, err := parseLayers([]byte(src)); err == nil {
			t.Errorf("%s: parseLayers = %v, want an error", name, layers)
		}
	}
}

func TestTheDesignDocumentHasTheTable(t *testing.T) {
	src, err := os.ReadFile("../../docs/design/architecture.ja.md")
	if err != nil {
		t.Fatal(err)
	}
	layers, err := parseLayers(src)
	if err != nil {
		t.Fatal(err)
	}
	if layers["statemachine"].Rank <= layers["loglayer"].Rank {
		t.Errorf("the table puts statemachine in layer %d, and loglayer in layer %d; statemachine must be lower", layers["statemachine"].Rank, layers["loglayer"].Rank)
	}
}

func TestCheckReportsTheDependenciesAgainstTheLayers(t *testing.T) {
	layers, err := parseLayers([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	pkgs := []Package{
		{ImportPath: prefix + "server", Imports: []string{prefix + "loglayer/wal", prefix + "vfs", "fmt"}},
		{ImportPath: prefix + "loglayer", Imports: []string{prefix + "loglayer/wal", prefix + "statemachine"}},
		{ImportPath: prefix + "loglayer/wal", Imports: []string{prefix + "config", prefix + "server"}},
		{ImportPath: prefix + "statemachine", Imports: []string{prefix + "testworkers", prefix + "unknown"}},
		{ImportPath: prefix + "testworkers", Imports: []string{prefix + "server"}},
		{ImportPath: prefix + "unknown/sub", Imports: []string{prefix + "vfs"}},
		{ImportPath: module + "/cmd/osmia", Imports: []string{prefix + "testworkers"}},
	}
	want := []string{
		"internal/loglayer/wal in layer 2 imports internal/config in layer 2; a package uses only the layers with a larger number",
		"internal/loglayer/wal in layer 2 imports internal/server in layer 1; a package uses only the layers with a larger number",
		"internal/statemachine imports internal/testworkers, which only test files use",
		"internal/unknown/sub has no layer: add internal/unknown to the table of layers",
	}
	if got := check(layers, pkgs); !slices.Equal(got, want) {
		t.Errorf("check =\n%q\nwant\n%q", got, want)
	}
}
