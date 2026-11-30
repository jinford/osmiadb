package boundary_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	pb "go.etcd.io/raft/v3/raftpb"

	"github.com/osmiadb/osmia/internal/loglayer/raftproto"
	"github.com/osmiadb/osmia/internal/statemachine"
)

// The tests in this file run only on the prototype on Raft. They cause what
// only a group of nodes has: the transfer and the install of a snapshot, a
// lost proposal, and a change of the leader.

// ended returns a context that has ended. A call with it looks at the state
// once, and does not wait.
func ended(t *testing.T) context.Context {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	return ctx
}

// TestRaftSnapshotToARunningFollower checks that a follower whose State
// Machine runs, and that falls behind the snapshot of the leader, gets the
// snapshot in the middle of its run, in place of the entries that it missed.
func TestRaftSnapshotToARunningFollower(t *testing.T) {
	c := newRaftCluster(t)
	n1, n3 := c.Node(1), c.Node(3)
	r3 := newRecorder(t, n3, 0)
	ru3 := start(t, n3, r3)
	appendCommitted(t, n1, payloads(1, 4)...)
	ru3.wait(t, 4)

	c.Isolate(3)
	appendCommitted(t, n1, payloads(5, 10)...)
	snap := statemachine.Snapshot{LSN: 8, Data: []byte("state at LSN 8")}
	if err := n1.SaveSnapshot(snap); err != nil {
		t.Fatalf("SaveSnapshot: %v", err)
	}
	if got := n3.CommittedLSN(); got != 4 {
		t.Fatalf("CommittedLSN of the isolated follower = %d, want 4", got)
	}

	// The leader learns at the heartbeat that node 3 is behind, and sends
	// the snapshot. The network delivers it at the next tick.
	c.Heal()
	c.Tick(2)
	appendCommitted(t, n1, payload(11))
	ru3.wait(t, 11)
	ru3.stopCanceled(t)
	r3.checkEvents(t, slices.Concat(
		appliedFrom(1, payloads(1, 4)),
		[]event{restored(snap.LSN, snap.Data)},
		appliedFrom(9, payloads(9, 11)),
	))
	if delivered, installed := c.Snapshots(); delivered != 1 || installed != 1 {
		t.Errorf("the network delivered %d snapshots, and node 3 installed %d, want 1 and 1", delivered, installed)
	}
}

// TestRaftSnapshotToANewNode checks that a node that joins after the leader
// dropped entries gets a snapshot, and the entries after it. Raft installs a
// snapshot only when the node is in the members of the snapshot. So the
// snapshot that the leader kept from before the node joined does not serve,
// and the node waits until the State Machine of the leader saves a later one.
func TestRaftSnapshotToANewNode(t *testing.T) {
	c := newRaftCluster(t)
	n1 := c.Node(1)
	appendCommitted(t, n1, payloads(1, 10)...)
	early := statemachine.Snapshot{LSN: 8, Data: []byte("state at LSN 8")}
	if err := n1.SaveSnapshot(early); err != nil {
		t.Fatalf("SaveSnapshot at LSN 8: %v", err)
	}

	n4, err := c.AddNode(1, 4)
	if err != nil {
		t.Fatal(err)
	}
	// The change of the members takes a Raft index and no LSN.
	appendCommitted(t, n1, payload(11))
	// The leader sends the snapshot again after each refusal. Each tick
	// delivers one.
	c.Tick(5)
	if delivered, installed := c.Snapshots(); delivered != 5 || installed != 0 {
		t.Fatalf("the network delivered %d snapshots, and node 4 installed %d, want 5 and 0", delivered, installed)
	}
	if got := n4.LastLSN(); got != 0 {
		t.Fatalf("the new node has the entries up to LSN %d after the snapshot from before it joined, want none", got)
	}

	late := statemachine.Snapshot{LSN: 11, Data: []byte("state at LSN 11")}
	if err := n1.SaveSnapshot(late); err != nil {
		t.Fatalf("SaveSnapshot at LSN 11: %v", err)
	}
	// The first tick delivers the snapshot that the leader sent before, and
	// node 4 refuses it. The leader then sends the new one.
	c.Tick(2)
	if delivered, installed := c.Snapshots(); delivered != 7 || installed != 1 {
		t.Fatalf("the network delivered %d snapshots, and node 4 installed %d, want 7 and 1", delivered, installed)
	}
	r4 := newRecorder(t, n4, 0)
	ru4 := start(t, n4, r4)
	appendCommitted(t, n1, payload(12))
	ru4.wait(t, 12)
	ru4.stopCanceled(t)
	r4.checkEvents(t, []event{restored(late.LSN, late.Data), applied(12, payload(12))})
}

