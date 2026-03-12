package vp9

import (
	"testing"
	"time"

	"github.com/pion/rtp"
)

// buildPacket constructs an rtp.Packet with the given raw payload bytes.
func buildPacket(payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header:  rtp.Header{},
		Payload: payload,
	}
}

// buildPayload constructs a minimal VP9 payload with I=1 (15-bit PictureID), L=1, B and P flags,
// plus a layer byte and an optional keyframe (B=1, P=0).
//
// byte0 flags:
//
//	bit7=I(1), bit6=P, bit5=L(1), bit4=F(0), bit3=B, bit2=E(0), bit1=V(0), bit0=Z(0)
func buildPayload(pictureID uint16, tid, sid uint8, dBit bool, keyframe bool) []byte {
	var b0 byte = 0x80 | 0x20 // I=1, L=1
	if keyframe {
		b0 |= 0x08 // B=1
		// P=0 stays 0
	} else {
		b0 |= 0x48 // P=1, B=1 (inter-frame start)
	}

	// PictureID: always 15-bit (M=1)
	pidHigh := byte(pictureID>>8) | 0x80
	pidLow := byte(pictureID & 0xFF)

	// Layer byte: TID(3 bits) | U(1) | SID(2 bits, bits 2-1) | D(1 bit)
	var lbyte byte = (tid & 0x07) << 5
	lbyte |= (sid & 0x03) << 1
	if dBit {
		lbyte |= 0x01
	}

	return []byte{b0, pidHigh, pidLow, lbyte}
}

// buildPayloadNoLayerInfo builds a packet without L flag (no layer info).
func buildPayloadNoLayerInfo(keyframe bool) []byte {
	var b0 byte
	if keyframe {
		b0 = 0x08 // B=1, P=0
	} else {
		b0 = 0x48 // P=1, B=1
	}
	return []byte{b0}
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
	pkt := buildPacket(buildPayload(1, 0, 0, false, false))
	if !f.Allow(pkt) {
		t.Error("TID=0 should be allowed")
	}

	// TID=1 → allow
	pkt = buildPacket(buildPayload(2, 1, 0, false, false))
	if !f.Allow(pkt) {
		t.Error("TID=1 should be allowed")
	}

	// TID=2 → drop
	pkt = buildPacket(buildPayload(3, 2, 0, false, false))
	if f.Allow(pkt) {
		t.Error("TID=2 should be dropped")
	}
}

// --- SID-only filtering ---

func TestAllowSIDFilter(t *testing.T) {
	f, _ := NewSVCFilter(1, 7) // allow SID 0-1

	// SID=0 → allow
	pkt := buildPacket(buildPayload(10, 0, 0, false, false))
	if !f.Allow(pkt) {
		t.Error("SID=0 should be allowed")
	}

	// SID=1 → allow
	pkt = buildPacket(buildPayload(11, 0, 1, false, false))
	if !f.Allow(pkt) {
		t.Error("SID=1 should be allowed")
	}

	// SID=2 → drop
	pkt = buildPacket(buildPayload(12, 0, 2, false, false))
	if f.Allow(pkt) {
		t.Error("SID=2 should be dropped")
	}
}

// --- TID+SID combined filtering ---

func TestAllowTIDAndSIDFilter(t *testing.T) {
	f, _ := NewSVCFilter(1, 1)

	// SID=1, TID=1 → allow
	pkt := buildPacket(buildPayload(20, 1, 1, false, false))
	if !f.Allow(pkt) {
		t.Error("SID=1,TID=1 should be allowed")
	}

	// SID=2, TID=0 → drop (SID too high)
	pkt = buildPacket(buildPayload(21, 0, 2, false, false))
	if f.Allow(pkt) {
		t.Error("SID=2 should be dropped")
	}

	// SID=1, TID=2 → drop (TID too high)
	pkt = buildPacket(buildPayload(22, 2, 1, false, false))
	if f.Allow(pkt) {
		t.Error("TID=2 should be dropped")
	}
}

// --- D-bit dependency chain ---

