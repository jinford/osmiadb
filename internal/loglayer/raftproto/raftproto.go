// Package raftproto is a prototype of a Log Layer on Raft. It runs a group of
// Raft nodes in one process, joined by a network in memory. Each node is a
// loglayer.Log.
//
// The cluster moves messages only when a call drives it. Each call that
// changes the state of a node, such as Append or Campaign, delivers the
// messages between the nodes until no node has more work. So a scenario gives
// the same result on every run, and the package starts no goroutine. The
// clock of Raft moves only at Tick. A snapshot takes time to transfer, so the
// network delivers each snapshot at the next Tick.
//
// The storage of a node is a raft.MemoryStorage. It stands for the disk of
// the node: it stays when the node stops, and Restart opens the node on it.
//
// LSNs count only the entries that Append received. The entries that Raft
// adds by itself, the empty entry of a new leader and the changes of the
// members, take a Raft index and no LSN. Each node keeps the LSN of each
// index of its log, and a snapshot of Raft holds the LSN of its index.
package raftproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"sync"

	"go.etcd.io/raft/v3"
	pb "go.etcd.io/raft/v3/raftpb"
	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/loglayer"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// LSN is the LSN of an entry.
type LSN = statemachine.LSN

// tagEntry is the first byte of the Raft data of an entry that Append
// received. The empty entry of a new leader has no data, so the tag tells the
// two apart.
const tagEntry = 1

var (
	// ErrNotLeader is the error of Append on a node that is not the leader.
	// The entry got no LSN.
	ErrNotLeader = errors.New("the node is not the leader, so it takes no entry")
	// ErrLost is in the chain of the error of WaitCommitted when an entry of
	// another leader took the place of the entry in the log. The entry is
	// not committed, and never will be.
	ErrLost = errors.New("an entry of another leader took the place of the entry, so it is not committed")
	// ErrUnknown is in the chain of the error of WaitCommitted when a
	// snapshot from the leader replaced the log before the node learned
	// whether the entry is committed.
	ErrUnknown = errors.New("a snapshot replaced the log before the node learned whether the entry is committed")
)

// Cluster is a group of Raft nodes in one process.
type Cluster struct {
	mu sync.Mutex
	// changed is closed, and replaced by a new channel, after each change.
	changed chan struct{}
	nodes   map[uint64]*Node
	// drop reports whether the network drops m. nil drops nothing.
	drop func(m *pb.Message) bool
	// inflight holds the messages that the network has not delivered.
	inflight []*pb.Message
	// slow holds the snapshots that the network delivers at the next Tick.
	slow []*pb.Message
	// snapshots counts the snapshots that the network delivered.
	snapshots int
	// installed counts the snapshots that the receiving node installed.
	installed int
	// reads counts the requests of ReadLSN.
	reads uint64
}

