// Package catalog encodes the catalog and the rows of the tables as keys and
// values of the Table / State layer.
//
// The catalog is the definitions of the objects, their names, and the
// counter of the object IDs. The definition of an object is the value of a
// descriptor key, at the ID of the object. A name is a name key, at the ID of
// its namespace and the name, and its value is the kind and the ID of the
// object. The counter is the value of the one id_counter key. No key of the
// catalog has a tenant ID.
//
// A row of a table is a table_row key, at the ID of the table and the values
// of the primary key. Its value holds the other columns, each under the ID of
// its column. The keys of the rows, of the index entries, of the unique
// entries, and of the counters of a table begin with the ID of the table, so
// each of these kinds holds the keys of one table in one range.
//
// The tags of the kinds of keys come from the definition file of the kinds,
// through the package internal/gen/defs/keys. The parts after a tag are in
// the encodings of the package internal/types/keyenc, which keep the order of
// the values, and of which none begins another.
package catalog

import (
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/types/keyenc"
)

// ObjectID is the ID of a namespace, table, Stream, Consumer, or token. The
// instance gives the IDs from 1 up, and never gives an ID twice, also after
// the object is dropped. 0 is no object.
type ObjectID uint64

// NoNamespace is the namespace ID in the name key of a namespace. A namespace
// is in no namespace, so the part of its key has 0, which is no object ID.
const NoNamespace ObjectID = 0

// The namespace public is the default namespace. Every instance has it, with
// the same ID.
const (
	PublicID   ObjectID = 1
	PublicName          = "public"
)

// ObjectKind is the kind of an object that has a name.
type ObjectKind uint8

// The kinds of objects.
const (
	KindNamespace ObjectKind = iota + 1
	KindTable
)

// String returns the name of the kind, such as "table".
func (k ObjectKind) String() string {
	switch k {
	case KindNamespace:
		return "namespace"
	case KindTable:
		return "table"
	}
	return fmt.Sprintf("ObjectKind(%d)", uint8(k))
}

// DescriptorKey returns the descriptor key of the object id.
func DescriptorKey(id ObjectID) []byte {
	return keyenc.AppendUint(keys.Descriptor.Tag(), uint64(id))
}

// DecodeDescriptorKey returns the object ID of the descriptor key key.
func DecodeDescriptorKey(key []byte) (ObjectID, error) {
	rest, err := cutTag(key, keys.Descriptor)
	if err != nil {
		return 0, err
	}
	id, rest, err := keyenc.DecodeUint(rest)
	if err != nil {
		return 0, fmt.Errorf("decode a descriptor key: %w", err)
	}
	if len(rest) != 0 {
		return 0, fmt.Errorf("decode a descriptor key: the key has %d bytes after the object ID", len(rest))
	}
	return ObjectID(id), nil
}

// NameKey returns the name key of the object name in the namespace
// namespace. The key of the name of a namespace has NoNamespace.
func NameKey(namespace ObjectID, name string) []byte {
	return keyenc.AppendString(NamePrefix(namespace), name)
}

// NamePrefix returns the bytes at the start of the name keys of the objects
// in namespace: the keys from NamePrefix(namespace) up to
// keyenc.PrefixEnd(NamePrefix(namespace)) are the names of that namespace.
func NamePrefix(namespace ObjectID) []byte {
	return keyenc.AppendUint(keys.Name.Tag(), uint64(namespace))
}

// DecodeNameKey returns the namespace ID and the name of the name key key.
func DecodeNameKey(key []byte) (namespace ObjectID, name string, err error) {
	rest, err := cutTag(key, keys.Name)
	if err != nil {
		return 0, "", err
	}
	ns, rest, err := keyenc.DecodeUint(rest)
	if err != nil {
		return 0, "", fmt.Errorf("decode a name key: %w", err)
	}
	name, rest, err = keyenc.DecodeString(rest)
	if err != nil {
		return 0, "", fmt.Errorf("decode a name key: %w", err)
	}
	if len(rest) != 0 {
		return 0, "", fmt.Errorf("decode a name key: the key has %d bytes after the name", len(rest))
	}
	return ObjectID(ns), name, nil
}

// IDCounterKey returns the id_counter key. The kind has no part after its
// tag, so the key is the tag alone, and the instance has one such key.
func IDCounterKey() []byte { return keys.IdCounter.Tag() }

// cutTag returns key without the tag of the kind k. It fails when key does
// not begin with that tag.
func cutTag(key []byte, k keys.Kind) ([]byte, error) {
	got, found := keys.KindOf(key)
	if !found || got != k {
		return nil, fmt.Errorf("decode a %s key: the key does not begin with the tag of the kind", k.Name())
	}
	return key[len(k.Tag()):], nil
}

// NameTarget is the value of a name key: the object that has the name.
type NameTarget struct {
	Kind ObjectKind
	ID   ObjectID
}

// EncodeNameTarget returns the value of a name key whose object is t. It
// fails when t has no kind of the list or no object ID.
func EncodeNameTarget(t NameTarget) ([]byte, error) {
	if err := t.validate(); err != nil {
		return nil, fmt.Errorf("encode the value of a name key: %w", err)
	}
	var kind internalv1.ObjectKind
	switch t.Kind {
	case KindNamespace:
		kind = internalv1.ObjectKind_OBJECT_KIND_NAMESPACE
	case KindTable:
		kind = internalv1.ObjectKind_OBJECT_KIND_TABLE
	}
	return marshal(&internalv1.NameTarget{Kind: kind, Id: uint64(t.ID)})
}

