package harness

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/osmiadb/osmia/internal/statemachine"
)

// Outcome is how an operation ended, as its worker saw it.
type Outcome string

const (
	// OK says that Append gave the entry an LSN, and that WaitCommitted
	// reported the commit. The effects of the entry must stay. For a request
	// to a server, it says that the server answered with a response. The
	// effects of the request must stay.
	OK Outcome = "ok"
	// Fail says that Append returned an error. The entry got no LSN, and the
	// Log Layer never commits it. The effects of the entry must not appear.
	// For a request to a server, it says that the server answered with an
	// error that says that the request did not run. The effects of the
	// request must not appear.
	Fail Outcome = "fail"
	// Unknown says that the worker does not know whether the entry is
	// committed. The effects of the entry appear all together, or not at all.
	// For a request to a server, it says that the worker does not know
	// whether the request ran.
	Unknown Outcome = "unknown"
)

// typeInvoke is the type of the event that starts an operation.
const typeInvoke = "invoke"

// Event is one event of the history: the start of an operation, or its end.
// The history holds the events in the order in which they happened. Each
// event is one line of JSON in a kept history.
type Event struct {
	// Index is the position of the event in the history, from 0.
	Index int `json:"index"`
	// Op names the operation. The operations get the numbers 0, 1, 2, and so
	// on, in the order of their starts.
	Op int `json:"op"`
	// Worker is the worker of the load that ran the operation.
	Worker int `json:"worker"`
	// Type is "invoke" for the start, and the Outcome for the end.
	Type string `json:"type"`
	// Entry is the entry that the operation sent to the Log Layer, and
	// Request is the request that the operation sent to a server. Only the
	// start has one of them.
	Entry   *EntryRecord `json:"entry,omitempty"`
	Request *Request     `json:"request,omitempty"`
	// LSN is the LSN that Append gave the entry. It is 0 when Append gave
	// none.
	LSN statemachine.LSN `json:"lsn,omitzero"`
	// Response is the answer of the server to a request whose outcome is
	// OK. Only the end has it.
	Response *Response `json:"response,omitempty"`
	// Code and Reason are the code and the reason of the error that ended a
	// request, such as "already_exists" and "UNIQUE_VIOLATION". Reason is
	// "" when the error has no reason.
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Error is the error that ended the operation, or why its outcome is
	// unknown.
	Error string `json:"error,omitempty"`
}

// EntryRecord is an entry in the history. The keys, the values, and the
// events of the load are text, so that a kept history is readable.
type EntryRecord struct {
	LeaderTime time.Time      `json:"leader_time"`
	Effects    []EffectRecord `json:"effects"`
}

// EffectRecord is one effect of an entry. Exactly one of its members is set.
type EffectRecord struct {
	Put         *PutRecord         `json:"put,omitempty"`
	Delete      *DeleteRecord      `json:"delete,omitempty"`
	DeleteRange *DeleteRangeRecord `json:"delete_range,omitempty"`
	Append      *AppendRecord      `json:"append,omitempty"`
}

// PutRecord is a statemachine.TablePut.
type PutRecord struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// DeleteRecord is a statemachine.TableDelete.
type DeleteRecord struct {
	Key string `json:"key"`
}

// DeleteRangeRecord is a statemachine.TableDeleteRange.
type DeleteRangeRecord struct {
	Lower string `json:"lower"`
	Upper string `json:"upper"`
}

// AppendRecord is a statemachine.StreamAppend.
type AppendRecord struct {
	Stream   statemachine.StreamID `json:"stream"`
	Position uint64                `json:"position"`
	Events   []string              `json:"events"`
}

// recordOf returns the record of e. It fails when an effect is not one of
// the effects of the statemachine package.
func recordOf(e statemachine.Entry) (*EntryRecord, error) {
	r := &EntryRecord{LeaderTime: e.LeaderTime, Effects: make([]EffectRecord, len(e.Effects))}
	for i, eff := range e.Effects {
		switch eff := eff.(type) {
		case statemachine.TablePut:
			r.Effects[i].Put = &PutRecord{Key: string(eff.Key), Value: string(eff.Value)}
		case statemachine.TableDelete:
			r.Effects[i].Delete = &DeleteRecord{Key: string(eff.Key)}
		case statemachine.TableDeleteRange:
			r.Effects[i].DeleteRange = &DeleteRangeRecord{Lower: string(eff.Lower), Upper: string(eff.Upper)}
		case statemachine.StreamAppend:
			a := &AppendRecord{Stream: eff.Stream, Position: eff.Position, Events: make([]string, len(eff.Events))}
			for j, ev := range eff.Events {
				a.Events[j] = string(ev)
			}
			r.Effects[i].Append = a
		default:
			return nil, fmt.Errorf("effect %d of %d has the type %T, which the history cannot record", i, len(e.Effects), eff)
		}
	}
	return r, nil
}