// NewCluster returns a cluster of the nodes 1 to n, and makes node 1 the
// leader.
func NewCluster(n int) (*Cluster, error) {
	c := &Cluster{changed: make(chan struct{}), nodes: make(map[uint64]*Node)}
	var peers []raft.Peer
	for id := range uint64(n) {
		peers = append(peers, raft.Peer{ID: id + 1})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range peers {
		nd, err := c.openLocked(p.ID, raft.NewMemoryStorage())
		if err != nil {
			return nil, err
		}
		if err := nd.rn.Bootstrap(peers); err != nil {
			return nil, fmt.Errorf("bootstrap node %d: %w", p.ID, err)
		}
	}
	c.pumpLocked()
	if err := c.nodes[1].rn.Campaign(); err != nil {
		return nil, fmt.Errorf("make node 1 the leader: %w", err)
	}
	c.pumpLocked()
	return c, nil
}

// config returns the Raft configuration of the node id.
func config(id uint64, s *raft.MemoryStorage, applied uint64) *raft.Config {
	return &raft.Config{
		ID:              id,
		ElectionTick:    10,
		HeartbeatTick:   1,
		Storage:         s,
		Applied:         applied,
		MaxSizePerMsg:   1 << 20,
		MaxInflightMsgs: 256,
		// A follower that forwards a proposal to the leader cannot tell
		// whether the leader took it. The Log Layer must tell the caller
		// when it did not take an entry, so only the leader takes entries.
		DisableProposalForwarding: true,
		ReadOnlyOption:            raft.ReadOnlySafe,
		Logger:                    &raft.DefaultLogger{Logger: log.New(io.Discard, "", 0)},
	}
}

// openLocked opens the node id on the storage s, and adds it to the
// cluster. c.mu must be held.
func (c *Cluster) openLocked(id uint64, s *raft.MemoryStorage) (*Node, error) {
	snap, err := s.Snapshot()
	if err != nil {
		return nil, err
	}
	rn, err := raft.NewRawNode(config(id, s, snap.GetMetadata().GetIndex()))
	if err != nil {
		return nil, fmt.Errorf("open node %d: %w", id, err)
	}
	nd := &Node{
		c:       c,
		id:      id,
		storage: s,
		rn:      rn,
		mine:    make(map[LSN]*proposal),
		reads:   make(map[string]*readRequest),
	}
	if err := nd.loadSnapshot(snap); err != nil {
		return nil, err
	}
	first, err := s.FirstIndex()
	if err != nil {
		return nil, err
	}
	last, err := s.LastIndex()
	if err != nil {
		return nil, err
	}
	if last >= first {
		ents, err := s.Entries(first, last+1, ^uint64(0))
		if err != nil {
			return nil, err
		}
		nd.indexEntries(ents)
	}
	hs, _, err := s.InitialState()
	if err != nil {
		return nil, err
	}
	nd.commit = hs.GetCommit()
	c.nodes[id] = nd
	return nd, nil
}

// Node returns the node id.
func (c *Cluster) Node(id uint64) *Node {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nodes[id]
}

// Restart opens the node id again on its storage. The node must be closed.
func (c *Cluster) Restart(id uint64) (*Node, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.nodes[id]
	if old == nil || !old.closed {
		return nil, fmt.Errorf("restart node %d: the node is not closed", id)
	}
	nd, err := c.openLocked(id, old.storage)
	if err != nil {
		return nil, err
	}
	c.pumpLocked()
	return nd, nil
}

// AddNode starts the node id with an empty storage, and proposes on the node
// leader the change that adds it as a voter.
func (c *Cluster) AddNode(leader, id uint64) (*Node, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nodes[id] != nil {
		return nil, fmt.Errorf("add node %d: the node exists", id)
	}
	nd, err := c.openLocked(id, raft.NewMemoryStorage())
	if err != nil {
		return nil, err
	}
	cc := &pb.ConfChange{Type: pb.ConfChangeAddNode.Enum(), NodeId: new(id)}
	if err := c.nodes[leader].rn.ProposeConfChange(cc); err != nil {
		return nil, fmt.Errorf("propose the change that adds node %d: %w", id, err)
	}
	c.pumpLocked()
	return nd, nil
}

// Campaign makes the node id start an election, and delivers the messages.
func (c *Cluster) Campaign(id uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.nodes[id].rn.Campaign(); err != nil {
		return fmt.Errorf("start an election on node %d: %w", id, err)
	}
	c.pumpLocked()
	return nil
}

// TransferLeader asks the leader from to pass the leadership to the node to.
func (c *Cluster) TransferLeader(from, to uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nodes[from].rn.TransferLeader(to)
	c.pumpLocked()
}

// Tick moves the clock of Raft on each open node n times, and delivers the
// messages after each tick.
func (c *Cluster) Tick(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for range n {
		snaps := c.slow
		c.slow = nil
		for _, m := range snaps {
			c.deliverLocked(m)
		}
		for _, id := range c.ids() {
			if nd := c.nodes[id]; !nd.closed {
				nd.rn.Tick()
			}
		}
		c.pumpLocked()
	}
}

// SetDrop makes the network drop each message for which drop reports true.
// nil drops nothing.
func (c *Cluster) SetDrop(drop func(from, to uint64, t pb.MessageType) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if drop == nil {
		c.drop = nil
		return
	}
	c.drop = func(m *pb.Message) bool { return drop(m.GetFrom(), m.GetTo(), m.GetType()) }
}

// Isolate makes the network drop each message to or from the nodes ids.
func (c *Cluster) Isolate(ids ...uint64) {
	c.SetDrop(func(from, to uint64, _ pb.MessageType) bool {
		return slices.Contains(ids, from) || slices.Contains(ids, to)
	})
}

// Heal makes the network deliver every message again.
func (c *Cluster) Heal() { c.SetDrop(nil) }

// Snapshots returns the number of snapshots that the network delivered, and
// the number of them that the receiving node installed.
func (c *Cluster) Snapshots() (delivered, installed int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshots, c.installed
}

// Close closes every open node.
func (c *Cluster) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, nd := range c.nodes {
		nd.closed = true
	}
	c.notifyLocked()
}

