package buffer

import (
	"testing"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func TestNACKHandler_BasicRetransmit(t *testing.T) {
	buf := NewRTPBuffer(512)
	seqMap := NewSeqMap(512)

	// Store a packet with original seq=10.
	pkt := &rtp.Packet{
		Header:  rtp.Header{SequenceNumber: 10},
		Payload: []byte{1, 2, 3},
	}
	buf.Store(pkt)

	// Record mapping: original=10, rewritten=50.
	seqMap.Record(10, 50)

	handler := NewNACKHandler(buf, seqMap, 1000)

	var sent []*rtp.Packet
	writeRTP := func(p *rtp.Packet) error {
		sent = append(sent, p)
		return nil
	}

	nack := &rtcp.TransportLayerNack{
		Nacks: []rtcp.NackPair{{PacketID: 50}},
	}
	retransmitted := handler.HandleNACK(nack, writeRTP)

	if retransmitted != 1 {
		t.Fatalf("expected 1 retransmission, got %d", retransmitted)
	}
	if len(sent) != 1 {
		t.Fatalf("expected 1 sent packet, got %d", len(sent))
	}
	if sent[0].Header.SequenceNumber != 50 {
		t.Fatalf("expected rewritten seq=50, got %d", sent[0].Header.SequenceNumber)
	}
}

func TestNACKHandler_MissingPacketSkipped(t *testing.T) {
	buf := NewRTPBuffer(512)
	seqMap := NewSeqMap(512)

	// Record mapping but do NOT store the packet in the buffer.
	seqMap.Record(10, 50)

	handler := NewNACKHandler(buf, seqMap, 1000)

	var sent []*rtp.Packet
	writeRTP := func(p *rtp.Packet) error {
		sent = append(sent, p)
		return nil
	}

	nack := &rtcp.TransportLayerNack{
		Nacks: []rtcp.NackPair{{PacketID: 50}},
	}
	retransmitted := handler.HandleNACK(nack, writeRTP)

	if retransmitted != 0 {
		t.Fatalf("expected 0 retransmissions, got %d", retransmitted)
	}
	if len(sent) != 0 {
		t.Fatalf("expected 0 sent packets, got %d", len(sent))
	}
}

func TestNACKHandler_UnknownSeqMapSkipped(t *testing.T) {
	buf := NewRTPBuffer(512)
	seqMap := NewSeqMap(512)

	// No SeqMap entry for rewritten seq=50.
	handler := NewNACKHandler(buf, seqMap, 1000)

	var sent []*rtp.Packet
	writeRTP := func(p *rtp.Packet) error {
		sent = append(sent, p)
		return nil
	}

	nack := &rtcp.TransportLayerNack{
		Nacks: []rtcp.NackPair{{PacketID: 50}},
	}
	retransmitted := handler.HandleNACK(nack, writeRTP)

	if retransmitted != 0 {
		t.Fatalf("expected 0 retransmissions, got %d", retransmitted)
	}
}

func TestNACKHandler_RateLimit(t *testing.T) {
	buf := NewRTPBuffer(512)
	seqMap := NewSeqMap(512)

	// Store 10 packets with original seq and record mappings.
	for i := uint16(0); i < 10; i++ {
		pkt := &rtp.Packet{
			Header:  rtp.Header{SequenceNumber: i},
			Payload: []byte{byte(i)},
		}
		buf.Store(pkt)
		seqMap.Record(i, i+100)
	}

	// Rate limit of 3 per second with burst of 3.
	handler := NewNACKHandler(buf, seqMap, 3)

	var sent []*rtp.Packet
	writeRTP := func(p *rtp.Packet) error {
		sent = append(sent, p)
		return nil
	}

	// Build a NACK for 10 consecutive packets.
	pairs := make([]rtcp.NackPair, 10)
	for i := 0; i < 10; i++ {
		pairs[i] = rtcp.NackPair{PacketID: uint16(100 + i)}
	}
	nack := &rtcp.TransportLayerNack{Nacks: pairs}

	retransmitted := handler.HandleNACK(nack, writeRTP)

	// With burst=3, only 3 should be allowed.
	if retransmitted > 3 {
		t.Fatalf("rate limiter should restrict to 3, got %d", retransmitted)
	}
}
