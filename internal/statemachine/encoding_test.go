package statemachine_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// t0 is the leader time of the first entry of the tests.
var t0 = time.Date(2026, 11, 30, 9, 0, 0, 123456789, time.UTC)

func mustEncode(t *testing.T, e statemachine.Entry) []byte {
	t.Helper()
	data, err := statemachine.EncodeEntry(e)
	if err != nil {
		t.Fatalf("EncodeEntry: %v", err)
	}
	return data
}

func TestEncodeEntryAndDecodeEntryKeepTheEntry(t *testing.T) {
	cases := []struct {
		name string
		e    statemachine.Entry
	}{
		{"no effects", statemachine.Entry{LeaderTime: t0}},
		{"every kind of effect", statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{
			statemachine.TablePut{Key: []byte("k1"), Value: []byte("v1")},
			statemachine.TableDelete{Key: []byte("k2")},
			statemachine.TableDeleteRange{Lower: []byte("k3"), Upper: []byte("k4")},
			statemachine.StreamAppend{Stream: 7, Position: 3, Events: [][]byte{[]byte("e1"), []byte("e2")}},
		}}},
		{"a range deletion from the empty key", statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{
			statemachine.TableDeleteRange{Upper: []byte{0}},
		}}},
		{"the earliest leader time", statemachine.Entry{LeaderTime: time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)}},
		{"the latest leader time", statemachine.Entry{LeaderTime: time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)}},
	}
	for _, c := range cases {
		e := c.e
		t.Run(c.name, func(t *testing.T) {
			got, err := statemachine.DecodeEntry(42, mustEncode(t, e))
			if err != nil {
				t.Fatalf("DecodeEntry: %v", err)
			}
			e.LSN = 42
			if !got.LeaderTime.Equal(e.LeaderTime) || got.LSN != e.LSN || !reflect.DeepEqual(got.Effects, e.Effects) {
				t.Errorf("DecodeEntry(EncodeEntry(e)) = %+v, want %+v", got, e)
			}
		})
	}
}

func TestEncodeEntryDoesNotEncodeTheLSN(t *testing.T) {
	a := mustEncode(t, statemachine.Entry{LSN: 1, LeaderTime: t0})
	b := mustEncode(t, statemachine.Entry{LSN: 2, LeaderTime: t0})
	if string(a) != string(b) {
		t.Errorf("the encodings of two entries that differ only in the LSN differ: %x and %x", a, b)
	}
}

func TestEncodeEntryRefusesAnEntryThatItCannotEncode(t *testing.T) {
	cases := []struct {
		name string
		e    statemachine.Entry
	}{
		{"a nil effect", statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{nil}}},
		{"a pointer to an effect", statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{&statemachine.TablePut{Key: []byte("k")}}}},
		{"a range deletion whose lower key is its upper key", statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{statemachine.TableDeleteRange{Lower: []byte("k"), Upper: []byte("k")}}}},
		{"a range deletion whose lower key is after its upper key", statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{statemachine.TableDeleteRange{Lower: []byte("l"), Upper: []byte("k")}}}},
		{"a range deletion with no upper key", statemachine.Entry{LeaderTime: t0, Effects: []statemachine.Effect{statemachine.TableDeleteRange{Lower: []byte("k")}}}},
		{"a leader time before the year 1", statemachine.Entry{LeaderTime: time.Date(0, 12, 31, 23, 59, 59, 0, time.UTC)}},
		{"a leader time after the year 9999", statemachine.Entry{LeaderTime: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if data, err := statemachine.EncodeEntry(c.e); err == nil {
				t.Errorf("EncodeEntry = %x, want an error", data)
			}
		})
	}
}

func marshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	data, err := proto.Marshal(m)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}
	return data
}

func TestDecodeEntryRefusesDataThatIsNotAnEntryOfThisBuild(t *testing.T) {
	ts := timestamppb.New(t0)
	// unknownKind is an effect with only a field that this build does not
	// know: a kind of effect that a later build added.
	unknownKind := &internalv1.Effect{}
	unknownKind.ProtoReflect().SetUnknown(protowire.AppendBytes(protowire.AppendTag(nil, 1000, protowire.BytesType), []byte("a later kind")))
	cases := []struct {
		name string
		data []byte
		want string
		// unknown says that the error has ErrUnknownEffect in its chain.
		unknown bool
	}{{
		name: "bytes that are not Protobuf",
		data: []byte{0xff, 0xff, 0xff},
		want: "decode the entry at LSN 5",
	}, {
		name: "no leader time",
		data: marshal(t, &internalv1.Entry{}),
		want: "no leader time",
	}, {
		name: "a leader time after the year 9999",
		data: marshal(t, &internalv1.Entry{LeaderTime: &timestamppb.Timestamp{Seconds: 253402300800}}),
		want: "the leader time is not valid",
	}, {
		name:    "an effect with no kind",
		data:    marshal(t, &internalv1.Entry{LeaderTime: ts, Effects: []*internalv1.Effect{{}}}),
		want:    "effect 0 of 1 has a kind that this build does not know",
		unknown: true,
	}, {
		name: "an effect of a kind that this build does not know",
		data: marshal(t, &internalv1.Entry{LeaderTime: ts, Effects: []*internalv1.Effect{
			{Kind: &internalv1.Effect_TableDelete{TableDelete: &internalv1.TableDelete{Key: []byte("k")}}},
			unknownKind,
		}}),
		want:    "effect 1 of 2 has a kind that this build does not know",
		unknown: true,
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, err := statemachine.DecodeEntry(5, c.data)
			if err == nil {
				t.Fatalf("DecodeEntry = %+v, want an error", e)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("DecodeEntry error = %q, want it to contain %q", err, c.want)
			}
			if got := errors.Is(err, statemachine.ErrUnknownEffect); got != c.unknown {
				t.Errorf("errors.Is(%q, ErrUnknownEffect) = %t, want %t", err, got, c.unknown)
			}
		})
	}
}