func (c *Cluster) ids() []uint64 {
	ids := make([]uint64, 0, len(c.nodes))
	for id := range c.nodes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (c *Cluster) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// pumpLocked handles the Ready of each open node and delivers the messages,
// until no node has more work. c.mu must be held.
func (c *Cluster) pumpLocked() {
	for {
		progressed := false
		for _, id := range c.ids() {
			nd := c.nodes[id]
			if !nd.closed && nd.rn.HasReady() {
				nd.handleReady()
				progressed = true
			}
		}
		msgs := c.inflight
		c.inflight = nil
		for _, m := range msgs {
			if m.GetType() == pb.MsgSnap {
				c.slow = append(c.slow, m)
				continue
			}
			c.deliverLocked(m)
			progressed = true
		}
		if !progressed {
			break
		}
	}
	c.notifyLocked()
}

// deliverLocked delivers m, or drops it. c.mu must be held.
func (c *Cluster) deliverLocked(m *pb.Message) {
	from, to := c.nodes[m.GetFrom()], c.nodes[m.GetTo()]
	isSnap := m.GetType() == pb.MsgSnap
	if to == nil || to.closed || (c.drop != nil && c.drop(m)) {
		if isSnap && from != nil && !from.closed {
			from.rn.ReportSnapshot(m.GetTo(), raft.SnapshotFailure)
		}
		return
	}
	// The nodes share no memory, as on a real network.
	m = proto.CloneOf(m)
	// A message that the node refuses, such as one from a node that is not
	// in its configuration, is lost as on a real network.
	if err := to.rn.Step(m); err != nil {
		return
	}
	if isSnap {
		c.snapshots++
		if from != nil && !from.closed {
			from.rn.ReportSnapshot(m.GetTo(), raft.SnapshotFinish)
		}
	}
}

// Node is one node of a Cluster. It is a loglayer.Log. Append takes entries
// only while the node is the leader.
type Node struct {
	c       *Cluster
	id      uint64
	storage *raft.MemoryStorage
	rn      *raft.RawNode
	closed  bool
	running bool

	// snapIndex and snapLSN are the Raft index and the LSN of the snapshot
	// of the storage. snapData is the data of the State Machine in it.
	snapIndex uint64
	snapLSN   LSN
	snapData  []byte
	// slots[i] describes the entry at the Raft index snapIndex+1+i.
	slots []slot
	// commit is the Raft index of the last committed entry that the node
	// knows.
	commit uint64
	// confs holds the configuration after each change of the members that
	// the node applied, in the order of the index.
	confs []confAt
	// mine holds the entries that Append on this node received, by LSN. A
	// later entry with the same LSN takes the place of an earlier one.
	mine  map[LSN]*proposal
	reads map[string]*readRequest
}

var _ loglayer.Log = (*Node)(nil)

// slot is what the node knows of the entry at one Raft index.
type slot struct {
	// lsn is the LSN of this entry when app is true, and otherwise the LSN
	// of the last entry before it that Append received.
	lsn LSN
	app bool
}

type confAt struct {
	index uint64
	cs    *pb.ConfState
}

// proposal is an entry that Append on this node received.
type proposal struct {
	index, term uint64
	state       commitState
}

type commitState int

const (
	pending commitState = iota
	committed
	lost
	unknown
)

type readRequest struct {
	done  bool
	index uint64
}

// ID returns the ID of the node.
func (n *Node) ID() uint64 { return n.id }

// lsnAt returns the LSN at the Raft index i: the LSN of the last entry at i
// or before it that Append received. n.c.mu must be held.
func (n *Node) lsnAt(i uint64) LSN {
	if i <= n.snapIndex {
		return n.snapLSN
	}
	return n.slots[i-n.snapIndex-1].lsn
}

// lastIndex returns the Raft index of the last entry of the log.
func (n *Node) lastIndex() uint64 { return n.snapIndex + uint64(len(n.slots)) }

// indexOf returns the Raft index of the entry at lsn. n.c.mu must be held.
func (n *Node) indexOf(lsn LSN) (uint64, bool) {
	if lsn == n.snapLSN {
		return n.snapIndex, true
	}
	i, found := slices.BinarySearchFunc(n.slots, lsn, func(s slot, lsn LSN) int {
		switch {
		case s.lsn < lsn:
			return -1
		case s.lsn > lsn:
			return 1
		case !s.app:
			// The entries that Append did not receive come after the
			// entry whose LSN they carry.
			return 1
		}
		return 0
	})
	if !found {
		return 0, false
	}
	return n.snapIndex + 1 + uint64(i), true
}

// loadSnapshot makes the snapshot of Raft snap the start of the log.
func (n *Node) loadSnapshot(snap *pb.Snapshot) error {
	n.snapIndex = snap.GetMetadata().GetIndex()
	n.snapLSN, n.snapData = 0, nil
	if data := snap.GetData(); len(data) > 0 {
		if len(data) < 8 {
			return fmt.Errorf("the snapshot at index %d has %d bytes, fewer than the 8 bytes of its LSN", n.snapIndex, len(data))
		}
		n.snapLSN = LSN(binary.BigEndian.Uint64(data))
		n.snapData = bytes.Clone(data[8:])
	}
	n.slots = nil
	n.confs = []confAt{{n.snapIndex, snap.GetMetadata().GetConfState()}}
	return nil
}

// indexEntries records the LSNs of ents. ents follow each other, and the
// first one can take the place of entries of the log.
func (n *Node) indexEntries(ents []*pb.Entry) {
	if len(ents) == 0 {
		return
	}
	first := ents[0].GetIndex()
	n.slots = n.slots[:first-n.snapIndex-1]
	lsn := n.lsnAt(first - 1)
	for _, e := range ents {
		app := e.GetType() == pb.EntryNormal && len(e.GetData()) > 0 && e.GetData()[0] == tagEntry
		if app {
			lsn++
		}
		n.slots = append(n.slots, slot{lsn: lsn, app: app})
	}
}

// handleReady stores what the Ready of the node holds, queues its messages,
// and settles the entries of the node that it decides. n.c.mu must be held.
func (n *Node) handleReady() {
	rd := n.rn.Ready()
	if rd.Snapshot != nil && !raft.IsEmptySnap(rd.Snapshot) {
		if err := n.storage.ApplySnapshot(rd.Snapshot); err != nil {
			panic(fmt.Sprintf("node %d: apply the snapshot of the leader: %v", n.id, err))
		}
		if err := n.loadSnapshot(rd.Snapshot); err != nil {
			panic(fmt.Sprintf("node %d: %v", n.id, err))
		}
		n.c.installed++
		n.commit = max(n.commit, n.snapIndex)
	}
	if len(rd.Entries) > 0 {
		if err := n.storage.Append(rd.Entries); err != nil {
			panic(fmt.Sprintf("node %d: append entries: %v", n.id, err))
		}
		n.indexEntries(rd.Entries)
	}
	if rd.HardState != nil && !raft.IsEmptyHardState(rd.HardState) {
		if err := n.storage.SetHardState(rd.HardState); err != nil {
			panic(fmt.Sprintf("node %d: set the hard state: %v", n.id, err))
		}
		n.commit = rd.HardState.GetCommit()
	}
	for _, e := range rd.CommittedEntries {
		var cc pb.ConfChangeI
		switch e.GetType() {
		case pb.EntryConfChange:
			v1 := &pb.ConfChange{}
			if err := proto.Unmarshal(e.GetData(), v1); err != nil {
				panic(fmt.Sprintf("node %d: decode a change of the members: %v", n.id, err))
			}
			cc = v1
		case pb.EntryConfChangeV2:
			v2 := &pb.ConfChangeV2{}
			if err := proto.Unmarshal(e.GetData(), v2); err != nil {
				panic(fmt.Sprintf("node %d: decode a change of the members: %v", n.id, err))
			}
			cc = v2
		default:
			continue
		}
		n.confs = append(n.confs, confAt{e.GetIndex(), n.rn.ApplyConfChange(cc)})
	}
	for _, rs := range rd.ReadStates {
		if r := n.reads[string(rs.RequestCtx)]; r != nil {
			r.done, r.index = true, rs.Index
		}
	}
	n.c.inflight = append(n.c.inflight, rd.Messages...)
	n.rn.Advance(rd)
	n.settle()
}

// settle decides the state of each pending entry that Append on this node
// received. n.c.mu must be held.
func (n *Node) settle() {
	for _, p := range n.mine {
		if p.state != pending {
			continue
		}
		switch {
		case p.index <= n.snapIndex:
			// A snapshot replaced the entry before the node saw it commit.
			// The snapshot does not say which entry it holds at the index.
			p.state = unknown
		case p.index > n.lastIndex():
			p.state = lost
		default:
			term, err := n.storage.Term(p.index)
			switch {
			case err != nil:
				p.state = unknown
			case term != p.term:
				p.state = lost
			case p.index <= n.commit:
				p.state = committed
			}
		}
	}
}

// Leadership is what a node knows of its leadership.
type Leadership struct {
	// Leader says whether the node takes itself for the leader.
	Leader bool
	// Term is the term of the node.
	Term uint64
	// Ready says whether the first entry of the term of the leader is
	// committed. Every entry before it is committed then too.
	Ready bool
	// ApplyTo is the LSN of the last entry before the first entry of the
	// term. The leader starts the check of commits, and answers reads,
	// after its State Machine applied the entries up to it.
	ApplyTo LSN
}

// Leadership returns what the node knows of its leadership.
func (n *Node) Leadership() Leadership {
	n.c.mu.Lock()
	defer n.c.mu.Unlock()
	st := n.rn.BasicStatus()
	l := Leadership{Leader: st.RaftState == raft.StateLeader, Term: st.GetTerm()}
	if !l.Leader {
		return l
	}
	// The first entry of the term is the empty entry that Raft adds when
	// the node becomes the leader.
	first := n.lastIndex()
	for first > n.snapIndex+1 {
		t, err := n.storage.Term(first - 1)
		if err != nil || t != st.GetTerm() {
			break
		}
		first--
	}
	l.Ready = first <= n.commit
	l.ApplyTo = n.lsnAt(first - 1)
	return l
}

// Append receives the entry, when the node is the leader. It returns
// ErrNotLeader on another node, and the error of Raft when Raft drops the
// entry, such as while the leader passes the leadership to another node.
func (n *Node) Append(ctx context.Context, data []byte) (LSN, error) {
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("append an entry: %w", err)
	}
	n.c.mu.Lock()
	defer n.c.mu.Unlock()
	if n.closed {
		return 0, loglayer.ErrClosed
	}
	if n.rn.BasicStatus().RaftState != raft.StateLeader {
		return 0, ErrNotLeader
	}
	if err := n.rn.Propose(append([]byte{tagEntry}, data...)); err != nil {
		return 0, fmt.Errorf("append an entry: %w", err)
	}
	// Store the entry at once, so that it is the last entry of the log.
	n.handleReady()
	index := n.lastIndex()
	term, err := n.storage.Term(index)
	if err != nil {
		panic(fmt.Sprintf("node %d: the term of the entry that it took: %v", n.id, err))
	}
	lsn := n.lsnAt(index)
	n.mine[lsn] = &proposal{index: index, term: term}
	n.c.pumpLocked()
	return lsn, nil
}

