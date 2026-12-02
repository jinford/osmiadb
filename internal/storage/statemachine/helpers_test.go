package statemachine_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/format/logentry"
)

// t0 is the leader time of the first entry of the tests.
var t0 = time.Date(2026, 11, 30, 9, 0, 0, 123456789, time.UTC)

func mustEncode(t *testing.T, e logentry.Entry) []byte {
	t.Helper()
	data, err := logentry.EncodeEntry(e)
	if err != nil {
		t.Fatalf("EncodeEntry: %v", err)
	}
	return data
}

func marshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	data, err := proto.Marshal(m)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}
	return data
}
