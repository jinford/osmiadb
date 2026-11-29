package main

import (
	"maps"
	"slices"
	"testing"
)

func TestAnchors(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want []string
	}{
		{"full-width colon", "### Milestone 0：準備", []string{"milestone-0準備"}},
		{"katakana middle dot", "## バックアップ・復旧・スナップショット統一", []string{"バックアップ復旧スナップショット統一"}},
		{"corner brackets", "## レイヤ分離と「決定論的ステートマシン」境界", []string{"レイヤ分離と決定論的ステートマシン境界"}},
		{"full-width parentheses, ideographic comma, and code spans", "### 整数と浮動小数点（`INT64`、`UINT64`、`FLOAT64`）", []string{"整数と浮動小数点int64uint64float64"}},
		{"code span after a space", "### Milestone 15：Stream と `EMIT`", []string{"milestone-15stream-と-emit"}},
		{"periods in a code span", "## バックグラウンドの `INSERT ... SELECT`", []string{"バックグラウンドの-insert--select"}},
		{"underscore", "### `system.token_issuers`", []string{"systemtoken_issuers"}},
		{"parentheses in a code span", "### 配列（`Array(T)`）", []string{"配列arrayt"}},
		{"emphasis, links, and strikethrough", "## **Bold** *em* [link](a.md) ~~del~~", []string{"bold-em-link-del"}},
		{"image", "## ![logo](logo.png) Title", []string{"-title"}},
		{"raw HTML", "## <code>raw</code> HTML", []string{"raw-html"}},
		{"entity and escapes", `## A &amp; B \_c\_`, []string{"a--b-_c_"}},
		{"full-width letters and ideographic space", "## ＡＢＣ　１２３", []string{"ａｂｃ１２３"}},
		{"emoji", "## Rocket 🚀 launch", []string{"rocket--launch"}},
		{"hyphen and period", "## Version 1.2-beta", []string{"version-12-beta"}},
		{"setext heading", "Setext Title\n============", []string{"setext-title"}},
		{"heading in a block quote", "> ## Quoted", []string{"quoted"}},
		{"duplicates", "## Same\n\n## Same\n\n## Same", []string{"same", "same-1", "same-2"}},
		{"duplicate of a suffixed anchor", "## A\n\n## A-1\n\n## A", []string{"a", "a-1", "a-2"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := parseDoc([]byte(c.md + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			got := slices.Sorted(maps.Keys(d.anchors))
			want := slices.Sorted(slices.Values(c.want))
			if !slices.Equal(got, want) {
				t.Errorf("anchors of %q = %q, want %q", c.md, got, want)
			}
		})
	}
}
