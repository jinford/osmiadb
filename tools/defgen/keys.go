package main

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoregistry"
)

// keyList is the list of the kinds of keys of the KV Store. Each
// key begins with the tag of its kind. The Go package of the list has the
// tag of each kind, the upper bound of a scan of each kind, whether the keys
// of each kind are a part of the catalog, and the function that finds the
// kind of a key.
type keyList struct {
	*list
	kinds []keyKind
}

// keyKind is one item of the list of the kinds of keys, as the Go code uses
// it.
type keyKind struct {
	name    string
	tag     []byte
	parts   []keyPart
	catalog bool
}

// classCatalog is the class of the kinds whose keys are a part of the
// catalog, as a cell of the table shows it.
const classCatalog = "catalog"

// keyPart is one part of the keys of a kind: its name in the list, and its
// encoding.
type keyPart struct {
	name     string
	encoding string
}

// The encodings of a part of a key.
const (
	encUint        = "uint"
	encString      = "string"
	encTenant      = "tenant"
	encTableTenant = "table_tenant"
	encOpaque      = "opaque"
)

// keysDocColumns is the number of the columns of the table of the kinds in
// the documents. The table does not show the encodings.
const keysDocColumns = 6

// readKeys reads the list of the kinds of keys. listRules checks the tags
// while readList reads the list.
func readKeys(root fs.FS, p string, files *protoregistry.Files) (source, error) {
	l, err := readList(root, p, files)
	if err != nil {
		return nil, err
	}
	k := &keyList{list: l}
	names := make([]string, len(l.items))
	for i, item := range l.items {
		names[i] = item[0].str
		tag, err := hex.DecodeString(l.value(item, "tag").str)
		if err != nil {
			return nil, fmt.Errorf("%s: item %d: %w", p, i+1, err)
		}
		kk := keyKind{name: names[i], tag: tag, catalog: shortName(l.value(item, "class").enum) == classCatalog}
		encodings := l.value(item, "encodings").strs
		for j, part := range l.value(item, "parts").strs {
			kk.parts = append(kk.parts, keyPart{name: part, encoding: encodings[j]})
		}
		k.kinds = append(k.kinds, kk)
	}
	idents := map[string]string{"Kind": "the type Kind", "KindOf": "the function KindOf", "Kinds": "the function Kinds"}
	if err := checkItemNames(p, names, idents); err != nil {
		return nil, err
	}
	return k, nil
}

// checkKeys checks that each tag is valid, that a scan of each kind has an
// upper bound, and that no two kinds can have the same key: no tag begins
// another tag. A value that a user chooses comes only after the tag, so it
// cannot change the kind of a key.
func checkKeys(l *list) error {
	tags := make([][]byte, len(l.items))
	for i, item := range l.items {
		s := l.value(item, "tag").str
		tag, err := hex.DecodeString(s)
		if err != nil || len(tag) == 0 || s != strings.ToLower(s) {
			return fmt.Errorf("%s: item %d: the tag %q must be two lowercase hexadecimal digits for each byte, with at least one byte", l.path, i+1, s)
		}
		tags[i] = tag
		if tagEnd(tags[i]) == nil {
			return fmt.Errorf("%s: item %d: the tag %s has only the byte ff, so a scan of the kind %q has no upper bound; give the tag a byte other than ff", l.path, i+1, s, item[0].str)
		}
		for _, field := range []string{"value", "description"} {
			if l.value(item, field).str == "" {
				return fmt.Errorf("%s: item %d: the field %s is empty", l.path, i+1, field)
			}
		}
		if err := checkParts(l, i, item); err != nil {
			return err
		}
		for j := range i {
			if bytes.HasPrefix(tags[i], tags[j]) || bytes.HasPrefix(tags[j], tags[i]) {
				return fmt.Errorf("%s: item %d: the kind %q has the tag %s, and the kind %q of item %d has the tag %s; one tag begins the other, so the two kinds can have the same key", l.path, i+1, item[0].str, s, l.items[j][0].str, j+1, l.value(l.items[j], "tag").str)
			}
		}
	}
	return nil
}

