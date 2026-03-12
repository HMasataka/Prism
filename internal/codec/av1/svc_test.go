package av1

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

// buildSVCPacket constructs an rtp.Packet with the given raw payload bytes.
func buildSVCPacket(payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header:  rtp.Header{},
		Payload: payload,
	}
}

// buildAV1Payload builds a minimal AV1 RTP payload with a single OBU_FRAME
// containing an extension header to carry layer info (temporalID, spatialID).
// If keyframe is true, an OBU_SEQUENCE_HEADER is prepended (W=2).
func buildAV1Payload(tid, sid uint8, keyframe bool) []byte {
	ext := buildExtHdr(tid, sid)
	frameHdr := buildOBUHdr(obuTypeFrame, true, false)

	if !keyframe {
		// Single OBU_FRAME with extension; W=0, last OBU consumes remainder.
		aggHdr := buildAggHdr(0, 0, 0, 0)
		return []byte{aggHdr, frameHdr, ext, 0xAA}
	}

	// Keyframe: W=2 — first OBU is OBU_SEQUENCE_HEADER, second is OBU_FRAME with extension.
	seqHdr := buildOBUHdr(obuTypeSequenceHeader, false, false)
	seqBody := []byte{0x01}

	// W=2: first OBU has leb128 size prefix; last OBU consumes remainder.
	obu1Size := leb128Encode(uint64(1 + len(seqBody))) // 1 byte header + body
	aggHdr := buildAggHdr(0, 0, 2, 0)

	p := []byte{aggHdr}
	p = append(p, obu1Size...)
	p = append(p, seqHdr)
	p = append(p, seqBody...)
	p = append(p, frameHdr, ext, 0xBB)
	return p
}

// buildAV1PayloadNoLayerInfo builds a payload with no extension header (no layer info).
func buildAV1PayloadNoLayerInfo(keyframe bool) []byte {
	if keyframe {
		// Single OBU_SEQUENCE_HEADER; W=0.
		hdr := buildOBUHdr(obuTypeSequenceHeader, false, false)
		return []byte{buildAggHdr(0, 0, 0, 0), hdr, 0x01}
	}
	// Single OBU_FRAME without extension; W=0.
	hdr := buildOBUHdr(obuTypeFrame, false, false)
	return []byte{buildAggHdr(0, 0, 0, 0), hdr, 0xAA}
}

// buildAV1ContinuationPayload builds a payload with Z=1 (continuation).
func buildAV1ContinuationPayload() []byte {
	return []byte{buildAggHdr(1, 0, 0, 0), 0xCC}
}

// --- NewSVCFilter validation ---

func TestNewSVCFilterValidLimits(t *testing.T) {
	f, err := NewSVCFilter(3, 7)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if f == nil {
		t.Fatal("expected non-nil filter")
	}
}

func TestNewSVCFilterInvalidSpatial(t *testing.T) {
	_, err := NewSVCFilter(4, 0)
	if err != ErrInvalidLayer {
		t.Fatalf("expected ErrInvalidLayer, got %v", err)
	}
}

func TestNewSVCFilterInvalidTemporal(t *testing.T) {
	_, err := NewSVCFilter(0, 8)
	if err != ErrInvalidLayer {
		t.Fatalf("expected ErrInvalidLayer, got %v", err)
	}
}

// --- TID-only filtering ---

func TestAllowTIDFilter(t *testing.T) {
	f, _ := NewSVCFilter(2, 1) // allow TID 0-1

	// TID=0 → allow
	pkt := buildSVCPacket(buildAV1Payload(0, 0, false))
	if !f.Allow(pkt) {
		t.Error("TID=0 should be allowed")
	}

	// TID=1 → allow
	pkt = buildSVCPacket(buildAV1Payload(1, 0, false))
	if !f.Allow(pkt) {
		t.Error("TID=1 should be allowed")
	}

	// TID=2 → drop
	pkt = buildSVCPacket(buildAV1Payload(2, 0, false))
	if f.Allow(pkt) {
		t.Error("TID=2 should be dropped")
	}
}

// --- SID-only filtering ---

func TestAllowSIDFilter(t *testing.T) {
	f, _ := NewSVCFilter(1, 7) // allow SID 0-1

	// SID=0 → allow
	pkt := buildSVCPacket(buildAV1Payload(0, 0, false))
	if !f.Allow(pkt) {
		t.Error("SID=0 should be allowed")
	}

	// SID=1 → allow
	pkt = buildSVCPacket(buildAV1Payload(0, 1, false))
	if !f.Allow(pkt) {
		t.Error("SID=1 should be allowed")
	}

	// SID=2 → drop
	pkt = buildSVCPacket(buildAV1Payload(0, 2, false))
	if f.Allow(pkt) {
		t.Error("SID=2 should be dropped")
	}
}

