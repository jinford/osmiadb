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
	"| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n" +
	"| 1 | `server` | |\n| 2 | `loglayer`、`config` | |\n| 3 | `statemachine` | |\n| 4 | `vfs` | |\n| テスト | `testworkers` | |\n\n" +
	"## 次の節\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| 1 | `other` | |\n"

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
		"no table":                "### ディレクトリ構成\n\ntext\n",
		"a bad layer":             "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| top | `server` | |\n",
		"a layer 0":               "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| 0 | `server` | |\n",
		"no package":              "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| 1 | server | |\n",
		"two rows":                "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| 1 | `server` | |\n| 2 | `server` | |\n",
		"two cells":               "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| 1 | `server` |\n",
		"four cells":              "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| 1 | `server` | | x |\n",
		"a responsibility of テスト": "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| テスト | `testworkers` | Journal |\n",
		"the header without 責務":   "### ディレクトリ構成\n\n| 層 | パッケージ |\n| --- | --- |\n| 1 | `server` |\n",
		"other sections":          "### 別の節\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n| 1 | `server` | |\n",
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
	if layers["logentry"].Responsibility != "" {
		t.Errorf("the table gives logentry the responsibility %s; it belongs to none", layers["logentry"].Responsibility)
	}
	// The packages of the Query Processor are in this order, each above the
	// next.
	order := []string{"queryprocessor", "queryprocessor/sql", "queryprocessor/access", "queryprocessor/txn", "queryprocessor/catalog", "queryprocessor/account", "queryprocessor/types"}
	for i := 1; i < len(order); i++ {
		if above, below := layers[order[i-1]], layers[order[i]]; above.Rank == 0 || above.Rank >= below.Rank {
			t.Errorf("the table puts %s in the layer %d and %s in the layer %d; want %s above %s", order[i-1], above.Rank, order[i], below.Rank, order[i-1], order[i])
		}
	}
	// The Journal and Storage do not import each other, in either direction,
	// and both use logentry.
	pkgs := []Package{
		{ImportPath: prefix + "loglayer", Imports: []string{prefix + "statemachine", prefix + "logentry"}},
		{ImportPath: prefix + "loglayer/wal", Imports: []string{prefix + "storage/kv"}},
		{ImportPath: prefix + "statemachine", Imports: []string{prefix + "loglayer", prefix + "logentry"}},
		{ImportPath: prefix + "storage/kv", Imports: []string{prefix + "loglayer/wal"}},
	}
	want := []string{
		"internal/loglayer of the Journal imports internal/statemachine of the Storage; a package does not use a package of another responsibility",
		"internal/loglayer/wal of the Journal imports internal/storage/kv of the Storage; a package does not use a package of another responsibility",
		"internal/statemachine in layer 10 imports internal/loglayer in layer 9; a package uses only the layers with a larger number",
		"internal/statemachine of the Storage imports internal/loglayer of the Journal; a package does not use a package of another responsibility",
		"internal/storage/kv in layer 11 imports internal/loglayer/wal in layer 9; a package uses only the layers with a larger number",
		"internal/storage/kv of the Storage imports internal/loglayer/wal of the Journal; a package does not use a package of another responsibility",
	}
	if got := check(layers, pkgs); !slices.Equal(got, want) {
		t.Errorf("check =\n%q\nwant\n%q", got, want)
	}
}

func TestCheckReportsAnImportBetweenTwoResponsibilities(t *testing.T) {
	src := "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n" +
		"| 1 | `node` | |\n| 2 | `journal` | Journal |\n| 3 | `apply`、`apply2` | Storage |\n| 4 | `kv` | Storage |\n| 5 | `entry` | |\n"
	layers, err := parseLayers([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	pkgs := []Package{
		{ImportPath: prefix + "node", Imports: []string{prefix + "journal", prefix + "apply", prefix + "kv"}},
		{ImportPath: prefix + "journal", Imports: []string{prefix + "apply", prefix + "entry"}},
		{ImportPath: prefix + "apply", Imports: []string{prefix + "kv", prefix + "entry"}},
		{ImportPath: prefix + "kv", Imports: []string{prefix + "entry"}},
	}
	want := []string{
		"internal/journal of the Journal imports internal/apply of the Storage; a package does not use a package of another responsibility",
	}
	if got := check(layers, pkgs); !slices.Equal(got, want) {
		t.Errorf("check =\n%q\nwant\n%q", got, want)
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

// A row of a package under another package of the table ranks that package
// and the packages under it. The other packages under the outer package stay
// in its layer.
func TestCheckRanksTheRowsOfThePackagesUnderAPackage(t *testing.T) {
	src := "### ディレクトリ構成\n\n| 層 | パッケージ | 責務 |\n| --- | --- | --- |\n" +
		"| 1 | `qp` | QP |\n| 2 | `qp/sql` | QP |\n| 3 | `qp/txn` | QP |\n| 4 | `entry` | |\n"
	layers, err := parseLayers([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	pkgs := []Package{
		{ImportPath: prefix + "qp", Imports: []string{prefix + "qp/sql/exec", prefix + "qp/txn", prefix + "qp/other"}},
		{ImportPath: prefix + "qp/other", Imports: []string{prefix + "qp", prefix + "qp/txn"}},
		{ImportPath: prefix + "qp/sql/exec", Imports: []string{prefix + "qp/sql/syntax", prefix + "qp/txn", prefix + "entry"}},
		{ImportPath: prefix + "qp/sql/syntax", Imports: []string{prefix + "qp/sql/exec"}},
		{ImportPath: prefix + "qp/txn", Imports: []string{prefix + "qp/sql/syntax", prefix + "qp/other", prefix + "entry"}},
	}
	want := []string{
		"internal/qp/txn in layer 3 imports internal/qp/sql/syntax in layer 2; a package uses only the layers with a larger number",
		"internal/qp/txn in layer 3 imports internal/qp/other in layer 1; a package uses only the layers with a larger number",
	}
	if got := check(layers, pkgs); !slices.Equal(got, want) {
		t.Errorf("check =\n%q\nwant\n%q", got, want)
	}
}