// checkParts checks the encodings of the parts of the item i: each part has
// one encoding of the list of the encodings, the parts that the list does not
// describe come last, a kind has one tenant ID at most, and no two parts that
// the generated code takes have the same name.
func checkParts(l *list, i int, item []value) error {
	parts, encodings := l.value(item, "parts").strs, l.value(item, "encodings").strs
	if len(parts) != len(encodings) {
		return fmt.Errorf("%s: item %d: the kind %q has %d parts and %d encodings; give each part one encoding", l.path, i+1, item[0].str, len(parts), len(encodings))
	}
	opaque, tenants := false, 0
	names := map[string]bool{}
	for j, e := range encodings {
		switch e {
		case encOpaque:
			opaque = true
			continue
		case encTenant, encTableTenant:
			tenants++
		case encUint, encString:
		default:
			return fmt.Errorf("%s: item %d: the part %q of the kind %q has the encoding %q, which is none of %s, %s, %s, %s, and %s", l.path, i+1, parts[j], item[0].str, e, encUint, encString, encTenant, encTableTenant, encOpaque)
		}
		if opaque {
			return fmt.Errorf("%s: item %d: the part %q of the kind %q comes after a part with the encoding %s; put the parts with that encoding last", l.path, i+1, parts[j], item[0].str, encOpaque)
		}
		name := partParam(keyPart{name: parts[j], encoding: e})
		if name == "" || names[name] {
			return fmt.Errorf("%s: item %d: the part %q of the kind %q gives the Go name %q, which is empty or the name of another part of the kind", l.path, i+1, parts[j], item[0].str, name)
		}
		names[name] = true
	}
	if tenants > 1 {
		return fmt.Errorf("%s: item %d: the kind %q has %d tenant IDs; a key has one tenant ID at most", l.path, i+1, item[0].str, tenants)
	}
	return nil
}

// tagEnd returns the first key after every key that begins with tag, or nil
// when tag has only the byte ff and so no key is after all of them.
func tagEnd(tag []byte) []byte {
	for i := len(tag) - 1; i >= 0; i-- {
		if tag[i] != 0xff {
			end := bytes.Clone(tag[:i+1])
			end[i]++
			return end
		}
	}
	return nil
}

func (k *keyList) rows(table string, body []string) ([]string, error) {
	if table != "" {
		return nil, fmt.Errorf("the source %s#%s names a table, but the list %s has one table; remove \"#%s\"", k.path, table, k.path, table)
	}
	cells := make([][]string, len(k.items))
	for i, item := range k.items {
		cells[i] = []string{
			codeSpan(item[0].str),
			codeSpan(k.value(item, "tag").str),
			partsCell(k.value(item, "parts").strs),
			k.value(item, "value").str,
			k.value(item, "description").str,
			shortName(k.value(item, "class").enum),
		}
	}
	return tableRows(k.path, keysDocColumns, body, cells)
}

// partsCell returns the cell of the parts of a kind. A kind with no part has
// one key, which is the tag alone.
func partsCell(parts []string) string {
	if len(parts) == 0 {
		return "None"
	}
	return strings.Join(parts, ", ")
}

// goFiles returns the Go package of the list. Each kind is a variable of the
// type Kind, which code outside the package can make only as the zero value.
func (k *keyList) goFiles() (outputs, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by tools/defgen from %s. DO NOT EDIT.\n\n", k.path)
	b.WriteString(`// Package keys holds the kinds of keys of the KV Store. Each key
// begins with the tag of its kind, and no tag begins another tag, so the
// first bytes of a key give its kind.
package keys

import "bytes"

// Kind is one kind of keys. Code outside this package can make only the zero
// value, which is not a kind of the list.
type Kind struct {
	f fields
}

type fields struct {
	name    string
	tag     string
	end     string
	catalog bool
}

// Name returns the name of the kind.
func (k Kind) Name() string { return k.f.name }

// Tag returns the bytes at the start of every key of the kind.
func (k Kind) Tag() []byte { return []byte(k.f.tag) }

// End returns the first key after every key of the kind: the upper bound of a
// scan of all the keys of the kind.
func (k Kind) End() []byte { return []byte(k.f.end) }

// Catalog reports whether the keys of the kind are a part of the catalog.
func (k Kind) Catalog() bool { return k.f.catalog }

// KindOf returns the kind of key: the kind whose tag begins key. found is
// false when no tag begins key.
func KindOf(key []byte) (k Kind, found bool) {
	for _, kind := range kinds {
		if bytes.HasPrefix(key, []byte(kind.f.tag)) {
			return kind, true
		}
	}
	return Kind{}, false
}

// Kinds returns the kinds of the list, in its order.
func Kinds() []Kind { return append([]Kind(nil), kinds...) }

// The kinds, in the order of the list.
var (
`)
	for _, kk := range k.kinds {
		fmt.Fprintf(&b, "\t%s = Kind{f: fields{name: %s, tag: %s, end: %s, catalog: %t}}\n", goName(kk.name), strconv.Quote(kk.name), strconv.Quote(string(kk.tag)), strconv.Quote(string(tagEnd(kk.tag))), kk.catalog)
	}
	b.WriteString(")\n\n// kinds are the kinds of the list, in its order.\nvar kinds = []Kind{")
	for i, kk := range k.kinds {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(goName(kk.name))
	}
	b.WriteString("}\n")
	src, err := formatGo(k.path, b.Bytes())
	if err != nil {
		return nil, err
	}
	codecs, err := k.codecFile()
	if err != nil {
		return nil, err
	}
	return outputs{
		path.Join(listGoDir, "keys", "zz_generated.go"): src,
		path.Join(keyspaceDir, "zz_generated.go"):       codecs,
	}, nil
}
