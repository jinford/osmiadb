package statemachine_test

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/osmiadb/osmia/internal/gen/internalv1"
)

// testOnlyField is the number of the test-only field. A build that writes it
// stands for a later build that added a field. This build has no field with
// this number in any message of the entry.
const testOnlyField protowire.Number = 2047

// testOnlyFields returns the encoding of the test-only field once for each
// wire type that a later build can give a field.
func testOnlyFields() protoreflect.RawFields {
	var b []byte
	b = protowire.AppendTag(b, testOnlyField, protowire.VarintType)
	b = protowire.AppendVarint(b, 300)
	b = protowire.AppendTag(b, testOnlyField, protowire.Fixed32Type)
	b = protowire.AppendFixed32(b, 0xdeadbeef)
	b = protowire.AppendTag(b, testOnlyField, protowire.Fixed64Type)
	b = protowire.AppendFixed64(b, 0x0123456789abcdef)
	b = protowire.AppendTag(b, testOnlyField, protowire.BytesType)
	b = protowire.AppendBytes(b, []byte("a value that a later build writes"))
	return b
}

// entryMessage returns the encoding of an entry with every kind of mutation.
// With testOnly, every message of the entry also has the test-only fields.
func entryMessage(testOnly bool) *internalv1.Entry {
	put := &internalv1.TablePut{Key: []byte("k1"), Value: []byte("v1")}
	del := &internalv1.TableDelete{Key: []byte("k2")}
	delRange := &internalv1.TableDeleteRange{Lower: []byte("k0"), Upper: []byte("k1")}
	app := &internalv1.StreamAppend{StreamId: 7, Position: 0, Events: [][]byte{[]byte("e1"), []byte("e2")}}
	entry := &internalv1.Entry{LeaderTime: timestamppb.New(t0), Effects: []*internalv1.Effect{
		{Kind: &internalv1.Effect_TablePut{TablePut: put}},
		{Kind: &internalv1.Effect_TableDelete{TableDelete: del}},
		{Kind: &internalv1.Effect_TableDeleteRange{TableDeleteRange: delRange}},
		{Kind: &internalv1.Effect_StreamAppend{StreamAppend: app}},
	}}
	if testOnly {
		for _, m := range entryParts(entry) {
			m.ProtoReflect().SetUnknown(testOnlyFields())
		}
	}
	return entry
}

// entryParts returns the entry and each message under it, except the leader
// time.
func entryParts(e *internalv1.Entry) []proto.Message {
	parts := []proto.Message{e}
	for _, eff := range e.GetEffects() {
		parts = append(parts, eff)
		switch k := eff.GetKind().(type) {
		case *internalv1.Effect_TablePut:
			parts = append(parts, k.TablePut)
		case *internalv1.Effect_TableDelete:
			parts = append(parts, k.TableDelete)
		case *internalv1.Effect_TableDeleteRange:
			parts = append(parts, k.TableDeleteRange)
		case *internalv1.Effect_StreamAppend:
			parts = append(parts, k.StreamAppend)
		}
	}
	return parts
}

// TestDecodeEntrySkipsATestOnlyFieldAndBuildsTheSameState encodes an entry
// with a test-only field in each of its messages, as a later build that added
// the field would. This build has no such field. It skips the field, and
// builds the same state digest as from the entry without the field.
func TestDecodeEntrySkipsATestOnlyFieldAndBuildsTheSameState(t *testing.T) {
	plain := marshal(t, entryMessage(false))
	withField := marshal(t, entryMessage(true))

	// The encoding has the test-only field in each message, and the schema
	// of this build has no field with its number.
	var read internalv1.Entry
	if err := proto.Unmarshal(withField, &read); err != nil {
		t.Fatalf("proto.Unmarshal: %v", err)
	}
	parts := entryParts(&read)
	if len(parts) != 9 {
		t.Fatalf("the entry has %d messages, want 9", len(parts))
	}
	for _, m := range parts {
		r := m.ProtoReflect()
		if f := r.Descriptor().Fields().ByNumber(testOnlyField); f != nil {
			t.Fatalf("%s has the field %s with the number %d of the test-only field", r.Descriptor().FullName(), f.Name(), testOnlyField)
		}
		if !bytes.Equal(r.GetUnknown(), testOnlyFields()) {
			t.Fatalf("%s has the unknown fields %x, want the test-only fields %x", r.Descriptor().FullName(), r.GetUnknown(), testOnlyFields())
		}
	}

	want := newMachine(t)
	if err := want.Apply(1, plain); err != nil {
		t.Fatalf("Apply the entry without the test-only field: %v", err)
	}
	got := newMachine(t)
	if err := got.Apply(1, withField); err != nil {
		t.Fatalf("Apply the entry with the test-only field: %v", err)
	}
	if g, w := digest(t, got), digest(t, want); g != w {
		t.Errorf("the state digest from the entry with the test-only field is %s, want %s", g, w)
	}
	if digest(t, want) == digest(t, newMachine(t)) {
		t.Error("the entry did not change the state, so the digests show nothing")
	}
}
