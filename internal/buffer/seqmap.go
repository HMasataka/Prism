package buffer

import "sync"

// seqEntry holds one mapping from an original sequence number to a rewritten
// sequence number.
type seqEntry struct {
	original  uint16
	rewritten uint16
	valid     bool
}

// SeqMap is a fixed-size ring table that maps rewritten RTP sequence numbers
// back to their original values. It enables NACK to translate a receiver's
// rewritten sequence number into the original sequence number used by the
// publisher, so the correct packet can be fetched from RTPBuffer.
//
// Entries are stored at slot rewritten % size, mirroring the slot layout of
// RTPBuffer so both tables stay in sync with no extra bookkeeping.
type SeqMap struct {
	mu      sync.RWMutex
	entries []seqEntry
	size    int
}

// NewSeqMap creates a SeqMap with the given number of slots.
// size should match the RTPBuffer size used for the same track.
func NewSeqMap(size int) *SeqMap {
	return &SeqMap{
		entries: make([]seqEntry, size),
		size:    size,
	}
}

// Record saves the mapping from original to rewritten at slot rewritten % size.
func (m *SeqMap) Record(original, rewritten uint16) {
	idx := int(rewritten) % m.size
	m.mu.Lock()
	m.entries[idx] = seqEntry{
		original:  original,
		rewritten: rewritten,
		valid:     true,
	}
	m.mu.Unlock()
}

// OriginalSeqNum returns the original sequence number for the given rewritten
// sequence number, and true. Returns 0, false if the slot is empty or has been
// overwritten by a newer entry.
func (m *SeqMap) OriginalSeqNum(rewritten uint16) (uint16, bool) {
	idx := int(rewritten) % m.size
	m.mu.RLock()
	e := m.entries[idx]
	m.mu.RUnlock()

	if !e.valid || e.rewritten != rewritten {
		return 0, false
	}
	return e.original, true
}