// WaitCommitted waits until the entry at lsn is committed. For an entry that
// Append on this node received, it returns an error with ErrLost when an
// entry of another leader took its place, and with ErrUnknown when the node
// cannot tell. It looks at the state before it looks at ctx.
func (n *Node) WaitCommitted(ctx context.Context, lsn LSN) error {
	n.c.mu.Lock()
	p := n.mine[lsn]
	for {
		if n.closed {
			n.c.mu.Unlock()
			return loglayer.ErrClosed
		}
		switch {
		case p != nil && p.state == committed:
			n.c.mu.Unlock()
			return nil
		case p != nil && p.state == lost:
			n.c.mu.Unlock()
			return fmt.Errorf("wait for the commit of the entry at LSN %d: %w", lsn, ErrLost)
		case p != nil && p.state == unknown:
			n.c.mu.Unlock()
			return fmt.Errorf("wait for the commit of the entry at LSN %d: %w", lsn, ErrUnknown)
		case p == nil && lsn != 0 && lsn <= n.lsnAt(n.commit):
			n.c.mu.Unlock()
			return nil
		case p == nil && (lsn == 0 || lsn > n.lsnAt(n.lastIndex())):
			last := n.lsnAt(n.lastIndex())
			n.c.mu.Unlock()
			return fmt.Errorf("wait for the commit of the entry at LSN %d: no entry has this LSN, and the last LSN is %d", lsn, last)
		}
		changed := n.c.changed
		n.c.mu.Unlock()
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the commit of the entry at LSN %d: %w", lsn, ctx.Err())
		case <-changed:
		}
		n.c.mu.Lock()
	}
}

