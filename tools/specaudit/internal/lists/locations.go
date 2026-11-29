package lists

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jinford/osmiadb/tools/specaudit/internal/mdoc"
)

// location tells how to extract the items at one place that the table of
// lists links to.
type location struct {
	// link is the place, as the table of lists writes it: a path relative to
	// the directory of the documents, and an anchor if the link has one.
	link string
	// kinds are the kinds of items that run finds. Each kind must have at
	// least one item.
	kinds []string
	run   func(x *extraction)
	// def is the path of the definition file that holds the items, when the
	// list has moved to one. The place then holds the table that defgen
	// generates from the file, and run reads the items of the file.
	def string
}

// The flags of the CLI are written in several places. A flag at one of them
// that has no command is a flag of the CLI only when it is not a flag of the
// server, or when the CLI also takes it. The definition file of the server
// flags and the table of the CLI flags hold those flags.
const (
	serverFlagsLink = "design/operations.ja.md#起動と設定"
	serverFlagsDef  = "defs/serverflags.txtpb"
	cliLink         = "design/cli.ja.md"
)

// locations holds the place and the shape of every list. The shape differs
// from list to list: a table, a paragraph of code spans, a list item, or a
// code block.
var locations = []location{
	{"design/api.ja.md#エラー", []string{"reason", "grpc_code", "metadata", "metadata_value"}, errorList, ""},
	{"design/errors-and-logs.ja.md#event-の一覧", []string{"event"}, eventList, ""},
	{"design/operations.ja.md#監視指標", []string{"metric"}, metricList, ""},
	{"design/operations.ja.md#エンドポイントと認証", []string{"endpoint"}, firstColumn("endpoint", "エンドポイント"), ""},
	{"design/system-views.ja.md", []string{"view", "column"}, viewList, ""},
	{"design/sql.ja.md#文の一覧", []string{"statement"}, statementList, ""},
	{"design/sql.ja.md#予約語", []string{"reserved_word"}, reservedWordList, ""},
	{"design/types.ja.md", []string{"type"}, typeList, ""},
	{"design/expressions.ja.md", []string{"operator", "conditional", "function"}, expressionList, ""},
	{"design/streams.ja.md#create-stream", []string{"stream_setting"}, settingTable("stream_setting"), ""},
	{"design/consumers.ja.md#create-consumer", []string{"consumer_setting"}, settingTable("consumer_setting"), ""},
	{"design/security.ja.md#外部の認証基盤が発行する-jwt", []string{"token_issuer_setting"}, tokenIssuerSettings, ""},
	{"design/limits.ja.md", []string{"limit", "setting_range", "type_limit", "name_rule"}, limitList, ""},
	{"design/security.ja.md#権限", []string{"privilege"}, privilegeList, ""},
	{"design/security.ja.md#組み込みのロール", []string{"builtin_role"}, firstColumn("builtin_role", "ロール"), ""},
	{serverFlagsLink, []string{"server_flag"}, serverFlagList, serverFlagsDef},
	{"design/errors-and-logs.ja.md#終了コード", []string{"server_exit_code"}, defNames("server_exit_code"), "defs/serverexitcodes.txtpb"},
	{cliLink, []string{"cli_command", "cli_flag", "cli_exit_code"}, cliList, ""},
	{"design/migrations.ja.md", []string{"cli_flag", "cli_json_field"}, migrationCLIList, ""},
	{"design/operations.ja.md#バックアップと復元", []string{"cli_flag"}, cliFlags, ""},
	{"design/consumers.ja.md#再投入", []string{"cli_flag"}, cliFlags, ""},
	{"design/consumers.ja.md#削除", []string{"cli_flag"}, cliFlags, ""},
	{"design/api.ja.md#grpc-サービス定義", []string{"service", "rpc", "message", "field", "enum", "enum_value"}, protoList, ""},
	{"design/architecture.ja.md#不変条件", []string{"invariant"}, firstColumn("invariant", "番号"), ""},
}

