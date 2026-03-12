package buffer

import (
	"sync"

	"github.com/pion/rtp"
)

// RTPBuffer is a fixed-size ring buffer for RTP packets indexed by sequence number.
// Packets are stored at slot pkt.Header.SequenceNumber % size, which provides
// O(1) Store and Get operations without extra bookkeeping.
type RTPBuffer struct {
	mu    sync.RWMutex
	slots []*rtp.Packet
	size  int
}

// NewRTPBuffer creates an RTPBuffer with the given number of slots.
func NewRTPBuffer(size int) *RTPBuffer {
	return &RTPBuffer{
		slots: make([]*rtp.Packet, size),
		size:  size,
	}
}

// Store saves a deep copy of pkt into the ring buffer.
// The slot is determined by pkt.Header.SequenceNumber % size.
// Any previous packet at that slot is overwritten.
func (b *RTPBuffer) Store(pkt *rtp.Packet) {
	idx := int(pkt.Header.SequenceNumber) % b.size

	// Deep copy: copy header and duplicate payload bytes so callers may reuse
	// their buffer after Store returns.
	clone := &rtp.Packet{
		Header:  pkt.Header,
		Payload: make([]byte, len(pkt.Payload)),
	}
	copy(clone.Payload, pkt.Payload)

	b.mu.Lock()
	b.slots[idx] = clone
	b.mu.Unlock()
}

// Get returns the stored packet for seqNum and true, or nil and false if the
// slot is empty or has been overwritten by a newer packet.
func (b *RTPBuffer) Get(seqNum uint16) (*rtp.Packet, bool) {
	idx := int(seqNum) % b.size

	b.mu.RLock()
	pkt := b.slots[idx]
	b.mu.RUnlock()

	if pkt == nil || pkt.Header.SequenceNumber != seqNum {
		return nil, false
	}
	return pkt, true
}

// Size returns the number of slots in the ring buffer.
func (b *RTPBuffer) Size() int {
	return b.size
}

// GetRange returns a slice of packets for the requested sequence numbers.
// Missing or overwritten packets are silently omitted from the result.
func (b *RTPBuffer) GetRange(seqNums []uint16) []*rtp.Packet {
	result := make([]*rtp.Packet, 0, len(seqNums))
	for _, seq := range seqNums {
		if pkt, ok := b.Get(seq); ok {
			result = append(result, pkt)
		}
	}
	return result
}