func TestAllowDbitDependencyChain(t *testing.T) {
	f, _ := NewSVCFilter(2, 7)

	pid := uint16(30)

	// Forward SID=0 (no D needed for SID=0)
	pkt := buildPacket(buildPayload(pid, 0, 0, false, false))
	if !f.Allow(pkt) {
		t.Fatal("SID=0,D=0 should be allowed")
	}

	// Forward SID=1 with D=1: SID=0 was forwarded → allow
	pkt = buildPacket(buildPayload(pid, 0, 1, true, false))
	if !f.Allow(pkt) {
		t.Fatal("SID=1,D=1 should be allowed since SID=0 was forwarded")
	}

	// Forward SID=2 with D=1: SID=1 was forwarded → allow
	pkt = buildPacket(buildPayload(pid, 0, 2, true, false))
	if !f.Allow(pkt) {
		t.Fatal("SID=2,D=1 should be allowed since SID=1 was forwarded")
	}

	// New PictureID: SID=1 with D=1 but SID=0 NOT forwarded → drop
	pid2 := uint16(31)
	pkt = buildPacket(buildPayload(pid2, 0, 1, true, false))
	if f.Allow(pkt) {
		t.Fatal("SID=1,D=1 should be dropped since SID=0 not forwarded for pid2")
	}
}

// --- Keyframe always allowed (within layer range) ---

func TestAllowKeyframeAlwaysAllowed(t *testing.T) {
	f, _ := NewSVCFilter(0, 0)

	// Keyframe at SID=0, TID=0 → allow
	pkt := buildPacket(buildPayload(40, 0, 0, false, true))
	if !f.Allow(pkt) {
		t.Error("keyframe SID=0,TID=0 should be allowed")
	}
}

func TestAllowKeyframeOutOfRangeDropped(t *testing.T) {
	f, _ := NewSVCFilter(0, 0) // only allow SID=0, TID=0

	// Keyframe at SID=1 → drop (exceeds maxSpatialLayer=0)
	pkt := buildPacket(buildPayload(50, 0, 1, false, true))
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
	pkt := buildPacket(buildPayload(60, 0, 1, false, false))
	if f.Allow(pkt) {
		t.Error("SID=1 inter-frame should be dropped before keyframe arrives")
	}

	// SID=0 packets still allowed under old target.
	pkt = buildPacket(buildPayload(61, 0, 0, false, false))
	if !f.Allow(pkt) {
		t.Error("SID=0 should still be allowed before keyframe")
	}

	// Keyframe at SID=0 arrives → promotes target and allows SID=0.
	pkt = buildPacket(buildPayload(62, 0, 0, false, true))
	if !f.Allow(pkt) {
		t.Error("keyframe at SID=0 should be allowed and promote target")
	}

	// Now new target is active: SID=1, TID=1.
	pkt = buildPacket(buildPayload(63, 0, 1, false, false))
	if !f.Allow(pkt) {
		t.Error("SID=1 should be allowed after target promotion")
	}

	// TID=2 still dropped.
	pkt = buildPacket(buildPayload(64, 2, 1, false, false))
	if f.Allow(pkt) {
		t.Error("TID=2 should be dropped even after target promotion to TID=1")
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
	pkt := buildPacket([]byte{})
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

	// Backdating pendingSetAt to simulate 5+ second timeout.
	f.mu.Lock()
	f.pendingSetAt = time.Now().Add(-6 * time.Second)
	f.mu.Unlock()

	// Send a non-keyframe packet; this should trigger the timeout logic.
	pkt := buildPacket(buildPayload(70, 0, 0, false, false)) // inter-frame SID=0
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
	pkt := buildPacket(buildPayload(80, 0, 0, false, false))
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
	pkt := buildPacket(buildPayload(90, 0, 0, false, true)) // keyframe SID=0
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

// --- Packet without layer info passes through (no L flag) ---

func TestAllowNoLayerInfo(t *testing.T) {
	f, _ := NewSVCFilter(2, 7)
	// No L flag → TID=0, SID=0, D=false → should be allowed
	pkt := buildPacket(buildPayloadNoLayerInfo(false))
	if !f.Allow(pkt) {
		t.Error("packet with no layer info (TID=0,SID=0) should be allowed")
	}
}