// TestRaftLostProposal checks an entry that the old leader received and that
// a new leader replaced. The old leader cannot tell the result until it
// hears from the new leader. Then it knows that the entry is lost, although
// an entry at the same LSN is committed.
func TestRaftLostProposal(t *testing.T) {
	c := newRaftCluster(t)
	n1, n2 := c.Node(1), c.Node(2)
	appendCommitted(t, n1, payloads(1, 4)...)

	c.Isolate(1)
	x := []byte("entry of the old leader")
	if got := mustAppend(t, n1, x); got != 5 {
		t.Fatalf("Append on the isolated leader returned LSN %d, want 5", got)
	}
	if err := n1.WaitCommitted(ended(t), 5); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitCommitted(5) on the isolated leader = %v, want a wait that ends with its context", err)
	}

	if err := c.Campaign(2); err != nil {
		t.Fatal(err)
	}
	z := []byte("entry of the new leader")
	if got := mustAppend(t, n2, z); got != 5 {
		t.Fatalf("Append on the new leader returned LSN %d, want 5", got)
	}
	if err := n2.WaitCommitted(t.Context(), 5); err != nil {
		t.Fatalf("WaitCommitted(5) on the new leader: %v", err)
	}

	// The old leader still takes itself for the leader, and its committed
	// LSN does not have the entry of the new leader. A read at this LSN
	// misses a committed entry. Only a confirmation with a quorum finds
	// that the node is no longer the leader.
	if l := n1.Leadership(); !l.Leader {
		t.Fatalf("the isolated old leader knows that it lost the leadership: %+v", l)
	}
	if got := n1.CommittedLSN(); got != 4 {
		t.Fatalf("CommittedLSN on the isolated old leader = %d, want 4", got)
	}
	if lsn, err := n1.ReadLSN(ended(t)); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadLSN on the isolated old leader = %d, %v, want no confirmation", lsn, err)
	}
	if lsn, err := n2.ReadLSN(t.Context()); err != nil || lsn != 5 {
		t.Fatalf("ReadLSN on the new leader = %d, %v, want 5", lsn, err)
	}

	c.Heal()
	c.Tick(1)
	if l := n1.Leadership(); l.Leader {
		t.Fatalf("the old leader takes itself for the leader after it heard from the new leader: %+v", l)
	}
	if err := n1.WaitCommitted(t.Context(), 5); !errors.Is(err, raftproto.ErrLost) {
		t.Fatalf("WaitCommitted(5) on the old leader = %v, want ErrLost", err)
	}
	// The LSN alone does not show the loss: the old leader now has a
	// committed entry at LSN 5, the one of the new leader.
	if got := n1.CommittedLSN(); got != 5 {
		t.Fatalf("CommittedLSN on the old leader = %d, want 5", got)
	}
	if _, err := n1.Append(t.Context(), payload(6)); !errors.Is(err, raftproto.ErrNotLeader) {
		t.Fatalf("Append on the old leader = %v, want ErrNotLeader", err)
	}
	r1 := newRecorder(t, n1, 0)
	ru1 := start(t, n1, r1)
	ru1.wait(t, 5)
	ru1.stopCanceled(t)
	r1.checkEvents(t, slices.Concat(appliedFrom(1, payloads(1, 4)), []event{applied(5, z)}))
}

// TestRaftOneLSNForTwoEntries checks that one node can give one LSN to two
// entries. Its first entry at the LSN is lost when it loses the leadership.
// When it is the leader again, its next entry gets the same LSN. WaitCommitted
// names the entry by the LSN only, so a wait that starts after the second
// entry reports the commit of the second entry.
func TestRaftOneLSNForTwoEntries(t *testing.T) {
	c := newRaftCluster(t)
	n1 := c.Node(1)
	appendCommitted(t, n1, payloads(1, 4)...)

	c.Isolate(1)
	x := []byte("first entry at LSN 5")
	if got := mustAppend(t, n1, x); got != 5 {
		t.Fatalf("Append of the first entry returned LSN %d, want 5", got)
	}
	// Node 2 becomes the leader, and commits only its empty entry.
	if err := c.Campaign(2); err != nil {
		t.Fatal(err)
	}
	c.Heal()
	c.Tick(1)
	if got := n1.LastLSN(); got != 4 {
		t.Fatalf("the log of node 1 ends at LSN %d after the new leader replaced its entry, want 4", got)
	}

	if err := c.Campaign(1); err != nil {
		t.Fatal(err)
	}
	w := []byte("second entry at LSN 5")
	if got := mustAppend(t, n1, w); got != 5 {
		t.Fatalf("Append of the second entry returned LSN %d, want 5", got)
	}
	// The caller of the first entry waits only now. It gets nil, the commit
	// of the second entry.
	if err := n1.WaitCommitted(t.Context(), 5); err != nil {
		t.Fatalf("WaitCommitted(5) = %v, want nil", err)
	}
	r := newRecorder(t, n1, 0)
	ru := start(t, n1, r)
	ru.wait(t, 5)
	ru.stopCanceled(t)
	r.checkEvents(t, slices.Concat(appliedFrom(1, payloads(1, 4)), []event{applied(5, w)}))
}