// --- TID+SID combined filtering ---

func TestAllowTIDAndSIDFilter(t *testing.T) {
	f, _ := NewSVCFilter(1, 1)

	// SID=1, TID=1 → allow
	pkt := buildSVCPacket(buildAV1Payload(1, 1, false))
	if !f.Allow(pkt) {
		t.Error("SID=1,TID=1 should be allowed")
	}

	// SID=2, TID=0 → drop (SID too high)
	pkt = buildSVCPacket(buildAV1Payload(0, 2, false))
	if f.Allow(pkt) {
		t.Error("SID=2 should be dropped")
	}

	// SID=1, TID=2 → drop (TID too high)
	pkt = buildSVCPacket(buildAV1Payload(2, 1, false))
	if f.Allow(pkt) {
		t.Error("TID=2 should be dropped")
	}
}

// --- Keyframe always allowed (within layer range) ---

func TestAllowKeyframeAlwaysAllowed(t *testing.T) {
	f, _ := NewSVCFilter(0, 0)

	// Keyframe at SID=0, TID=0 → allow
	pkt := buildSVCPacket(buildAV1Payload(0, 0, true))
	if !f.Allow(pkt) {
		t.Error("keyframe SID=0,TID=0 should be allowed")
	}
}

func TestAllowKeyframeOutOfRangeDropped(t *testing.T) {
	f, _ := NewSVCFilter(0, 0) // only allow SID=0, TID=0

	// Keyframe at SID=1 → drop (exceeds maxSpatial=0)
	pkt := buildSVCPacket(buildAV1Payload(0, 1, true))
	if f.Allow(pkt) {
		t.Error("keyframe SID=1 should be dropped when maxSpatial=0")
	}
}

// --- SetTargetLayers + keyframe switching flow ---

func TestSetTargetLayersWaitsForKeyframe(t *testing.T) {
	f, _ := NewSVCFilter(0, 0) // start: SID=0, TID=0 only

	// Confirm PLI is not set initially.
	if f.NeedsPLI() {
		t.Error("NeedsPLI should be false initially")
	}

	// Request upgrade to SID=1, TID=1.
	if err := f.SetTargetLayers(1, 1); err != nil {
		t.Fatal(err)
	}

	// NeedsPLI should return true exactly once.
	if !f.NeedsPLI() {
		t.Error("NeedsPLI should be true after SetTargetLayers")
	}
	if f.NeedsPLI() {
		t.Error("NeedsPLI should be false after being consumed")
	}

	// Packets at SID=1 should still be dropped (no keyframe yet).
	pkt := buildSVCPacket(buildAV1Payload(0, 1, false))
	if f.Allow(pkt) {
		t.Error("SID=1 inter-frame should be dropped before keyframe arrives")
	}

	// SID=0 packets still allowed under old target.
	pkt = buildSVCPacket(buildAV1Payload(0, 0, false))
	if !f.Allow(pkt) {
		t.Error("SID=0 should still be allowed before keyframe")
	}

	// Keyframe at SID=0 arrives → promotes target.
	pkt = buildSVCPacket(buildAV1Payload(0, 0, true))
	if !f.Allow(pkt) {
		t.Error("keyframe at SID=0 should be allowed and promote target")
	}

	// Now new target is active: SID=1, TID=1.
	pkt = buildSVCPacket(buildAV1Payload(0, 1, false))
	if !f.Allow(pkt) {
		t.Error("SID=1 should be allowed after target promotion")
	}

	// TID=2 still dropped.
	pkt = buildSVCPacket(buildAV1Payload(2, 1, false))
	if f.Allow(pkt) {
		t.Error("TID=2 should be dropped even after target promotion to TID=1")
	}
}

// --- IsContinuation pass-through ---

func TestAllowContinuationPacket(t *testing.T) {
	f, _ := NewSVCFilter(0, 0) // very restrictive target

	// Z=1 continuation: must pass through regardless of layer target.
	pkt := buildSVCPacket(buildAV1ContinuationPayload())
	if !f.Allow(pkt) {
		t.Error("continuation packet (Z=1) should be passed through")
	}
}

// --- HasLayerInfo=false pass-through ---

func TestAllowNoLayerInfo(t *testing.T) {
	f, _ := NewSVCFilter(0, 0) // very restrictive target

	// No extension header: HasLayerInfo=false → pass through.
	pkt := buildSVCPacket(buildAV1PayloadNoLayerInfo(false))
	if !f.Allow(pkt) {
		t.Error("packet with no layer info should be passed through")
	}
}

// --- Nil / empty packet handling ---

func TestAllowNilPacket(t *testing.T) {
	f, _ := NewSVCFilter(2, 7)
	if f.Allow(nil) {
		t.Error("nil packet should be dropped")
	}
}

