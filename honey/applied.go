package honey

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/evrblk/monstera/store"
	"github.com/evrblk/monstera/utils"
)

// appliedIndexTablePrefix is the table prefix byte, following a replica prefix,
// under which AppliedStore keeps its record. Tables of a core use the low
// prefix bytes (0x00 and up), so 0xFF is reserved for honey itself; a core must
// not use it for a table.
const appliedIndexTablePrefix byte = 0xFF

// AppliedStore wraps the Badger store of a persisted core and makes every write
// transaction of an update record the Raft log index of that update.
//
// After a restart Raft replays the committed log from its last snapshot into a
// persisted core, which already holds the effects of most of those entries.
// Monstera skips the replayed entries at or below ApplicationCore.AppliedIndex,
// but that is only correct if the index and the effects of an update become
// durable together. AppliedStore makes that the only way to write: Update takes
// the index, and the index is written in the same Badger transaction as
// everything the update changes, so a crash leaves both or neither.
//
// A core holds an AppliedStore instead of the raw *store.BadgerStore, so that a
// write transaction opened without an index does not compile. Reads use View.
// Operations that are not driven by the Raft log (restoring a snapshot, clearing
// a table, streaming a snapshot out) take the raw store from Store.
type AppliedStore struct {
	store *store.BadgerStore
	key   []byte
}

// NewAppliedStore wraps s for the core that owns replicaPrefix: the record lives
// under that prefix, so every replica keeps its own applied index, and is
// untouched by the core's tables, restores, and clears.
func NewAppliedStore(s *store.BadgerStore, replicaPrefix []byte) *AppliedStore {
	return &AppliedStore{
		store: s,
		key:   utils.ConcatBytes(replicaPrefix, []byte{appliedIndexTablePrefix}, []byte("applied_index")),
	}
}

// Store returns the underlying store, for operations that are not driven by the
// Raft log. Do not open write transactions on it for updates: they would not
// record the log index.
func (a *AppliedStore) Store() *store.BadgerStore {
	return a.store
}

// View starts a read-only transaction. The caller must call Discard when done.
func (a *AppliedStore) View() *store.Txn {
	return a.store.View()
}

// Update starts a read-write transaction for the update at the given Raft log
// index. Committing it also records index, atomically with every other write in
// the transaction. The caller must call Commit or Discard when done.
//
// A transaction that is discarded, or an update that does not open one because
// it changes nothing, records nothing, which is correct: replaying an update
// that changed nothing changes nothing. Index 0 means the core is driven
// without Raft (tests, in-process stubs) and records nothing either.
func (a *AppliedStore) Update(index uint64) *store.Txn {
	txn := a.store.Update()
	if index == 0 {
		return txn
	}

	// A fresh write transaction cannot reject one small key: the only errors are
	// a read-only or discarded transaction, an invalid key, and a transaction
	// that is too big.
	var value [8]byte
	binary.BigEndian.PutUint64(value[:], index)
	if err := txn.Set(a.key, value[:]); err != nil {
		panic(fmt.Sprintf("recording applied index %d: %v", index, err))
	}
	return txn
}

// AppliedIndex returns the log index recorded by the last committed Update, or
// 0 if there is none. It implements monstera.ApplicationCore.AppliedIndex.
func (a *AppliedStore) AppliedIndex() (uint64, error) {
	txn := a.store.View()
	defer txn.Discard()

	value, err := txn.Get(a.key)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if len(value) != 8 {
		return 0, fmt.Errorf("applied index record is %d bytes, want 8", len(value))
	}
	return binary.BigEndian.Uint64(value), nil
}