// entry returns the entry of r. It fails when an effect does not have
// exactly one member.
func (r *EntryRecord) entry() (statemachine.Entry, error) {
	e := statemachine.Entry{LeaderTime: r.LeaderTime, Effects: make([]statemachine.Effect, len(r.Effects))}
	for i, eff := range r.Effects {
		set := 0
		if eff.Put != nil {
			set++
			e.Effects[i] = statemachine.TablePut{Key: []byte(eff.Put.Key), Value: []byte(eff.Put.Value)}
		}
		if eff.Delete != nil {
			set++
			e.Effects[i] = statemachine.TableDelete{Key: []byte(eff.Delete.Key)}
		}
		if eff.DeleteRange != nil {
			set++
			e.Effects[i] = statemachine.TableDeleteRange{Lower: []byte(eff.DeleteRange.Lower), Upper: []byte(eff.DeleteRange.Upper)}
		}
		if eff.Append != nil {
			set++
			a := statemachine.StreamAppend{Stream: eff.Append.Stream, Position: eff.Append.Position, Events: make([][]byte, len(eff.Append.Events))}
			for j, ev := range eff.Append.Events {
				a.Events[j] = []byte(ev)
			}
			e.Effects[i] = a
		}
		if set != 1 {
			return statemachine.Entry{}, fmt.Errorf("effect %d of %d has %d of the members put, delete, delete_range, and append, and an effect has exactly 1", i, len(r.Effects), set)
		}
	}
	return e, nil
}

// Op is one operation of the history: its start and its end together.
type Op struct {
	ID     int
	Worker int
	// Entry is the entry that the operation sent to the Log Layer. It is
	// empty for an operation that sent a request to a server.
	Entry statemachine.Entry
	// Request is the request that the operation sent to a server, or nil
	// for an operation that sent an entry.
	Request *Request
	Outcome Outcome
	// LSN is the LSN that Append gave the entry, or 0 when it gave none.
	LSN statemachine.LSN
	// Response is the answer of the server to a request whose outcome is
	// OK. Code and Reason are the code and the reason of the error that
	// ended a request.
	Response     *Response
	Code, Reason string
	// Error is the error that ended the operation, or why its outcome is
	// unknown.
	Error string
	// Invoked and Ended are the indexes in the history of the start and of
	// the end of the operation. Ended is -1 when the history has no end.
	Invoked, Ended int
}

// errNoEnd is the reason for the unknown outcome of an operation that has
// no end in the history.
const errNoEnd = "the history has no end of the operation"

// Ops returns the operations of the history h, in the order of their starts.
// An operation that has no end has the outcome Unknown. Ops fails when h is
// not a history that the harness records: when an event is out of order,
// when an operation starts twice or ends twice, or when an end has no start.
func Ops(h []Event) ([]Op, error) {
	var ops []Op
	ended := map[int]bool{}
	for i, ev := range h {
		if ev.Index != i {
			return nil, fmt.Errorf("event %d of the history has the index %d", i, ev.Index)
		}
		if ev.Type == typeInvoke {
			if ev.Op != len(ops) {
				return nil, fmt.Errorf("event %d starts operation %d, and the next operation to start is %d", i, ev.Op, len(ops))
			}
			op := Op{ID: ev.Op, Worker: ev.Worker, Request: ev.Request, Outcome: Unknown, Error: errNoEnd, Invoked: i, Ended: -1}
			switch {
			case (ev.Entry == nil) == (ev.Request == nil):
				return nil, fmt.Errorf("event %d starts operation %d, and has not exactly one of an entry and a request", i, ev.Op)
			case ev.Entry != nil:
				e, err := ev.Entry.entry()
				if err != nil {
					return nil, fmt.Errorf("event %d starts operation %d: %w", i, ev.Op, err)
				}
				op.Entry = e
			}
			ops = append(ops, op)
			continue
		}
		switch o := Outcome(ev.Type); o {
		case OK, Fail, Unknown:
			if ev.Op < 0 || ev.Op >= len(ops) {
				return nil, fmt.Errorf("event %d ends operation %d, which has not started", i, ev.Op)
			}
			if ended[ev.Op] {
				return nil, fmt.Errorf("event %d ends operation %d, which has ended", i, ev.Op)
			}
			if ev.Worker != ops[ev.Op].Worker {
				return nil, fmt.Errorf("event %d ends operation %d of worker %d, and operation %d is of worker %d", i, ev.Op, ev.Worker, ev.Op, ops[ev.Op].Worker)
			}
			ended[ev.Op] = true
			op := &ops[ev.Op]
			op.Outcome, op.LSN, op.Error = o, ev.LSN, ev.Error
			op.Response, op.Code, op.Reason, op.Ended = ev.Response, ev.Code, ev.Reason, i
		default:
			return nil, fmt.Errorf("event %d has the type %q; the types are invoke, ok, fail, and unknown", i, ev.Type)
		}
	}
	return ops, nil
}