func (l location) extract(docs *docSet, link string) ([]Item, error) {
	doc, blocks, err := docs.place(link)
	if err != nil {
		return nil, err
	}
	x := &extraction{docs: docs, doc: doc, blocks: blocks}
	if l.def != "" {
		if x.defs, err = readDef(docs.root, l.def); err != nil {
			return nil, err
		}
		x.def = l.def
	}
	l.run(x)
	if x.err != nil {
		return nil, x.err
	}
	for _, kind := range l.kinds {
		if !slices.ContainsFunc(x.items, func(it Item) bool { return it.Kind == kind }) {
			return nil, fmt.Errorf("found no item of kind %q", kind)
		}
	}
	for _, it := range x.items {
		if !slices.Contains(l.kinds, it.Kind) {
			return nil, fmt.Errorf("found item %q of kind %q, which the extractor does not declare", it.Name, it.Kind)
		}
	}
	return x.items, nil
}

// extraction holds the blocks of one place and the items found there.
type extraction struct {
	docs   *docSet
	doc    *mdoc.Doc
	blocks []mdoc.Block
	items  []Item
	err    error
	// def and defs are the path and the items of the definition file of the
	// list, when the list has moved to one.
	def  string
	defs []defItem
}

func (x *extraction) add(line int, kind, name string, attrs ...Attr) {
	if name == "" {
		x.fail(fmt.Errorf("%s:%d: found an item of kind %q with an empty name", x.doc.Path, line, kind))
		return
	}
	var kept []Attr
	for _, a := range attrs {
		if a.Value != "" {
			kept = append(kept, a)
		}
	}
	x.items = append(x.items, Item{Kind: kind, Name: name, Attrs: kept, File: x.doc.Path, Line: line})
}

// addDef adds an item of the definition file of the list.
func (x *extraction) addDef(it defItem, kind string, attrs ...Attr) {
	kept := slices.DeleteFunc(slices.Clone(attrs), func(a Attr) bool { return a.Value == "" })
	x.items = append(x.items, Item{Kind: kind, Name: it.name(), Attrs: kept, File: x.def, Line: it.line})
}

// defNames returns an extractor that adds the name of each item of the
// definition file of the list.
func defNames(kind string) func(x *extraction) {
	return func(x *extraction) {
		for _, it := range x.defs {
			x.addDef(it, kind)
		}
	}
}

func (x *extraction) fail(err error) {
	if x.err == nil {
		x.err = err
	}
}

// under returns the extraction restricted to the section under the heading
// with the anchor.
func (x *extraction) under(anchor string) *extraction {
	sub := &extraction{docs: x.docs, doc: x.doc}
	for i, b := range x.blocks {
		if b.Kind != mdoc.Heading || b.Anchor != anchor {
			continue
		}
		end := len(x.blocks)
		for j := i + 1; j < len(x.blocks); j++ {
			if x.blocks[j].Kind == mdoc.Heading && x.blocks[j].Level <= b.Level {
				end = j
				break
			}
		}
		sub.blocks = x.blocks[i:end]
		return sub
	}
	x.fail(fmt.Errorf("%s has no heading with the anchor %q", x.doc.Path, anchor))
	return sub
}

// collect adds the items of a restricted extraction to x.
func (x *extraction) collect(sub *extraction) {
	x.items = append(x.items, sub.items...)
	if sub.err != nil {
		x.fail(sub.err)
	}
}

// tables returns the tables whose header starts with the given cells.
func (x *extraction) tables(header ...string) []mdoc.Block {
	var out []mdoc.Block
	for _, b := range x.blocks {
		if b.Kind != mdoc.Table || len(b.Header) < len(header) {
			continue
		}
		match := true
		for i, h := range header {
			if b.Header[i].Plain() != h {
				match = false
				break
			}
		}
		if match {
			out = append(out, b)
		}
	}
	return out
}

// cell returns the cell at column i of a row, or an empty text.
func cell(r mdoc.Row, i int) mdoc.Text {
	if i < len(r.Cells) {
		return r.Cells[i]
	}
	return nil
}

func join(values []string) string { return strings.Join(values, ",") }

// sameAsAbove is what a cell says when it has the same content as the cell
// above it.
const sameAsAbove = "同上"

// none is what a cell says when it has no content.
const none = "—"

