package honey

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/evrblk/monstera/store"
)

func newAppliedTestStore(t *testing.T) *store.BadgerStore {
	t.Helper()
	s, err := store.NewBadgerInMemoryStore()
	require.NoError(t, err)
	t.Cleanup(s.Close)
	return s
}

func TestAppliedStore_NothingRecordedYet(t *testing.T) {
	a := NewAppliedStore(newAppliedTestStore(t), []byte{0x00, 0x01})

	idx, err := a.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 0, idx)
}

// The index is committed together with the writes of the update, and a later
// update replaces it.
func TestAppliedStore_UpdateRecordsIndexWithTheWrites(t *testing.T) {
	a := NewAppliedStore(newAppliedTestStore(t), []byte{0x00, 0x01})

	txn := a.Update(7)
	require.NoError(t, txn.Set([]byte("row-1"), []byte("v1")))
	require.NoError(t, txn.Commit())

	idx, err := a.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 7, idx)

	txn = a.Update(9)
	require.NoError(t, txn.Set([]byte("row-2"), []byte("v2")))
	require.NoError(t, txn.Commit())

	idx, err = a.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 9, idx)

	view := a.View()
	defer view.Discard()
	v, err := view.Get([]byte("row-1"))
	require.NoError(t, err)
	require.Equal(t, []byte("v1"), v)
}

// A transaction that does not commit leaves neither its writes nor its index:
// the index never gets ahead of the state it describes.
func TestAppliedStore_DiscardedTransactionRecordsNothing(t *testing.T) {
	a := NewAppliedStore(newAppliedTestStore(t), []byte{0x00, 0x01})

	txn := a.Update(5)
	require.NoError(t, txn.Set([]byte("row"), []byte("v")))
	require.NoError(t, txn.Commit())

	txn = a.Update(6)
	require.NoError(t, txn.Set([]byte("row"), []byte("changed")))
	txn.Discard()

	idx, err := a.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 5, idx)

	view := a.View()
	defer view.Discard()
	v, err := view.Get([]byte("row"))
	require.NoError(t, err)
	require.Equal(t, []byte("v"), v)
}

// Index 0 is the "driven without Raft" value: it records nothing and leaves an
// earlier record alone.
func TestAppliedStore_IndexZeroRecordsNothing(t *testing.T) {
	a := NewAppliedStore(newAppliedTestStore(t), []byte{0x00, 0x01})

	txn := a.Update(4)
	require.NoError(t, txn.Commit())

	txn = a.Update(0)
	require.NoError(t, txn.Set([]byte("row"), []byte("v")))
	require.NoError(t, txn.Commit())

	idx, err := a.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 4, idx)
}

// Replicas sharing one store keep separate records.
func TestAppliedStore_PerReplica(t *testing.T) {
	s := newAppliedTestStore(t)
	a := NewAppliedStore(s, []byte{0x00, 0x01})
	b := NewAppliedStore(s, []byte{0x00, 0x02})

	txn := a.Update(10)
	require.NoError(t, txn.Commit())
	txn = b.Update(20)
	require.NoError(t, txn.Commit())

	idxA, err := a.AppliedIndex()
	require.NoError(t, err)
	idxB, err := b.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 10, idxA)
	require.EqualValues(t, 20, idxB)
}

// The record is outside every table: scanning or clearing a table prefix never
// sees it, and it is not a snapshot row.
func TestAppliedStore_RecordIsOutsideTheTables(t *testing.T) {
	s := newAppliedTestStore(t)
	prefix := []byte{0x00, 0x01}
	a := NewAppliedStore(s, prefix)

	txn := a.Update(3)
	require.NoError(t, txn.Set([]byte{0x00, 0x01, 0x01, 'r'}, []byte("v")))
	require.NoError(t, txn.Commit())

	for table := byte(0x00); table < appliedIndexTablePrefix; table += 0x0f {
		require.NoError(t, s.DeletePrefix([]byte{0x00, 0x01, table}))
	}

	idx, err := a.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 3, idx, "clearing tables must not clear the applied index")
}

// The record is durable across a reopen of an on-disk store, together with the
// writes it was committed with.
func TestAppliedStore_SurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := store.NewBadgerStore(store.DefaultOptions(dir))
	require.NoError(t, err)

	a := NewAppliedStore(s, []byte{0x00, 0x01})
	txn := a.Update(42)
	require.NoError(t, txn.Set([]byte("row"), []byte("v")))
	require.NoError(t, txn.Commit())
	s.Close()

	s, err = store.NewBadgerStore(store.DefaultOptions(dir))
	require.NoError(t, err)
	defer s.Close()

	a = NewAppliedStore(s, []byte{0x00, 0x01})
	idx, err := a.AppliedIndex()
	require.NoError(t, err)
	require.EqualValues(t, 42, idx)

	view := a.View()
	defer view.Discard()
	v, err := view.Get([]byte("row"))
	require.NoError(t, err)
	require.Equal(t, []byte("v"), v)
}
