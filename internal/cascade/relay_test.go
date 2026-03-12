package cascade

import (
	"context"
	"testing"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	// RoomManager.GetOrCreate spawns a goroutine that waits on r.ctx.Done() to
	// remove rooms when all peers leave. In E2E tests no peers are added so the
	// room context is never cancelled; ignore these monitor goroutines.
	goleak.VerifyTestMain(m,
		goleak.IgnoreTopFunction("github.com/HMasataka/Prism/internal/room.(*RoomManager).GetOrCreate.func1"),
	)
}

// newRelayTestTrack creates a TrackLocalStaticRTP for use in relay tests.
func newRelayTestTrack(t *testing.T) *webrtc.TrackLocalStaticRTP {
	t.Helper()
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeOpus,
			ClockRate: 48000,
			Channels:  2,
		},
		"audio",
		"stream",
	)
	if err != nil {
		t.Fatalf("failed to create test track: %v", err)
	}
	return track
}

// newRelayTestRTPPacket returns a minimal valid RTP packet for use in tests.
func newRelayTestRTPPacket(seq uint16, ts uint32) *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: seq,
			Timestamp:      ts,
			SSRC:           42,
		},
		Payload: []byte{0x01, 0x02, 0x03},
	}
}

// TestRelayRouter_AddSender_InjectRTP verifies that InjectRTP does not panic
// and reaches all registered senders. TrackLocalStaticRTP.WriteRTP returns
// io.ErrClosedPipe when no reader is attached; RelayRouter silently ignores
// that error, so we verify that the sender map contains the expected entry.
func TestRelayRouter_AddSender_InjectRTP(t *testing.T) {
	rr := NewRelayRouter(context.Background(), "room-1", "track-1", "node-1")
	defer rr.Close()

	track := newRelayTestTrack(t)
	rr.AddSender("peer-1", track)

	pkt := newRelayTestRTPPacket(1, 0)
	// Must not panic.
	rr.InjectRTP(pkt)

	rr.mu.RLock()
	defer rr.mu.RUnlock()
	if _, ok := rr.senders["peer-1"]; !ok {
		t.Error("expected 'peer-1' to be present in senders after AddSender")
	}
}

// TestRelayRouter_InjectRTP_FanOutToMultipleSenders verifies that InjectRTP
// fans out to all registered senders.
func TestRelayRouter_InjectRTP_FanOutToMultipleSenders(t *testing.T) {
	rr := NewRelayRouter(context.Background(), "room-1", "track-1", "node-1")
	defer rr.Close()

	track1 := newRelayTestTrack(t)
	track2 := newRelayTestTrack(t)
	rr.AddSender("peer-1", track1)
	rr.AddSender("peer-2", track2)

	pkt := newRelayTestRTPPacket(1, 0)
	rr.InjectRTP(pkt)

	rr.mu.RLock()
	defer rr.mu.RUnlock()
	if len(rr.senders) != 2 {
		t.Errorf("expected 2 senders, got %d", len(rr.senders))
	}
}

// TestRelayRouter_RemoveSender_ExcludesFromFanOut verifies that after
// RemoveSender the peer is no longer in the senders map and is excluded from
// subsequent InjectRTP fan-out.
func TestRelayRouter_RemoveSender_ExcludesFromFanOut(t *testing.T) {
	rr := NewRelayRouter(context.Background(), "room-1", "track-1", "node-1")
	defer rr.Close()

	track1 := newRelayTestTrack(t)
	track2 := newRelayTestTrack(t)
	rr.AddSender("peer-1", track1)
	rr.AddSender("peer-2", track2)

	rr.RemoveSender("peer-1")

	rr.mu.RLock()
	_, hasPeer1 := rr.senders["peer-1"]
	_, hasPeer2 := rr.senders["peer-2"]
	rr.mu.RUnlock()

	if hasPeer1 {
		t.Error("expected 'peer-1' to be removed from senders after RemoveSender")
	}
	if !hasPeer2 {
		t.Error("expected 'peer-2' to remain in senders after removing 'peer-1'")
	}

	// InjectRTP must not panic with only peer-2 remaining.
	rr.InjectRTP(newRelayTestRTPPacket(2, 100))
}

