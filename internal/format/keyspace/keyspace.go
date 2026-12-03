// Package keyspace builds and reads the keys of the KV Store.
//
// The list of the kinds of keys gives the parts of each kind and their
// encodings. The functions of this package are generated from that list: for
// each kind, one function builds a key from its parts, one reads the parts of
// a key, and others give the ranges of the keys. So the bytes of a key, and
// the range of an object or of a tenant, are decided in one place.
//
// A kind whose keys can have a tenant ID takes a Tenant or a Scope. A caller
// cannot leave it out, so a key or a range of a table with a tenant column
// always says which tenant it is for.
//
// The list does not describe every part. The values of a primary key, for
// example, depend on the columns of the table. For such a kind, the generated
// function returns the bytes at the start of the key. Another function of
// this package appends the rest from a list of Values, so no code outside
// this package builds a key from its parts.
package keyspace

import (
	"fmt"

	"github.com/osmiadb/osmia/internal/format/keyspace/internal/keyenc"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
)

// Span is the range of the keys from Start up to End. Start is in the range,
// and End is not.
type Span struct {
	Start, End []byte
}

// Contains reports whether key is in s.
func (s Span) Contains(key []byte) bool {
	return string(key) >= string(s.Start) && string(key) < string(s.End)
}

// DescriptorSpan returns the span of the descriptor keys of every object.
func DescriptorSpan() Span { return prefixSpan(keys.Descriptor.Tag()) }

// prefixSpan returns the span of the keys that begin with prefix. prefix
// begins with a tag, and no tag is all ff, so the span has an end.
func prefixSpan(prefix []byte) Span {
	return Span{Start: prefix, End: keyenc.PrefixEnd(prefix)}
}

// Tenant says which tenant a key is for: one tenant, or no tenant. The zero
// value is NoTenant.
type Tenant struct {
	id  string
	set bool
}

// ForTenant returns the Tenant of the tenant ID id.
func ForTenant(id string) Tenant { return Tenant{id: id, set: true} }

// NoTenant returns the Tenant of a key with no tenant: a key of a table
// without a tenant column, or a key of data that belongs to no tenant.
func NoTenant() Tenant { return Tenant{} }

// ID returns the tenant ID. ok is false for NoTenant.
func (t Tenant) ID() (id string, ok bool) { return t.id, t.set }

// Scope returns the scope of the keys of t alone.
func (t Tenant) Scope() Scope { return Scope{tenant: t} }

// Scope says which keys a range holds: the keys of one Tenant, or the keys
// of every tenant.
type Scope struct {
	tenant Tenant
	all    bool
}

// AllTenants returns the scope of the keys of every tenant, and of the keys
// with no tenant.
func AllTenants() Scope { return Scope{all: true} }

// cutTag returns key without the tag of the kind k. It fails when key does
// not begin with that tag.
func cutTag(key []byte, k keys.Kind) ([]byte, error) {
	got, found := keys.KindOf(key)
	if !found || got != k {
		return nil, fmt.Errorf("decode a %s key: the key does not begin with the tag of the kind", k.Name())
	}
	return key[len(k.Tag()):], nil
}
