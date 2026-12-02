package node

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// This file is a small model of the rules by which a node keeps its durable
// state, and a test that runs the model at every crash point of every
// program of a few entries. The model has no disk and no goroutine. It holds
// what each store has made durable, and what a crash may keep of the rest.
//
// The rules of the model:
//
//   - The KV Store is the root. Its manifest names the LSN of the last entry
//     that it holds, and the end of each stream at that LSN. A manifest
//     switch is atomic.
//   - Each flush of the KV Store first syncs the Stream Store, and then
//     switches the manifest. The owner of the KV Store runs the flush of a
//     memtable that a write froze by itself, at any time, so the sync is part
//     of the flush step, and not of the checkpoint.
//   - A checkpoint is a flush of the KV Store. After it, the Journal drops the
//     entries up to the LSN of the checkpoint, and no others.
//   - A start opens the KV Store at its manifest, cuts each stream back to
//     the end that the manifest names, removes each stream that it does not
//     name, and then applies the entries after the LSN of the manifest.
//
// The test checks that after each crash, every store is at the LSN of the
// manifest, and the Journal has every entry after it. It also runs three
// variants that break one rule each, and checks that the model finds a
// crash that each of them gets wrong. A model that no broken rule fails
// would check nothing.

// modelStreams is the number of streams of the model. Entry i appends one
// event to the stream i % modelStreams.
const modelStreams = 2

// streamOf returns the stream to which the entry at lsn appends.
func streamOf(lsn int) int { return lsn % modelStreams }

// endsAt returns the end of each stream after the entries up to lsn: the
// number of events that each stream has then.
func endsAt(lsn int) [modelStreams]int {
	var ends [modelStreams]int
	for i := 1; i <= lsn; i++ {
		ends[streamOf(i)]++
	}
	return ends
}

// variant is a set of rules of the model. The zero variant is the rules of
// the node.
type variant struct {
	// noSyncInFlush switches the manifest with no sync of the Stream Store
	// before it.
	noSyncInFlush bool
	// syncOnlyInCheckpoint syncs the Stream Store before the flushes of a
	// checkpoint, and not before a flush that the owner of the KV Store runs
	// by itself.
	syncOnlyInCheckpoint bool
	// dropBeforeFlush makes the Journal drop the entries of a checkpoint
	// before the flush of the KV Store.
	dropBeforeFlush bool
	// noCut starts each stream at the events that the disk kept, and does
	// not cut it back to the end that the manifest names.
	noCut bool
}

// modelStream is one stream of the Stream Store: the events that the store
// wrote, by the LSN of their entries, and how many of them are durable.
type modelStream struct {
	events []int
	synced int
}

// model is the durable state of a node, and the state in memory that a
// crash loses.
type model struct {
	v variant
	// applied is the LSN of the last entry that the State Machine applied.
	applied int
	// active and frozen are the LSNs of the batches of the active memtable
	// and of the memtable that waits for its flush.
	active, frozen []int
	// root is the LSN that the manifest of the KV Store names.
	root    int
	streams [modelStreams]modelStream
	// first is the LSN of the first entry that the Journal keeps.
	first int
}

// crash is a crash after the step of a program: the stores as they are
// then, and the step.
type crash struct {
	step  string
	state model
}

// recorder keeps a crash after each step of a program. Each step changes
// one thing that a crash keeps whole or not at all.
type recorder struct {
	crashes []crash
}

func (r *recorder) at(step string, m *model) {
	c := *m
	c.active, c.frozen = slices.Clone(m.active), slices.Clone(m.frozen)
	for s := range c.streams {
		c.streams[s].events = slices.Clone(m.streams[s].events)
	}
	r.crashes = append(r.crashes, crash{step: step, state: c})
}

// apply applies the next entry: it appends its event to its stream, and then
// writes its batch to the active memtable.
func (m *model) apply(r *recorder) {
	m.applied++
	s := &m.streams[streamOf(m.applied)]
	s.events = append(s.events, m.applied)
	r.at(fmt.Sprintf("append the event of LSN %d", m.applied), m)
	m.active = append(m.active, m.applied)
	r.at(fmt.Sprintf("write the batch of LSN %d", m.applied), m)
}

// freeze freezes the active memtable, as a write does when the memtable is
// full, or when it holds a delete of a range. It does nothing when a
// memtable waits for its flush, or when the active memtable is empty.
func (m *model) freeze(r *recorder) {
	if m.frozen != nil || len(m.active) == 0 {
		return
	}
	m.frozen, m.active = m.active, nil
	r.at("freeze the active memtable", m)
}

// flush runs the flush step of the frozen memtable: a sync of each stream,
// and then the switch of the manifest. It does nothing when no memtable
// waits for its flush.
func (m *model) flush(r *recorder) {
	if m.frozen == nil {
		return
	}
	if !m.v.noSyncInFlush && !m.v.syncOnlyInCheckpoint {
		m.sync(r)
	}
	m.root = m.frozen[len(m.frozen)-1]
	m.frozen = nil
	r.at(fmt.Sprintf("switch the manifest to LSN %d", m.root), m)
}

// sync syncs each stream.
func (m *model) sync(r *recorder) {
	for s := range m.streams {
		m.streams[s].synced = len(m.streams[s].events)
		r.at(fmt.Sprintf("sync stream %d", s), m)
	}
}

// checkpoint makes a checkpoint at the applied LSN: it flushes until the
// manifest names that LSN, and then the Journal drops the entries up to it.
func (m *model) checkpoint(r *recorder) {
	lsn := m.applied
	if m.v.dropBeforeFlush {
		m.drop(r, lsn)
	}
	if m.v.syncOnlyInCheckpoint {
		m.sync(r)
	}
	for m.root < lsn {
		m.flush(r)
		m.freeze(r)
	}
	m.drop(r, lsn)
}