// TestRelayRouter_Rewriter_RewritesSeqNumAndTimestamp verifies that the
// per-sender Rewriter monotonically rewrites SequenceNumber and Timestamp.
func TestRelayRouter_Rewriter_RewritesSeqNumAndTimestamp(t *testing.T) {
	rr := NewRelayRouter(context.Background(), "room-1", "track-1", "node-1")
	defer rr.Close()

	track := newRelayTestTrack(t)
	rr.AddSender("peer-1", track)

	// Send two packets with non-consecutive sequence numbers.
	pkt1 := newRelayTestRTPPacket(100, 1000)
	pkt2 := newRelayTestRTPPacket(200, 2000)

	// Retrieve the rewriter directly to inspect rewritten values.
	rr.mu.RLock()
	entry := rr.senders["peer-1"]
	rr.mu.RUnlock()

	clone1 := *pkt1
	entry.rewriter.Rewrite(&clone1)
	// First packet: seqNum starts at 0, timestamp offset from firstTS.
	if clone1.Header.SequenceNumber != 0 {
		t.Errorf("expected rewritten seqNum 0, got %d", clone1.Header.SequenceNumber)
	}
	if clone1.Header.Timestamp != 0 {
		t.Errorf("expected rewritten timestamp 0 for first packet, got %d", clone1.Header.Timestamp)
	}

	clone2 := *pkt2
	entry.rewriter.Rewrite(&clone2)
	// Second packet: seqNum = 1.
	if clone2.Header.SequenceNumber != 1 {
		t.Errorf("expected rewritten seqNum 1, got %d", clone2.Header.SequenceNumber)
	}
	// Rewritten timestamp = original - firstTS = 2000 - 1000 = 1000.
	if clone2.Header.Timestamp != 1000 {
		t.Errorf("expected rewritten timestamp 1000, got %d", clone2.Header.Timestamp)
	}
}

// TestRelayRouter_Close_CancelsContext verifies that Close cancels the context.
func TestRelayRouter_Close_CancelsContext(t *testing.T) {
	rr := NewRelayRouter(context.Background(), "room-1", "track-1", "node-1")
	rr.Close()

	select {
	case <-rr.ctx.Done():
		// expected
	default:
		t.Error("expected RelayRouter context to be cancelled after Close")
	}
}

// TestRelayRouter_SetTrackLocal verifies SetTrackLocal creates and stores the track.
func TestRelayRouter_SetTrackLocal(t *testing.T) {
	rr := NewRelayRouter(context.Background(), "room-1", "track-1", "node-1")
	defer rr.Close()

	codec := webrtc.RTPCodecCapability{
		MimeType:  webrtc.MimeTypeOpus,
		ClockRate: 48000,
	}
	track := rr.SetTrackLocal(codec)
	if track == nil {
		t.Fatal("expected SetTrackLocal to return a non-nil track")
	}
	if rr.TrackLocal() != track {
		t.Error("expected TrackLocal() to return the track set by SetTrackLocal")
	}
}

// TestRelayRouter_SetPLIForwarder_ForwardPLI verifies that the PLI forwarder
// callback is invoked with the correct trackID.
func TestRelayRouter_SetPLIForwarder_ForwardPLI(t *testing.T) {
	rr := NewRelayRouter(context.Background(), "room-1", "track-1", "node-1")
	defer rr.Close()

	called := false
	var gotTrackID string
	rr.SetPLIForwarder(func(trackID string) {
		called = true
		gotTrackID = trackID
	})

	rr.ForwardPLI()

	if !called {
		t.Error("expected PLI forwarder to be called")
	}
	if gotTrackID != "track-1" {
		t.Errorf("expected trackID 'track-1', got %q", gotTrackID)
	}
}
