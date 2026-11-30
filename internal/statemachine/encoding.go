package statemachine

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/osmiadb/osmia/internal/gen/internalv1"
)

// EncodeEntry encodes the leader time and the effects of e. It does not
// encode e.LSN, because the Log Layer gives the LSN when it receives the
// bytes. It fails when an effect is nil or a pointer, when a TableDeleteRange
// does not have Lower before Upper, or when the leader time is outside the
// years 1 to 9999. Every build refuses to apply such an entry, so the
// leader must not pass it to the Log Layer.
func EncodeEntry(e Entry) ([]byte, error) {
	ts := timestamppb.New(e.LeaderTime)
	if err := ts.CheckValid(); err != nil {
		return nil, fmt.Errorf("encode the entry: the leader time %s is outside the years 1 to 9999: %w", e.LeaderTime.UTC().Format(time.RFC3339Nano), err)
	}
	msg := &internalv1.Entry{LeaderTime: ts, Effects: make([]*internalv1.Effect, len(e.Effects))}
	for i, eff := range e.Effects {
		var kind *internalv1.Effect
		switch eff := eff.(type) {
		case TablePut:
			kind = &internalv1.Effect{Kind: &internalv1.Effect_TablePut{TablePut: &internalv1.TablePut{Key: eff.Key, Value: eff.Value}}}
		case TableDelete:
			kind = &internalv1.Effect{Kind: &internalv1.Effect_TableDelete{TableDelete: &internalv1.TableDelete{Key: eff.Key}}}
		case TableDeleteRange:
			if err := checkRange(i, len(e.Effects), eff); err != nil {
				return nil, fmt.Errorf("encode the entry: %w", err)
			}
			kind = &internalv1.Effect{Kind: &internalv1.Effect_TableDeleteRange{TableDeleteRange: &internalv1.TableDeleteRange{Lower: eff.Lower, Upper: eff.Upper}}}
		case StreamAppend:
			kind = &internalv1.Effect{Kind: &internalv1.Effect_StreamAppend{StreamAppend: &internalv1.StreamAppend{StreamId: uint64(eff.Stream), Position: eff.Position, Events: eff.Events}}}
		case nil:
			return nil, fmt.Errorf("encode the entry: effect %d of %d is nil", i, len(e.Effects))
		default:
			return nil, fmt.Errorf("encode the entry: effect %d of %d has the type %T, and the effects are the types TablePut, TableDelete, TableDeleteRange, and StreamAppend", i, len(e.Effects), eff)
		}
		msg.Effects[i] = kind
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("encode the entry: %w", err)
	}
	return data, nil
}

// ErrUnknownEffect is in the chain of the error of an entry with an effect of
// a kind that this build does not know. A later build wrote the entry, so
// this build cannot apply it, and skipping the effect would build another
// state.
var ErrUnknownEffect = errors.New("an effect has a kind that this build does not know")

// unknownEffectError is the error of the effect i of n of the entry at lsn,
// whose kind this build does not know.
type unknownEffectError struct {
	lsn  LSN
	i, n int
}

func (e *unknownEffectError) Error() string {
	return fmt.Sprintf("decode the entry at LSN %d: effect %d of %d has a kind that this build does not know", e.lsn, e.i, e.n)
}

func (e *unknownEffectError) Is(target error) bool { return target == ErrUnknownEffect }

// checkRange returns an error when r, the effect i of n, does not have Lower
// before Upper. A range that is empty or reversed deletes no key, so it is a
// defect of the leader.
func checkRange(i, n int, r TableDeleteRange) error {
	if bytes.Compare(r.Lower, r.Upper) >= 0 {
		return fmt.Errorf("effect %d of %d deletes the range from a lower key of %d bytes up to an upper key of %d bytes, and the lower key is not before the upper key", i, n, len(r.Lower), len(r.Upper))
	}
	return nil
}

// DecodeEntry decodes the entry at lsn from data, which EncodeEntry made.
// It skips the fields that it does not know, because a later build can add
// fields that only add information. It fails when data is not an encoded
// entry, when the entry has no valid leader time, or when an effect has a
// kind that it does not know. The error of an unknown kind has
// ErrUnknownEffect in its chain.
func DecodeEntry(lsn LSN, data []byte) (Entry, error) {
	var msg internalv1.Entry
	if err := (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, &msg); err != nil {
		return Entry{}, fmt.Errorf("decode the entry at LSN %d: %w", lsn, err)
	}
	if msg.LeaderTime == nil {
		return Entry{}, fmt.Errorf("decode the entry at LSN %d: the entry has no leader time", lsn)
	}
	if err := msg.LeaderTime.CheckValid(); err != nil {
		return Entry{}, fmt.Errorf("decode the entry at LSN %d: the leader time is not valid: %w", lsn, err)
	}
	e := Entry{LSN: lsn, LeaderTime: msg.LeaderTime.AsTime()}
	if len(msg.Effects) > 0 {
		e.Effects = make([]Effect, len(msg.Effects))
	}
	for i, eff := range msg.Effects {
		switch kind := eff.GetKind().(type) {
		case *internalv1.Effect_TablePut:
			e.Effects[i] = TablePut{Key: kind.TablePut.GetKey(), Value: kind.TablePut.GetValue()}
		case *internalv1.Effect_TableDelete:
			e.Effects[i] = TableDelete{Key: kind.TableDelete.GetKey()}
		case *internalv1.Effect_TableDeleteRange:
			r := kind.TableDeleteRange
			e.Effects[i] = TableDeleteRange{Lower: r.GetLower(), Upper: r.GetUpper()}
		case *internalv1.Effect_StreamAppend:
			a := kind.StreamAppend
			e.Effects[i] = StreamAppend{Stream: StreamID(a.GetStreamId()), Position: a.GetPosition(), Events: a.GetEvents()}
		default:
			return Entry{}, &unknownEffectError{lsn: lsn, i: i, n: len(msg.Effects)}
		}
	}
	return e, nil
}