// CommittedLSN returns the LSN of the last committed entry that the node
// knows.
func (n *Node) CommittedLSN() LSN {
	n.c.mu.Lock()
	defer n.c.mu.Unlock()
	return n.lsnAt(n.commit)
}

// LastLSN returns the LSN of the last entry of the log of the node, committed
// or not.
func (n *Node) LastLSN() LSN {
	n.c.mu.Lock()
	defer n.c.mu.Unlock()
	return n.lsnAt(n.lastIndex())
}

// ReadLSN confirms with a quorum that the node is still the leader, and
// returns the LSN up to which a read must see the entries. It looks at the
// answer before it looks at ctx.
func (n *Node) ReadLSN(ctx context.Context) (LSN, error) {
	n.c.mu.Lock()
	if n.closed {
		n.c.mu.Unlock()
		return 0, loglayer.ErrClosed
	}
	if n.rn.BasicStatus().RaftState != raft.StateLeader {
		n.c.mu.Unlock()
		return 0, ErrNotLeader
	}
	n.c.reads++
	key := fmt.Sprint(n.c.reads)
	r := &readRequest{}
	n.reads[key] = r
	n.rn.ReadIndex([]byte(key))
	n.c.pumpLocked()
	for {
		if r.done {
			lsn := n.lsnAt(r.index)
			n.c.mu.Unlock()
			return lsn, nil
		}
		if n.closed {
			n.c.mu.Unlock()
			return 0, loglayer.ErrClosed
		}
		changed := n.c.changed
		n.c.mu.Unlock()
		select {
		case <-ctx.Done():
			n.c.mu.Lock()
			if !r.done {
				n.c.mu.Unlock()
				return 0, fmt.Errorf("confirm the leadership of node %d: %w", n.id, ctx.Err())
			}
			continue
		case <-changed:
		}
		n.c.mu.Lock()
	}
}