func TestAllowEmptyPayload(t *testing.T) {
	f, _ := NewSVCFilter(2, 7)
	pkt := buildSVCPacket([]byte{})
	if f.Allow(pkt) {
		t.Error("empty payload should be dropped")
	}
}

// --- SVC pending keyframe timeout scenarios ---

// TestSVCFilter_PendingTimeout_RetryAndPLI verifies that when a pending target
// is set and no keyframe arrives within 5 seconds, needsPLI is re-raised and
// pendingSetAt is reset. This is checked up to 3 retries.
func TestSVCFilter_PendingTimeout_RetryAndPLI(t *testing.T) {
	f, _ := NewSVCFilter(0, 0) // start: SID=0, TID=0

	// Set a pending target upgrade.
	if err := f.SetTargetLayers(1, 1); err != nil {
		t.Fatal(err)
	}
	// Consume the initial PLI.
	if !f.NeedsPLI() {
		t.Fatal("expected initial NeedsPLI=true after SetTargetLayers")
	}

	// Backdate pendingSetAt to simulate 5+ second timeout.
	f.mu.Lock()
	f.pendingSetAt = time.Now().Add(-6 * time.Second)
	f.mu.Unlock()

	// Send a non-keyframe packet; this should trigger the timeout logic.
	pkt := buildSVCPacket(buildAV1Payload(0, 0, false))
	f.Allow(pkt)

	// NeedsPLI should now be true (retry 1).
	if !f.NeedsPLI() {
		t.Fatal("expected NeedsPLI=true after first timeout")
	}

	f.mu.RLock()
	retries := f.pendingRetries
	hasPending := f.hasPending
	f.mu.RUnlock()

	if retries != 1 {
		t.Errorf("expected pendingRetries=1, got %d", retries)
	}
	if !hasPending {
		t.Error("expected hasPending=true after retry 1")
	}
}

// TestSVCFilter_PendingTimeout_DiscardAfterMaxRetries verifies that after 3
// retries, hasPending is set to false and the pending target is discarded.
func TestSVCFilter_PendingTimeout_DiscardAfterMaxRetries(t *testing.T) {
	f, _ := NewSVCFilter(0, 0)

	if err := f.SetTargetLayers(1, 1); err != nil {
		t.Fatal(err)
	}
	f.NeedsPLI() // consume initial PLI

	// Simulate 3 retries by manually setting state.
	f.mu.Lock()
	f.pendingRetries = 3
	f.pendingSetAt = time.Now().Add(-6 * time.Second)
	f.mu.Unlock()

	// Send a non-keyframe packet; retries >= 3 so pending should be discarded.
	pkt := buildSVCPacket(buildAV1Payload(0, 0, false))
	f.Allow(pkt)

	f.mu.RLock()
	hasPending := f.hasPending
	f.mu.RUnlock()

	if hasPending {
		t.Fatal("expected hasPending=false after max retries exceeded")
	}

	// NeedsPLI should not be set (we discarded, not retried).
	if f.NeedsPLI() {
		t.Fatal("expected NeedsPLI=false after discarding pending target")
	}
}

// TestSVCFilter_PendingTimeout_ResetOnKeyframe verifies that when a keyframe
// arrives after retries, pendingRetries is reset and target is promoted.
func TestSVCFilter_PendingTimeout_ResetOnKeyframe(t *testing.T) {
	f, _ := NewSVCFilter(0, 0)

	if err := f.SetTargetLayers(1, 1); err != nil {
		t.Fatal(err)
	}
	f.NeedsPLI() // consume

	// Simulate 2 retries.
	f.mu.Lock()
	f.pendingRetries = 2
	f.mu.Unlock()

	// Send a keyframe; should promote pending and reset retries.
	pkt := buildSVCPacket(buildAV1Payload(0, 0, true)) // keyframe SID=0
	if !f.Allow(pkt) {
		t.Fatal("keyframe should be allowed")
	}

	f.mu.RLock()
	hasPending := f.hasPending
	retries := f.pendingRetries
	f.mu.RUnlock()

	if hasPending {
		t.Error("expected hasPending=false after keyframe")
	}
	if retries != 0 {
		t.Errorf("expected pendingRetries=0 after keyframe, got %d", retries)
	}
}

// --- SetTargetLayers validation ---

func TestSetTargetLayersInvalidSpatial(t *testing.T) {
	f, _ := NewSVCFilter(2, 7)
	if err := f.SetTargetLayers(4, 0); err != ErrInvalidLayer {
		t.Fatalf("expected ErrInvalidLayer, got %v", err)
	}
}

func TestSetTargetLayersInvalidTemporal(t *testing.T) {
	f, _ := NewSVCFilter(2, 7)
	if err := f.SetTargetLayers(0, 8); err != ErrInvalidLayer {
		t.Fatalf("expected ErrInvalidLayer, got %v", err)
	}
}