// DecodeNameTarget decodes the value of a name key.
func DecodeNameTarget(value []byte) (NameTarget, error) {
	var msg internalv1.NameTarget
	if err := unmarshal(value, &msg); err != nil {
		return NameTarget{}, fmt.Errorf("decode the value of a name key: %w", err)
	}
	t := NameTarget{ID: ObjectID(msg.GetId())}
	switch msg.GetKind() {
	case internalv1.ObjectKind_OBJECT_KIND_NAMESPACE:
		t.Kind = KindNamespace
	case internalv1.ObjectKind_OBJECT_KIND_TABLE:
		t.Kind = KindTable
	case internalv1.ObjectKind_OBJECT_KIND_UNSPECIFIED:
	}
	if err := t.validate(); err != nil {
		return NameTarget{}, fmt.Errorf("decode the value of a name key: %w", err)
	}
	return t, nil
}

func (t NameTarget) validate() error {
	switch {
	case t.Kind != KindNamespace && t.Kind != KindTable:
		return fmt.Errorf("the object has a kind that this build does not know")
	case t.ID == 0:
		return fmt.Errorf("the %s has the object ID 0", t.Kind)
	}
	return nil
}

// EncodeIDCounter returns the value of the id_counter key: highest is the
// highest object ID that the instance gave.
func EncodeIDCounter(highest ObjectID) ([]byte, error) {
	value, err := marshal(&internalv1.IdCounter{HighestId: uint64(highest)})
	if err != nil {
		return nil, fmt.Errorf("encode the value of the id_counter key: %w", err)
	}
	return value, nil
}

// IDCounterPrefix returns the bytes of the value of the id_counter key before
// the highest object ID, which follows them as an unsigned varint. So a
// writer that knows the ID only at the commit can write the value without
// this package: the value of the highest ID h of 1 or more is the bytes of
// IDCounterPrefix and then the varint of h.
func IDCounterPrefix() []byte {
	field := (&internalv1.IdCounter{}).ProtoReflect().Descriptor().Fields().ByName("highest_id")
	return protowire.AppendTag(nil, field.Number(), protowire.VarintType)
}

// DecodeIDCounter decodes the value of the id_counter key: the highest object
// ID that the instance gave.
func DecodeIDCounter(value []byte) (ObjectID, error) {
	var msg internalv1.IdCounter
	if err := unmarshal(value, &msg); err != nil {
		return 0, fmt.Errorf("decode the value of the id_counter key: %w", err)
	}
	return ObjectID(msg.GetHighestId()), nil
}

// Span is the range of the keys from Start up to End. Start is in the range,
// and End is not.
type Span struct {
	Start, End []byte
}

// Contains reports whether key is in s.
func (s Span) Contains(key []byte) bool {
	return string(key) >= string(s.Start) && string(key) < string(s.End)
}

// prefixSpan returns the span of the keys that begin with prefix. prefix
// begins with a tag, and no tag is all ff, so the span has an end.
func prefixSpan(prefix []byte) Span {
	return Span{Start: prefix, End: keyenc.PrefixEnd(prefix)}
}

// tableKinds are the kinds of keys that begin with the ID of a table: the
// rows, the index entries, the unique entries, and the counters of the
// AUTO_INCREMENT columns.
var tableKinds = []keys.Kind{keys.TableRow, keys.IndexEntry, keys.UniqueEntry, keys.AutoIncrement}

// TableSpans returns the spans that hold every key of the table id: one span
// for each kind of tableKinds, in that order. They hold no key of another
// table.
func TableSpans(id ObjectID) []Span {
	spans := make([]Span, len(tableKinds))
	for i, k := range tableKinds {
		spans[i] = prefixSpan(keyenc.AppendUint(k.Tag(), uint64(id)))
	}
	return spans
}

// RowSpan returns the span of the keys of the rows of the table id.
func RowSpan(id ObjectID) Span { return prefixSpan(rowPrefix(id)) }

// rowPrefix returns the bytes at the start of each key of a row of the table
// id.
func rowPrefix(id ObjectID) []byte {
	return keyenc.AppendUint(keys.TableRow.Tag(), uint64(id))
}

// Bootstrap returns the mutations of the entry that starts the catalog of a new
// instance: the namespace public at PublicID, its name, and the counter of
// the object IDs at PublicID. A Table / State layer without the id_counter
// key has no catalog, and gets this entry before any transaction reads the
// catalog.
func Bootstrap() ([]logentry.Mutation, error) {
	descriptor, err := EncodeDescriptor(&Namespace{ID: PublicID})
	if err != nil {
		return nil, err
	}
	name, err := EncodeNameTarget(NameTarget{Kind: KindNamespace, ID: PublicID})
	if err != nil {
		return nil, err
	}
	counter, err := EncodeIDCounter(PublicID)
	if err != nil {
		return nil, err
	}
	return []logentry.Mutation{
		logentry.TablePut{Key: DescriptorKey(PublicID), Value: descriptor},
		logentry.TablePut{Key: NameKey(NoNamespace, PublicName), Value: name},
		logentry.TablePut{Key: IDCounterKey(), Value: counter},
	}, nil
}

// marshal encodes msg. The encoding of a message is the same in every run.
func marshal(msg proto.Message) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.Marshal(msg)
}

// unmarshal decodes data into msg. It skips the fields that it does not
// know, because a later build can add fields that only add information.
func unmarshal(data []byte, msg proto.Message) error {
	return proto.UnmarshalOptions{DiscardUnknown: true}.Unmarshal(data, msg)
}