var errRunning = errors.New("the log layer passes entries to a state machine already, and passes them to one state machine at a time")

// Run passes the committed entries to sm. When a snapshot from the leader
// replaces the entries after sm.AppliedLSN(), also while Run runs, Run passes
// the snapshot.
func (n *Node) Run(ctx context.Context, sm loglayer.StateMachine) error {
	n.c.mu.Lock()
	switch {
	case n.closed:
		n.c.mu.Unlock()
		return loglayer.ErrClosed
	case n.running:
		n.c.mu.Unlock()
		return errRunning
	}
	n.running = true
	n.c.mu.Unlock()
	defer func() {
		n.c.mu.Lock()
		n.running = false
		n.c.mu.Unlock()
	}()

	next := sm.AppliedLSN() + 1
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n.c.mu.Lock()
		if n.closed {
			n.c.mu.Unlock()
			return loglayer.ErrClosed
		}
		committed := n.lsnAt(n.commit)
		if next > committed+1 {
			n.c.mu.Unlock()
			return fmt.Errorf("pass entries to the state machine: the state machine applied up to LSN %d, after the last committed LSN %d", next-1, committed)
		}
		if next <= n.snapLSN {
			snap := statemachine.Snapshot{LSN: n.snapLSN, Data: n.snapData}
			n.c.mu.Unlock()
			if err := sm.Restore(snap); err != nil {
				return fmt.Errorf("pass the snapshot at LSN %d to the state machine: %w", snap.LSN, err)
			}
			next = snap.LSN + 1
			continue
		}
		if next > committed {
			changed := n.c.changed
			n.c.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-changed:
			}
			continue
		}
		lo, ok := n.indexOf(next)
		if !ok {
			n.c.mu.Unlock()
			return fmt.Errorf("pass entries to the state machine: the log has no entry at LSN %d", next)
		}
		ents, err := n.storage.Entries(lo, n.commit+1, ^uint64(0))
		n.c.mu.Unlock()
		if err != nil {
			return fmt.Errorf("pass entries to the state machine: read the entries from LSN %d: %w", next, err)
		}
		for _, e := range ents {
			data := e.GetData()
			if e.GetType() != pb.EntryNormal || len(data) == 0 || data[0] != tagEntry {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := sm.Apply(next, data[1:]); err != nil {
				return fmt.Errorf("pass the entry at LSN %d to the state machine: %w", next, err)
			}
			next++
		}
	}
}