// firstColumn returns an extractor that adds the first cell of each row of
// the tables whose first header cell is header.
func firstColumn(kind, header string) func(x *extraction) {
	return func(x *extraction) {
		for _, t := range x.tables(header) {
			for _, r := range t.Rows {
				x.add(r.Line, kind, cell(r, 0).Bare())
			}
		}
	}
}

func errorList(x *extraction) {
	for _, t := range x.tables("`reason`", "gRPC コード") {
		for _, r := range t.Rows {
			reason, code := cell(r, 0).Bare(), cell(r, 1).Bare()
			if reason == none {
				x.add(r.Line, "grpc_code", code)
				continue
			}
			x.add(r.Line, "reason", reason, Attr{"code", code})
		}
	}
	keys := map[string]bool{}
	for _, t := range x.tables("項目", "内容", "付く `reason`") {
		var reasons []string
		for _, r := range t.Rows {
			key := cell(r, 0).Bare()
			keys[key] = true
			// The cell names the reasons in code spans, or says in words
			// which errors get the item.
			if c := cell(r, 2); c.Bare() != sameAsAbove {
				reasons = []string{c.Bare()}
				if onlyCodeSpans(c) {
					reasons = c.CodeSpans()
				}
			}
			x.add(r.Line, "metadata", key, Attr{"reasons", join(reasons)})
			for _, v := range oneOf(cell(r, 1)) {
				x.add(r.Line, "metadata_value", key+"="+v)
			}
		}
	}
	// A list item can give the values of a metadata item, in the form
	// "`key` の値は、`a`、`b` のどれかである".
	for _, b := range x.blocks {
		spans := b.Text.CodeSpans()
		if b.Kind != mdoc.ListItem || len(spans) < 2 || !keys[spans[0]] || !strings.Contains(b.Text.Bare(), "の値は") {
			continue
		}
		for _, v := range oneOf(b.Text) {
			if v != spans[0] {
				x.add(b.Line, "metadata_value", spans[0]+"="+v)
			}
		}
	}
}

// oneOf returns the code spans of the sentence that lists the allowed values
// with "のどれか".
func oneOf(t mdoc.Text) []string {
	var out []string
	var sentence []string
	for _, in := range t {
		if in.Code {
			sentence = append(sentence, in.Text)
			continue
		}
		for i, part := range strings.Split(in.Text, "。") {
			if i > 0 {
				sentence = nil
			}
			if strings.Contains(part, "のどれか") {
				out = append(out, sentence...)
				sentence = nil
			}
		}
	}
	return out
}

func eventList(x *extraction) {
	for _, t := range x.tables("`event`", "レベル") {
		var fields []string
		for _, r := range t.Rows {
			c := cell(r, 3)
			switch {
			case c.Bare() == sameAsAbove:
			case c.Bare() == none:
				fields = nil
			case len(c.Links()) > 0 && len(c.CodeSpans()) == 0:
				fields = x.linkedFields(r, c.Links()[0])
			default:
				fields = c.CodeSpans()
			}
			x.add(r.Line, "event", cell(r, 0).Bare(), Attr{"level", cell(r, 1).Bare()}, Attr{"fields", join(fields)})
		}
	}
}

// linkedFields reads the fields of an event from the table of fields in the
// section that the cell links to.
func (x *extraction) linkedFields(r mdoc.Row, dest string) []string {
	file, anchor, ok := mdoc.ResolveLink(x.doc.Path, dest)
	if !ok || file != x.doc.Path {
		x.fail(fmt.Errorf("%s:%d: the fields cell links to %q, which is not a section of the same document", x.doc.Path, r.Line, dest))
		return nil
	}
	blocks, ok := x.doc.Section(anchor)
	if !ok {
		x.fail(fmt.Errorf("%s:%d: the fields cell links to the anchor %q, which no heading has", x.doc.Path, r.Line, anchor))
		return nil
	}
	sub := &extraction{doc: x.doc, blocks: blocks}
	var fields []string
	for _, t := range sub.tables("フィールド") {
		for _, fr := range t.Rows {
			fields = append(fields, cell(fr, 0).Bare())
		}
	}
	if len(fields) == 0 {
		x.fail(fmt.Errorf("%s:%d: the section %q that the fields cell links to has no table of fields", x.doc.Path, r.Line, anchor))
	}
	return fields
}