// drop makes the Journal drop the entries up to lsn.
func (m *model) drop(r *recorder, lsn int) {
	if m.first <= lsn {
		m.first = lsn + 1
		r.at(fmt.Sprintf("drop the entries up to LSN %d", lsn), m)
	}
}

// choice is what the node does after an entry, besides the next apply.
type choice int

const (
	// none does nothing more.
	none choice = iota
	// owner freezes the active memtable, as a full memtable does, and the
	// owner of the KV Store flushes it at once.
	owner
	// freezeOnly freezes the active memtable. The flush waits for a later
	// choice, so entries can come between the freeze and the flush.
	freezeOnly
	// flushOnly flushes the frozen memtable, after entries came since its
	// freeze.
	flushOnly
	// checkpointNow makes a checkpoint.
	checkpointNow
	choices
)

func (c choice) String() string {
	return [...]string{"none", "owner", "freeze", "flush", "checkpoint"}[c]
}

// run runs the program: one entry, and then the choice of the program, for
// each choice. It returns a crash after each step, from the first step on.
func run(v variant, program []choice) []crash {
	m := &model{v: v, first: 1}
	r := &recorder{}
	r.at("start", m)
	for _, c := range program {
		m.apply(r)
		switch c {
		case none:
		case owner:
			m.freeze(r)
			m.flush(r)
		case freezeOnly:
			m.freeze(r)
		case flushOnly:
			m.flush(r)
		case checkpointNow:
			m.checkpoint(r)
		case choices:
			panic("choices is not a choice")
		}
	}
	return r.crashes
}

// keep is what a crash keeps of a stream: the synced events, and kept of the
// events after them. A torn crash also keeps a part of the record after
// those: bytes that are no whole event.
type keep struct {
	kept int
	torn bool
}

// fates returns each fate that a crash can give the stream s.
func fates(s modelStream) []keep {
	var out []keep
	for k := 0; k <= len(s.events)-s.synced; k++ {
		out = append(out, keep{kept: k})
		if s.synced+k < len(s.events) {
			out = append(out, keep{kept: k, torn: true})
		}
	}
	return out
}

// startModel starts a node on what the crash c kept of the streams, by the
// fates f, and reports the first rule that the start breaks, or "".
func startModel(v variant, c model, f [modelStreams]keep) string {
	ends := endsAt(c.root)
	for s := range c.streams {
		have := c.streams[s].synced + f[s].kept
		var events []int
		if v.noCut {
			if f[s].torn {
				// The open of the Stream Store refuses a part of a record.
				return fmt.Sprintf("stream %d ends in a part of a record, and the start did not cut it", s)
			}
			events = c.streams[s].events[:have]
		} else {
			if have < ends[s] {
				return fmt.Sprintf("stream %d has %d events, and the manifest names %d", s, have, ends[s])
			}
			events = c.streams[s].events[:ends[s]]
		}
		want := []int{}
		for i := 1; i <= c.root; i++ {
			if streamOf(i) == s {
				want = append(want, i)
			}
		}
		if !slices.Equal(append([]int{}, events...), want) {
			return fmt.Sprintf("stream %d holds the events of the LSNs %v, and the state at LSN %d holds %v", s, events, c.root, want)
		}
	}
	if c.first > c.root+1 {
		return fmt.Sprintf("the Journal starts at LSN %d, and the state is at LSN %d", c.first, c.root)
	}
	return ""
}

// programs returns every program of n choices.
func programs(n int) [][]choice {
	out := [][]choice{{}}
	for range n {
		var next [][]choice
		for _, p := range out {
			for c := range choices {
				next = append(next, append(slices.Clone(p), c))
			}
		}
		out = next
	}
	return out
}

// check runs every program of n entries with the variant v, crashes it after
// each step with each fate of the streams, and returns a description of the
// first crash whose start breaks a rule, or "". It also returns the number of
// the starts that it checked.
func check(v variant, n int) (string, int) {
	starts := 0
	for _, p := range programs(n) {
		for _, c := range run(v, p) {
			for _, f0 := range fates(c.state.streams[0]) {
				for _, f1 := range fates(c.state.streams[1]) {
					starts++
					if broken := startModel(v, c.state, [modelStreams]keep{f0, f1}); broken != "" {
						return fmt.Sprintf("program %v, crash after %q, fates %+v %+v: %s", p, c.step, f0, f1, broken), starts
					}
				}
			}
		}
	}
	return "", starts
}

// modelEntries is the number of entries of each program of the model.
const modelEntries = 5

func TestTheRootRulesKeepEveryStoreAtOneLSNAfterEveryCrash(t *testing.T) {
	broken, starts := check(variant{}, modelEntries)
	if broken != "" {
		t.Fatal(broken)
	}
	t.Logf("the model checked %d starts", starts)
}

func TestTheRootModelFindsEachBrokenRule(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    variant
	}{
		{"a flush that does not sync the streams first", variant{noSyncInFlush: true}},
		{"a sync before a checkpoint, and not before a flush of the owner", variant{syncOnlyInCheckpoint: true}},
		{"a Journal that drops before the flush", variant{dropBeforeFlush: true}},
		{"a start that does not cut the streams", variant{noCut: true}},
	} {
		t.Run(strings.ReplaceAll(tc.name, " ", "_"), func(t *testing.T) {
			broken, _ := check(tc.v, modelEntries)
			if broken == "" {
				t.Fatalf("the model found no crash that breaks a rule with %s", tc.name)
			}
			t.Logf("the model found: %s", broken)
		})
	}
}
