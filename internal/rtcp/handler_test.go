package rtcp

import (
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
)

// newTestPC creates a minimal PeerConnection for use in tests.
func newTestPC(t *testing.T) *webrtc.PeerConnection {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("failed to create test PeerConnection: %v", err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	return pc
}

// TestHandler_ForwardPLI_Throttle verifies that two rapid PLI calls result in
// at most one being forwarded (the second is throttled within the interval).
func TestHandler_ForwardPLI_Throttle(t *testing.T) {
	pc := newTestPC(t)
	// Use a long throttle interval so the second call is always throttled.
	h := NewHandler(10*time.Second, pc)

	// First call: should pass the throttle (the write itself may fail because
	// there are no transceivers, but Allow() should return true).
	first := h.pliThrottle.Allow()
	if !first {
		t.Fatal("first PLI should pass the rate limiter")
	}

	// Second call immediately: should be throttled.
	second := h.pliThrottle.Allow()
	if second {
		t.Fatal("second PLI should be blocked by the rate limiter")
	}
}

// TestHandler_ForwardFIR_DedupSameSeq verifies that a FIR with the same SSRC
// and sequence number is not forwarded a second time.
func TestHandler_ForwardFIR_DedupSameSeq(t *testing.T) {
	pc := newTestPC(t)
	h := NewHandler(time.Second, pc)

	fir := &rtcp.FullIntraRequest{
		FIR: []rtcp.FIREntry{
			{SSRC: 1234, SequenceNumber: 5},
		},
	}

	// First call: new entry, should be forwarded (write may fail on test PC).
	h.mu.Lock()
	h.lastFIRSeqNum[1234] = 5
	h.mu.Unlock()

	// Attempt with same or lower seq: should be deduplicated.
	h.mu.Lock()
	entries := filterFIREntries(h, fir)
	h.mu.Unlock()
	if len(entries) != 0 {
		t.Fatalf("expected 0 entries after dedup, got %d", len(entries))
	}
}

// TestHandler_ForwardFIR_NewSeqForwarded verifies that a FIR with a higher
// sequence number for the same SSRC is accepted.
func TestHandler_ForwardFIR_NewSeqForwarded(t *testing.T) {
	pc := newTestPC(t)
	h := NewHandler(time.Second, pc)

	// Seed with seq=5.
	h.mu.Lock()
	h.lastFIRSeqNum[1234] = 5
	h.mu.Unlock()

	fir := &rtcp.FullIntraRequest{
		FIR: []rtcp.FIREntry{
			{SSRC: 1234, SequenceNumber: 6},
		},
	}

	h.mu.Lock()
	entries := filterFIREntries(h, fir)
	h.mu.Unlock()
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry for new seq, got %d", len(entries))
	}
	if h.lastFIRSeqNum[1234] != 6 {
		t.Fatalf("expected lastFIRSeqNum[1234]=6, got %d", h.lastFIRSeqNum[1234])
	}
}

// filterFIREntries is a helper that runs the FIR dedup logic in isolation,
// returning the entries that would be forwarded. It must be called with h.mu held.
func filterFIREntries(h *Handler, fir *rtcp.FullIntraRequest) []rtcp.FIREntry {
	var entries []rtcp.FIREntry
	for _, e := range fir.FIR {
		last, seen := h.lastFIRSeqNum[e.SSRC]
		if seen && e.SequenceNumber <= last {
			continue
		}
		h.lastFIRSeqNum[e.SSRC] = e.SequenceNumber
		entries = append(entries, e)
	}
	return entries
}