func metricList(x *extraction) {
	for _, t := range x.tables("指標", "種類", "ラベル") {
		var labels []string
		for _, r := range t.Rows {
			c := cell(r, 2)
			switch {
			case strings.HasPrefix(c.Bare(), sameAsAbove):
				labels = append(slices.Clone(labels), c.CodeSpans()...)
			case c.Bare() == none:
				labels = nil
			default:
				labels = c.CodeSpans()
			}
			x.add(r.Line, "metric", cell(r, 0).Bare(), Attr{"type", cell(r, 1).Bare()}, Attr{"labels", join(labels)})
		}
	}
}

// viewList adds each system view, from a heading whose first code span names
// the view, and each column, from the table of columns under that heading.
func viewList(x *extraction) {
	view, level := "", 0
	for _, b := range x.blocks {
		switch b.Kind {
		case mdoc.Heading:
			spans := b.Text.CodeSpans()
			if len(spans) > 0 && strings.HasPrefix(spans[0], "system.") {
				view, level = spans[0], b.Level
				x.add(b.Line, "view", view)
			} else if b.Level <= level {
				view, level = "", 0
			}
		case mdoc.Table:
			if len(b.Header) == 0 || b.Header[0].Plain() != "列" {
				continue
			}
			if view == "" {
				x.fail(fmt.Errorf("%s:%d: a table of columns is not under the heading of a view", x.doc.Path, b.Line))
				continue
			}
			for _, r := range b.Rows {
				x.add(r.Line, "column", view+"."+cell(r, 0).Bare(), Attr{"type", cell(r, 1).Bare()})
			}
		case mdoc.Paragraph, mdoc.ListItem, mdoc.Code:
		}
	}
}

var optionalPart = regexp.MustCompile(`\s*\[[^\]]*\]`)

// statementList adds the statements of the second column. A code span in
// parentheses describes a form of the statement before it, so it is not a
// statement. "CREATE / DROP SCHEMA" names two statements.
func statementList(x *extraction) {
	for _, t := range x.tables("区分", "主な文") {
		for _, r := range t.Rows {
			outside, _ := splitParens(cell(r, 1))
			for _, span := range outside.CodeSpans() {
				for _, name := range expandVerbs(optionalPart.ReplaceAllString(span, "")) {
					x.add(r.Line, "statement", name, Attr{"category", cell(r, 0).Bare()})
				}
			}
		}
	}
}

// expandVerbs turns "CREATE / ALTER / DROP TABLE" into the three statements.
func expandVerbs(s string) []string {
	parts := strings.Split(s, " / ")
	if len(parts) == 1 {
		return []string{strings.TrimSpace(s)}
	}
	verb, object, _ := strings.Cut(strings.TrimSpace(parts[len(parts)-1]), " ")
	var out []string
	for _, p := range parts[:len(parts)-1] {
		out = append(out, strings.TrimSpace(p)+" "+object)
	}
	return append(out, verb+" "+object)
}

// reservedWordList adds the code spans of a paragraph that holds only code
// spans and the separators between them.
func reservedWordList(x *extraction) {
	for _, b := range x.blocks {
		if b.Kind != mdoc.Paragraph || !onlyCodeSpans(b.Text) {
			continue
		}
		for _, w := range b.Text.CodeSpans() {
			x.add(b.Line, "reserved_word", w)
		}
	}
}

func onlyCodeSpans(t mdoc.Text) bool {
	found := false
	for _, in := range t {
		if in.Code {
			found = true
		} else if strings.Trim(in.Text, "、 ") != "" {
			return false
		}
	}
	return found
}

func typeList(x *extraction) {
	for _, t := range x.tables("型", "内容・値域") {
		for _, r := range t.Rows {
			spans := cell(r, 0).CodeSpans()
			if len(spans) == 0 {
				x.fail(fmt.Errorf("%s:%d: the row names no type in a code span", x.doc.Path, r.Line))
				continue
			}
			x.add(r.Line, "type", spans[0])
		}
	}
}