// WriteHistory writes h to w, one event on each line.
func WriteHistory(w io.Writer, h []Event) error {
	bw := bufio.NewWriter(w)
	for _, ev := range h {
		b, err := json.Marshal(ev)
		if err != nil {
			return fmt.Errorf("encode event %d of the history: %w", ev.Index, err)
		}
		if _, err := bw.Write(append(b, '\n')); err != nil {
			return fmt.Errorf("write event %d of the history: %w", ev.Index, err)
		}
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("write the history: %w", err)
	}
	return nil
}

// ReadHistory reads a history that WriteHistory wrote.
func ReadHistory(r io.Reader) ([]Event, error) {
	var h []Event
	s := bufio.NewScanner(r)
	s.Buffer(nil, 64<<20)
	for n := 1; s.Scan(); n++ {
		var ev Event
		if err := json.Unmarshal(s.Bytes(), &ev, json.RejectUnknownMembers(true)); err != nil {
			return nil, fmt.Errorf("line %d of the history is not an event: %w", n, err)
		}
		h = append(h, ev)
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("read the history: %w", err)
	}
	return h, nil
}

// recorder records the history of a run. Its methods are safe for
// concurrent use.
type recorder struct {
	mu     sync.Mutex
	events []Event
	ops    int
	// sink, when it is not nil, gets each event as one line of JSON, with
	// one write, when the recorder records the event. So the sink holds
	// every event that the recorder recorded before the process ended, also
	// when SIGKILL ended it.
	sink io.Writer
	// sinkErr is the first error of a write to sink.
	sinkErr error
	// mark, when it is not nil, returns the mark of each event, which the
	// recorder keeps in marks. The marks do not go down.
	mark  func() int
	marks []int
	// killAt, when it is not 0, is the number of events after which the
	// recorder calls kill, which ends the process.
	killAt int
	kill   func()
	// at, when it is not nil, runs after each event, with the number of the
	// events so far. It runs with mu held.
	at func(events int)
}

// add records ev at the end of the history. It runs with mu held.
func (r *recorder) add(ev Event) {
	ev.Index = len(r.events)
	r.events = append(r.events, ev)
	if r.mark != nil {
		r.marks = append(r.marks, r.mark())
	}
	if r.sink != nil && r.sinkErr == nil {
		b, err := json.Marshal(ev)
		if err == nil {
			_, err = r.sink.Write(append(b, '\n'))
		}
		if err != nil {
			r.sinkErr = fmt.Errorf("write event %d of the history: %w", ev.Index, err)
		}
	}
	if r.killAt > 0 && len(r.events) == r.killAt {
		r.kill()
	}
	if r.at != nil {
		r.at(len(r.events))
	}
}

// start records the start of an operation of worker that sends e, and
// returns the number of the operation.
func (r *recorder) start(worker int, e statemachine.Entry) (int, error) {
	rec, err := recordOf(e)
	if err != nil {
		return 0, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	op := r.ops
	r.ops++
	r.add(Event{Op: op, Worker: worker, Type: typeInvoke, Entry: rec})
	if r.sinkErr != nil {
		return 0, r.sinkErr
	}
	return op, nil
}

// request records the start of an operation of worker that sends req to a
// server, and returns the number of the operation.
func (r *recorder) request(worker int, req *Request) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	op := r.ops
	r.ops++
	r.add(Event{Op: op, Worker: worker, Type: typeInvoke, Request: req})
	if r.sinkErr != nil {
		return 0, r.sinkErr
	}
	return op, nil
}

// answer records the end of the operation op of worker, which sent a
// request: the response of an operation whose outcome is OK, or the error
// with its code and its reason.
func (r *recorder) answer(op, worker int, o Outcome, res *Response, code, reason string, err error) {
	ev := Event{Op: op, Worker: worker, Type: string(o), Response: res, Code: code, Reason: reason}
	if err != nil {
		ev.Error = err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(ev)
}

// end records the end of the operation op of worker. An error of the sink
// stays in the recorder, and err returns it.
func (r *recorder) end(op, worker int, o Outcome, lsn statemachine.LSN, err error) {
	ev := Event{Op: op, Worker: worker, Type: string(o), LSN: lsn}
	if err != nil {
		ev.Error = err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.add(ev)
}

// history returns the events so far.
func (r *recorder) history() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Event(nil), r.events...)
}

// err returns the first error of a write to the sink, or nil.
func (r *recorder) err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sinkErr
}

// errNoWait is why the outcome of an operation whose worker did not wait for
// the commit is unknown.
var errNoWait = errors.New("the worker did not wait for the commit")