// TestRaftNewLeaderWithAnEntryOfTheOldLeader checks a new leader whose log
// has an entry of the old leader that is not committed. Raft makes the node
// the leader before that entry commits. The entry commits with the first
// entry of the new leader, the empty entry of Raft, which has no LSN.
func TestRaftNewLeaderWithAnEntryOfTheOldLeader(t *testing.T) {
	c := newRaftCluster(t)
	n1, n2 := c.Node(1), c.Node(2)
	appendCommitted(t, n1, payloads(1, 4)...)

	// Node 2 gets the entry, and node 1 does not hear back from it.
	c.SetDrop(func(from, to uint64, _ pb.MessageType) bool {
		return (from == 1 && to == 3) || (from == 2 && to == 1)
	})
	x := []byte("entry of the old leader")
	if got := mustAppend(t, n1, x); got != 5 {
		t.Fatalf("Append on the old leader returned LSN %d, want 5", got)
	}
	if got := n2.LastLSN(); got != 5 {
		t.Fatalf("the log of node 2 ends at LSN %d, want 5", got)
	}

	// Node 2 wins the election with the vote of node 3, and its entries do
	// not reach node 3 yet.
	c.SetDrop(func(from, to uint64, t pb.MessageType) bool {
		return from == 1 || to == 1 || (from == 2 && to == 3 && t == pb.MsgApp)
	})
	if err := c.Campaign(2); err != nil {
		t.Fatal(err)
	}
	l := n2.Leadership()
	if !l.Leader || l.Ready || l.ApplyTo != 5 {
		t.Fatalf("Leadership of node 2 = %+v, want a leader that is not ready, with the entries up to LSN 5 to apply", l)
	}
	// A leader that starts the check of commits now has the state at LSN 4,
	// and misses the writes of the entry at LSN 5, which commits before any
	// entry that it takes.
	if got := n2.CommittedLSN(); got != 4 {
		t.Fatalf("CommittedLSN on node 2 = %d, want 4", got)
	}

	c.SetDrop(func(from, to uint64, _ pb.MessageType) bool { return from == 1 || to == 1 })
	c.Tick(1)
	l = n2.Leadership()
	if !l.Leader || !l.Ready || l.ApplyTo != 5 {
		t.Fatalf("Leadership of node 2 = %+v, want a ready leader, with the entries up to LSN 5 to apply", l)
	}
	if got := n2.CommittedLSN(); got != 5 {
		t.Fatalf("CommittedLSN on node 2 = %d, want 5", got)
	}

	// The old leader learns the commit of its entry from the new leader.
	c.Heal()
	c.Tick(1)
	if err := n1.WaitCommitted(t.Context(), 5); err != nil {
		t.Fatalf("WaitCommitted(5) on the old leader: %v", err)
	}
	r2 := newRecorder(t, n2, 0)
	ru2 := start(t, n2, r2)
	ru2.wait(t, 5)
	ru2.stopCanceled(t)
	r2.checkEvents(t, slices.Concat(appliedFrom(1, payloads(1, 4)), []event{applied(5, x)}))
}

// TestRaftLeaderTransfer checks the transfer of the leadership. While the
// leader waits for the new leader to catch up, Raft drops each proposal. Such
// an entry gets no LSN, so the next entry gets its LSN.
func TestRaftLeaderTransfer(t *testing.T) {
	c := newRaftCluster(t)
	n1, n2 := c.Node(1), c.Node(2)
	appendCommitted(t, n1, payloads(1, 2)...)

	c.Isolate(2)
	appendCommitted(t, n1, payload(3))
	c.TransferLeader(1, 2)
	if lsn, err := n1.Append(t.Context(), []byte("dropped")); err == nil || errors.Is(err, raftproto.ErrNotLeader) {
		t.Fatalf("Append during the transfer = %d, %v, want the error of a dropped proposal", lsn, err)
	}

	c.Heal()
	c.Tick(1)
	if l := n2.Leadership(); !l.Leader || !l.Ready || l.ApplyTo != 3 {
		t.Fatalf("Leadership of node 2 after the transfer = %+v, want a ready leader, with the entries up to LSN 3 to apply", l)
	}
	if _, err := n1.Append(t.Context(), payload(4)); !errors.Is(err, raftproto.ErrNotLeader) {
		t.Fatalf("Append on the old leader = %v, want ErrNotLeader", err)
	}
	if got := mustAppend(t, n2, payload(4)); got != 4 {
		t.Fatalf("Append on the new leader returned LSN %d, want 4", got)
	}
	if err := n2.WaitCommitted(t.Context(), 4); err != nil {
		t.Fatalf("WaitCommitted(4): %v", err)
	}
	r1 := newRecorder(t, n1, 0)
	ru1 := start(t, n1, r1)
	ru1.wait(t, 4)
	ru1.stopCanceled(t)
	r1.checkEvents(t, appliedFrom(1, payloads(1, 4)))
}