var (
	functionSpan  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\(.*\)$`)
	functionIntro = regexp.MustCompile(`^\s*は、`)
)

// expressionList adds the operators from the table of precedence, the
// conditional expressions, and the functions. A function is a row of a table
// of functions, or a list item that starts with the call and says what it
// returns.
func expressionList(x *extraction) {
	for _, t := range x.tables("演算子", "結合の向き") {
		for _, r := range t.Rows {
			for _, seg := range segments(cell(r, 0)) {
				op, alias := splitParens(seg)
				x.add(r.Line, "operator", op.Bare(), Attr{"alias", alias.Bare()}, Attr{"associativity", cell(r, 1).Bare()})
			}
		}
	}
	cond := x.under("条件式")
	for _, t := range cond.tables("式", "規則") {
		for _, r := range t.Rows {
			cond.add(r.Line, "conditional", cell(r, 0).Bare())
		}
	}
	x.collect(cond)
	for _, t := range x.tables("関数") {
		for _, r := range t.Rows {
			for _, seg := range segments(cell(r, 0)) {
				spans := seg.CodeSpans()
				if len(spans) == 0 {
					x.fail(fmt.Errorf("%s:%d: the row names no function in a code span", x.doc.Path, r.Line))
					continue
				}
				x.addFunction(r.Line, spans[0])
			}
		}
	}
	for _, b := range x.blocks {
		if b.Kind != mdoc.ListItem || len(b.Text) < 2 || !b.Text[0].Code || b.Text[1].Code {
			continue
		}
		if functionSpan.MatchString(b.Text[0].Text) && functionIntro.MatchString(b.Text[1].Text) {
			x.addFunction(b.Line, b.Text[0].Text)
		}
	}
}

func (x *extraction) addFunction(line int, signature string) {
	name, _, ok := strings.Cut(signature, "(")
	if !ok {
		x.fail(fmt.Errorf("%s:%d: %q is not a function call", x.doc.Path, line, signature))
		return
	}
	x.add(line, "function", name, Attr{"signature", signature})
}

func settingTable(kind string) func(x *extraction) {
	return func(x *extraction) {
		for _, t := range x.tables("項目", "既定値") {
			for _, r := range t.Rows {
				x.add(r.Line, kind, cell(r, 0).Bare(), Attr{"default", cell(r, 1).Bare()})
			}
		}
	}
}

var settingLine = regexp.MustCompile(`^\s*([a-z_][a-z0-9_]*)\s*=`)

// tokenIssuerSettings adds the settings that the SQL example of the section
// sets, one per line in the form "name = value".
func tokenIssuerSettings(x *extraction) {
	for _, b := range x.blocks {
		if b.Kind != mdoc.Code || b.Info != "sql" {
			continue
		}
		for i, line := range strings.Split(b.Code, "\n") {
			if m := settingLine.FindStringSubmatch(line); m != nil {
				x.add(b.Line+1+i, "token_issuer_setting", m[1])
			}
		}
	}
}

func limitList(x *extraction) {
	for _, t := range x.tables("対象", "上限") {
		for _, r := range t.Rows {
			x.add(r.Line, "limit", cell(r, 0).Bare(), Attr{"value", cell(r, 1).Bare()})
		}
	}
	for _, t := range x.tables("対象", "範囲") {
		for _, r := range t.Rows {
			for _, seg := range segments(cell(r, 0)) {
				x.add(r.Line, "setting_range", seg.Bare(), Attr{"range", cell(r, 1).Bare()})
			}
		}
	}
	types := x.under("型の上限")
	for _, b := range types.blocks {
		if b.Kind == mdoc.ListItem {
			types.add(b.Line, "type_limit", b.Text.Plain())
		}
	}
	x.collect(types)
	for _, t := range x.tables("対象", "使える文字", "長さ") {
		for _, r := range t.Rows {
			for _, seg := range segments(cell(r, 0)) {
				x.add(r.Line, "name_rule", seg.Bare(), Attr{"characters", cell(r, 1).Bare()}, Attr{"length", cell(r, 2).Bare()})
			}
		}
	}
}

func privilegeList(x *extraction) {
	for _, t := range x.tables("対象", "権限") {
		for _, r := range t.Rows {
			for _, seg := range segments(cell(r, 1)) {
				name, _ := splitParens(seg)
				x.add(r.Line, "privilege", name.Bare(), Attr{"object", cell(r, 0).Bare()})
			}
		}
	}
	for _, t := range x.tables("テナントに対する権限") {
		for _, r := range t.Rows {
			x.add(r.Line, "privilege", cell(r, 0).Bare(), Attr{"object", t.Header[0].Bare()})
		}
	}
}

func serverFlagList(x *extraction) {
	for _, it := range x.defs {
		x.addDef(it, "server_flag", Attr{"default", it.fields["default_value"]})
	}
}

type tableFlag struct {
	name string
	line int
	row  mdoc.Row
	// section is the heading above the table. The flags of the table apply
	// to the commands that the heading names.
	section string
}

func (f tableFlag) cell(i int) string { return cell(f.row, i).Bare() }

// flagTable returns the flags of the tables whose first column is a flag.
func flagTable(blocks []mdoc.Block) []tableFlag {
	var out []tableFlag
	for _, b := range blocks {
		if b.Kind != mdoc.Table || len(b.Header) == 0 || b.Header[0].Plain() != "フラグ" {
			continue
		}
		section := ""
		if len(b.Section) > 0 {
			section = b.Section[len(b.Section)-1]
		}
		for _, r := range b.Rows {
			for _, seg := range segments(cell(r, 0)) {
				out = append(out, tableFlag{name: seg.Bare(), line: r.Line, row: r, section: section})
			}
		}
	}
	return out
}

var placeholder = regexp.MustCompile(`\s*(<[^>]*>|\.\.\.)`)

func cliList(x *extraction) {
	for _, t := range x.tables("コマンド") {
		for _, r := range t.Rows {
			usage := cell(r, 0).Bare()
			x.add(r.Line, "cli_command", strings.TrimSpace(placeholder.ReplaceAllString(usage, "")), Attr{"usage", usage})
		}
	}
	for _, f := range flagTable(x.blocks) {
		x.add(f.line, "cli_flag", f.name, Attr{"env", f.cell(1)}, Attr{"default", f.cell(2)}, Attr{"applies_to", f.section})
	}
	for _, t := range x.tables("終了コード") {
		for _, r := range t.Rows {
			x.add(r.Line, "cli_exit_code", cell(r, 0).Bare())
		}
	}
	cliFlags(x)
}

// migrationCLIList adds the flags of the migration commands, and the fields
// of their JSON output. A table of fields follows a paragraph that names the
// JSON output, and belongs to the command that its heading names.
func migrationCLIList(x *extraction) {
	cliFlags(x)
	for i, b := range x.blocks {
		if b.Kind != mdoc.Table || len(b.Header) == 0 || b.Header[0].Plain() != "項目" || i == 0 {
			continue
		}
		prev := x.blocks[i-1]
		if prev.Kind != mdoc.Paragraph || !slices.Contains(prev.Text.CodeSpans(), "--format json") {
			continue
		}
		command := x.commandOfSection(b)
		for _, r := range b.Rows {
			x.add(r.Line, "cli_json_field", cell(r, 0).Bare(), Attr{"command", command})
		}
	}
}

// commandOfSection returns the command that the nearest heading above the
// block names in a code span.
func (x *extraction) commandOfSection(b mdoc.Block) string {
	for i := len(b.Section) - 1; i >= 0; i-- {
		for _, h := range x.blocks {
			if h.Kind == mdoc.Heading && slices.Equal(h.Section, b.Section[:i+1]) {
				for _, s := range h.Text.CodeSpans() {
					if strings.HasPrefix(s, "osmia ") {
						return s
					}
				}
			}
		}
	}
	return ""
}

var (
	flagToken = regexp.MustCompile(`^-{1,2}[a-z][a-z0-9-]*`)
	wordToken = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// cliFlags adds the flags that the place writes in a command line. A command
// line is a code span or a line of a code block that starts with "osmia ", a
// code span that starts with a flag, or a code span with one word and then a
// flag. A flag that the server takes, written with no command, is a flag of
// the server and not of the CLI.
func cliFlags(x *extraction) {
	server, err := x.serverFlagNames()
	if err != nil {
		x.fail(err)
		return
	}
	cli, err := x.flagNames(cliLink)
	if err != nil {
		x.fail(err)
		return
	}
	addLine := func(line int, s string) {
		command, flags := parseCommandLine(s)
		if command == "osmia" {
			return
		}
		for _, f := range flags {
			if command == "" && server[f] && !cli[f] {
				continue
			}
			x.add(line, "cli_flag", f, Attr{"command", command})
		}
	}
	for _, b := range x.blocks {
		switch b.Kind {
		case mdoc.Paragraph, mdoc.ListItem, mdoc.Heading:
			for _, s := range b.Text.CodeSpans() {
				addLine(b.Line, s)
			}
		case mdoc.Table:
			for _, r := range b.Rows {
				for _, c := range r.Cells {
					for _, s := range c.CodeSpans() {
						addLine(r.Line, s)
					}
				}
			}
		case mdoc.Code:
			for i, line := range strings.Split(b.Code, "\n") {
				if j := strings.Index(line, "osmia "); j >= 0 {
					addLine(b.Line+1+i, line[j:])
				}
			}
		}
	}
}

// serverFlagNames returns the names of the flags of the server.
func (x *extraction) serverFlagNames() (map[string]bool, error) {
	items, err := readDef(x.docs.root, serverFlagsDef)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, it := range items {
		names[it.name()] = true
	}
	return names, nil
}

// flagNames returns the names of the flags in the tables of flags at a place.
func (x *extraction) flagNames(link string) (map[string]bool, error) {
	blocks, err := x.docs.section(link)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, f := range flagTable(blocks) {
		names[f.name] = true
	}
	return names, nil
}

// parseCommandLine returns the command and the flags of a command line. The
// command is the words from "osmia" up to the first word that is not a plain
// word. It is "" when the line does not start with "osmia". The line has no
// flags when it is not a command line.
func parseCommandLine(s string) (command string, flags []string) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return "", nil
	}
	start := 0
	switch {
	case fields[0] == "osmia":
		n := 1
		for n < len(fields) && wordToken.MatchString(fields[n]) {
			n++
		}
		command, start = strings.Join(fields[:n], " "), n
	case flagToken.MatchString(fields[0]):
	case len(fields) > 1 && wordToken.MatchString(fields[0]) && flagToken.MatchString(fields[1]):
		start = 1
	default:
		return "", nil
	}
	for _, f := range fields[start:] {
		if m := flagToken.FindString(strings.TrimLeft(f, "[")); m != "" {
			flags = append(flags, m)
		}
	}
	return command, flags
}

// segments splits a cell at each "、" that is outside parentheses and code
// spans.
func segments(t mdoc.Text) []mdoc.Text {
	var out []mdoc.Text
	var cur mdoc.Text
	depth := 0
	for _, in := range t {
		if in.Code {
			cur = append(cur, in)
			continue
		}
		var b strings.Builder
		for _, r := range in.Text {
			switch r {
			case '（', '(':
				depth++
			case '）', ')':
				depth--
			case '、':
				if depth == 0 {
					cur = append(cur, mdoc.Inline{Text: b.String(), Link: in.Link})
					out = append(out, cur)
					cur, b = nil, strings.Builder{}
					continue
				}
			}
			b.WriteRune(r)
		}
		cur = append(cur, mdoc.Inline{Text: b.String(), Link: in.Link})
	}
	out = append(out, cur)
	var kept []mdoc.Text
	for _, s := range out {
		if s.Bare() != "" {
			kept = append(kept, s)
		}
	}
	return kept
}

// splitParens returns the part of a text outside the parentheses, and the
// part inside them.
func splitParens(t mdoc.Text) (outside, inside mdoc.Text) {
	depth := 0
	for _, in := range t {
		if in.Code {
			if depth == 0 {
				outside = append(outside, in)
			} else {
				inside = append(inside, in)
			}
			continue
		}
		var o, i strings.Builder
		for _, r := range in.Text {
			switch r {
			case '（', '(':
				depth++
				if depth == 1 {
					continue
				}
			case '）', ')':
				depth--
				if depth == 0 {
					continue
				}
			}
			if depth == 0 {
				o.WriteRune(r)
			} else {
				i.WriteRune(r)
			}
		}
		outside = append(outside, mdoc.Inline{Text: o.String(), Link: in.Link})
		inside = append(inside, mdoc.Inline{Text: i.String(), Link: in.Link})
	}
	return outside, inside
}
