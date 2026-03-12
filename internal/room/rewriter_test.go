package room

import (
	"testing"

	"github.com/pion/rtp"
)

func newPacket(seqNum uint16, ts uint32, payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			SequenceNumber: seqNum,
			Timestamp:      ts,
		},
		Payload: payload,
	}
}

// TestRewriterSeqNum verifies that SequenceNumbers are assigned starting from
// initialSeqNum and increment by 1 for each subsequent packet.
func TestRewriterSeqNum(t *testing.T) {
	r := NewRewriter(10)

	pkt0 := newPacket(100, 1000, []byte{0x01})
	pkt1 := newPacket(200, 2000, []byte{0x02})
	pkt2 := newPacket(300, 3000, []byte{0x03})

	r.Rewrite(pkt0)
	r.Rewrite(pkt1)
	r.Rewrite(pkt2)

	if pkt0.Header.SequenceNumber != 10 {
		t.Errorf("expected seq 10, got %d", pkt0.Header.SequenceNumber)
	}
	if pkt1.Header.SequenceNumber != 11 {
		t.Errorf("expected seq 11, got %d", pkt1.Header.SequenceNumber)
	}
	if pkt2.Header.SequenceNumber != 12 {
		t.Errorf("expected seq 12, got %d", pkt2.Header.SequenceNumber)
	}
}

// TestRewriterTimestamp verifies that the first packet's Timestamp is used as
// the baseline and subsequent packets are expressed as offsets from it.
func TestRewriterTimestamp(t *testing.T) {
	r := NewRewriter(0)

	pkt0 := newPacket(0, 5000, nil)
	pkt1 := newPacket(1, 5900, nil)
	pkt2 := newPacket(2, 6800, nil)

	r.Rewrite(pkt0)
	r.Rewrite(pkt1)
	r.Rewrite(pkt2)

	// tsOffset is 0 by default, so timestamps should be relative to firstTS=5000.
	if pkt0.Header.Timestamp != 0 {
		t.Errorf("expected ts 0, got %d", pkt0.Header.Timestamp)
	}
	if pkt1.Header.Timestamp != 900 {
		t.Errorf("expected ts 900, got %d", pkt1.Header.Timestamp)
	}
	if pkt2.Header.Timestamp != 1800 {
		t.Errorf("expected ts 1800, got %d", pkt2.Header.Timestamp)
	}
}

// TestRewriterPayloadUnchanged verifies that the payload bytes are not modified.
func TestRewriterPayloadUnchanged(t *testing.T) {
	r := NewRewriter(0)
	original := []byte{0xDE, 0xAD, 0xBE, 0xEF}
	pkt := newPacket(0, 1000, original)

	r.Rewrite(pkt)

	if len(pkt.Payload) != len(original) {
		t.Fatalf("payload length changed: expected %d, got %d", len(original), len(pkt.Payload))
	}
	for i, b := range original {
		if pkt.Payload[i] != b {
			t.Errorf("payload[%d] changed: expected 0x%02X, got 0x%02X", i, b, pkt.Payload[i])
		}
	}
}

// TestRewriterSeqNumWrapAround verifies that the uint16 SequenceNumber wraps
// around correctly from 65535 to 0.
func TestRewriterSeqNumWrapAround(t *testing.T) {
	r := NewRewriter(65533)

	expected := []uint16{65533, 65534, 65535, 0, 1}
	for i, want := range expected {
		pkt := newPacket(0, uint32(i*1000), nil)
		r.Rewrite(pkt)
		if pkt.Header.SequenceNumber != want {
			t.Errorf("packet %d: expected seq %d, got %d", i, want, pkt.Header.SequenceNumber)
		}
	}
}

// TestRewriterMinimalPacket verifies that a packet with an empty payload is
// handled without errors.
func TestRewriterMinimalPacket(t *testing.T) {
	r := NewRewriter(0)
	pkt := newPacket(0, 1000, []byte{})

	r.Rewrite(pkt)

	if pkt.Header.SequenceNumber != 0 {
		t.Errorf("expected seq 0, got %d", pkt.Header.SequenceNumber)
	}
	if pkt.Header.Timestamp != 0 {
		t.Errorf("expected ts 0, got %d", pkt.Header.Timestamp)
	}
	if len(pkt.Payload) != 0 {
		t.Errorf("expected empty payload, got len %d", len(pkt.Payload))
	}
}