// SaveSnapshot keeps s in the storage of the node as a snapshot of Raft, and
// drops the entries up to it. The leader sends this snapshot to a node that
// needs an entry that it dropped.
func (n *Node) SaveSnapshot(s statemachine.Snapshot) error {
	n.c.mu.Lock()
	defer n.c.mu.Unlock()
	switch {
	case n.closed:
		return loglayer.ErrClosed
	case s.LSN <= n.snapLSN:
		return fmt.Errorf("save the snapshot at LSN %d: the log layer keeps a snapshot at LSN %d, and a new snapshot must be after it", s.LSN, n.snapLSN)
	case s.LSN > n.lsnAt(n.commit):
		return fmt.Errorf("save the snapshot at LSN %d: the last committed LSN is %d, and a snapshot cannot be after it", s.LSN, n.lsnAt(n.commit))
	}
	index, ok := n.indexOf(s.LSN)
	if !ok {
		return fmt.Errorf("save the snapshot at LSN %d: the log has no entry at this LSN", s.LSN)
	}
	var cs *pb.ConfState
	for _, c := range n.confs {
		if c.index <= index {
			cs = c.cs
		}
	}
	data := binary.BigEndian.AppendUint64(nil, uint64(s.LSN))
	data = append(data, s.Data...)
	snap, err := n.storage.CreateSnapshot(index, cs, data)
	if err != nil {
		return fmt.Errorf("save the snapshot at LSN %d: %w", s.LSN, err)
	}
	if err := n.storage.Compact(index); err != nil {
		return fmt.Errorf("save the snapshot at LSN %d: drop the entries: %w", s.LSN, err)
	}
	kept := slices.Clone(n.slots[index-n.snapIndex:])
	confs := n.confs
	if err := n.loadSnapshot(snap); err != nil {
		return err
	}
	n.slots = kept
	for _, c := range confs {
		if c.index > index {
			n.confs = append(n.confs, c)
		}
	}
	n.c.notifyLocked()
	return nil
}

// Close stops the node. Its storage stays, for Restart.
func (n *Node) Close() error {
	n.c.mu.Lock()
	defer n.c.mu.Unlock()
	if n.closed {
		return loglayer.ErrClosed
	}
	n.closed = true
	n.c.notifyLocked()
	return nil
}
