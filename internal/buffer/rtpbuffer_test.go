package buffer

import (
	"testing"

	"github.com/pion/rtp"
)

func makePacket(seq uint16, payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header:  rtp.Header{SequenceNumber: seq},
		Payload: payload,
	}
}

func TestRTPBuffer_StoreAndGet(t *testing.T) {
	b := NewRTPBuffer(512)
	pkt := makePacket(100, []byte{1, 2, 3})
	b.Store(pkt)

	got, ok := b.Get(100)
	if !ok {
		t.Fatal("expected packet to be found")
	}
	if got.Header.SequenceNumber != 100 {
		t.Fatalf("expected seq 100, got %d", got.Header.SequenceNumber)
	}
	if len(got.Payload) != 3 || got.Payload[0] != 1 {
		t.Fatal("payload mismatch")
	}
}

func TestRTPBuffer_DeepCopy(t *testing.T) {
	b := NewRTPBuffer(512)
	payload := []byte{10, 20, 30}
	pkt := makePacket(200, payload)
	b.Store(pkt)

	// Mutate the original payload after storing.
	payload[0] = 99

	got, ok := b.Get(200)
	if !ok {
		t.Fatal("expected packet to be found")
	}
	if got.Payload[0] == 99 {
		t.Fatal("Store must deep copy payload; mutation of original affected stored packet")
	}
}

func TestRTPBuffer_MissReturnsNotFound(t *testing.T) {
	b := NewRTPBuffer(512)
	_, ok := b.Get(42)
	if ok {
		t.Fatal("expected not found for empty slot")
	}
}

func TestRTPBuffer_WrapAround(t *testing.T) {
	b := NewRTPBuffer(512)

	// Store packet at sequence 65535 (max uint16).
	b.Store(makePacket(65535, []byte{0xFF}))
	got, ok := b.Get(65535)
	if !ok {
		t.Fatal("expected packet 65535")
	}
	if got.Header.SequenceNumber != 65535 {
		t.Fatalf("expected 65535, got %d", got.Header.SequenceNumber)
	}

	// Store packet at sequence 0 (wrap).
	b.Store(makePacket(0, []byte{0x00}))
	got, ok = b.Get(0)
	if !ok {
		t.Fatal("expected packet 0 after wrap")
	}
	if got.Header.SequenceNumber != 0 {
		t.Fatalf("expected 0, got %d", got.Header.SequenceNumber)
	}
}

func TestRTPBuffer_OverwrittenSlotReturnsFalse(t *testing.T) {
	// Use a small buffer so wrapping happens quickly.
	b := NewRTPBuffer(4)

	// Store seq=0 at slot 0.
	b.Store(makePacket(0, []byte{1}))
	// Store seq=4 which also maps to slot 0 (4 % 4 == 0), overwriting seq=0.
	b.Store(makePacket(4, []byte{2}))

	_, ok := b.Get(0)
	if ok {
		t.Fatal("expected seq=0 to be gone after overwrite by seq=4")
	}

	got, ok := b.Get(4)
	if !ok {
		t.Fatal("expected seq=4 to be found")
	}
	if got.Header.SequenceNumber != 4 {
		t.Fatalf("expected seq=4, got %d", got.Header.SequenceNumber)
	}
}

func TestRTPBuffer_GetRange(t *testing.T) {
	b := NewRTPBuffer(512)
	for seq := uint16(10); seq <= 15; seq++ {
		b.Store(makePacket(seq, []byte{byte(seq)}))
	}

	pkts := b.GetRange([]uint16{10, 12, 14, 99})
	if len(pkts) != 3 {
		t.Fatalf("expected 3 packets, got %d", len(pkts))
	}
}
