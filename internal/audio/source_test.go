//go:build audiomix

package audio

import (
	"testing"
	"time"
)

// makeOpusSilence returns a minimal silent Opus packet (DTX/comfort-noise
// approximation). For unit tests we use a real encoder to produce a valid
// packet so the decoder accepts it.
func encodeSilence(t *testing.T, frameSizeMs int) []byte {
	t.Helper()
	enc, err := newTestEncoder()
	if err != nil {
		t.Fatalf("encoder: %v", err)
	}
	samples := opusSampleRate * frameSizeMs / 1000
	pcm := make([]int16, samples)
	out := make([]byte, 1000)
	n, err := enc.Encode(pcm, out)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return out[:n]
}

func TestNewAudioSource(t *testing.T) {
	src, err := NewAudioSource(3, 20, func() {})
	if err != nil {
		t.Fatalf("NewAudioSource: %v", err)
	}
	src.Close()
}

// TestReadFrameSilenceWhenEmpty verifies that ReadFrame returns silence when
// no packets have been written.
func TestReadFrameSilenceWhenEmpty(t *testing.T) {
	src, err := NewAudioSource(3, 20, func() {})
	if err != nil {
		t.Fatalf("NewAudioSource: %v", err)
	}
	out := make([]int16, opusSampleRate*20/1000)
	result := src.ReadFrame(out)
	for i, v := range result {
		if v != 0 {
			t.Errorf("expected silence at index %d, got %d", i, v)
		}
	}
}

// TestRingBufferOverflow verifies that writing more frames than the buffer
// depth does not panic and that the oldest frames are dropped.
func TestRingBufferOverflow(t *testing.T) {
	const depth = 3
	const frameSizeMs = 20
	src, err := NewAudioSource(depth, frameSizeMs, func() {})
	if err != nil {
		t.Fatalf("NewAudioSource: %v", err)
	}

	pkt := encodeSilence(t, frameSizeMs)
	// Write depth+2 packets to overflow the buffer.
	for i := 0; i < depth+2; i++ {
		ts := uint32(i * (opusSampleRate * frameSizeMs / 1000))
		if err := src.WritePacket(pkt, ts); err != nil {
			t.Fatalf("WritePacket[%d]: %v", i, err)
		}
	}
	// Buffer should still hold exactly depth frames.
	if src.count != depth {
		t.Errorf("expected count=%d after overflow, got %d", depth, src.count)
	}
}

// TestRingBufferDrain verifies that after all frames are read the buffer is
// empty and subsequent reads return silence.
func TestRingBufferDrain(t *testing.T) {
	const depth = 3
	const frameSizeMs = 20
	src, err := NewAudioSource(depth, frameSizeMs, func() {})
	if err != nil {
		t.Fatalf("NewAudioSource: %v", err)
	}

	pkt := encodeSilence(t, frameSizeMs)
	for i := 0; i < depth; i++ {
		ts := uint32(i * (opusSampleRate * frameSizeMs / 1000))
		if err := src.WritePacket(pkt, ts); err != nil {
			t.Fatalf("WritePacket[%d]: %v", i, err)
		}
	}

	out := make([]int16, opusSampleRate*frameSizeMs/1000)
	for i := 0; i < depth; i++ {
		src.ReadFrame(out)
	}
	if src.count != 0 {
		t.Errorf("expected empty buffer after drain, got count=%d", src.count)
	}

	// Next read must return silence (all zeros).
	result := src.ReadFrame(out)
	for i, v := range result {
		if v != 0 {
			t.Errorf("expected silence at index %d after drain, got %d", i, v)
		}
	}
}

// TestDTXSilenceAfterTimeout verifies that ReadFrame returns silence once the
// DTX timeout elapses after the last WritePacket.
func TestDTXSilenceAfterTimeout(t *testing.T) {
	const frameSizeMs = 20
	src, err := NewAudioSource(3, frameSizeMs, func() {})
	if err != nil {
		t.Fatalf("NewAudioSource: %v", err)
	}

	pkt := encodeSilence(t, frameSizeMs)
	if err := src.WritePacket(pkt, 0); err != nil {
		t.Fatalf("WritePacket: %v", err)
	}

	// Artificially move lastRecv into the past beyond dtxTimeout.
	src.mu.Lock()
	src.lastRecv = time.Now().Add(-(dtxTimeout + time.Millisecond))
	src.mu.Unlock()

	out := make([]int16, opusSampleRate*frameSizeMs/1000)
	result := src.ReadFrame(out)
	for i, v := range result {
		if v != 0 {
			t.Errorf("expected silence at index %d after DTX, got %d", i, v)
		}
	}
}

// TestPLCOnTimestampGap verifies that WritePacket does not return an error
// when a timestamp gap triggers PLC.
func TestPLCOnTimestampGap(t *testing.T) {
	const frameSizeMs = 20
	src, err := NewAudioSource(5, frameSizeMs, func() {})
	if err != nil {
		t.Fatalf("NewAudioSource: %v", err)
	}

	pkt := encodeSilence(t, frameSizeMs)
	frameSamples := uint32(opusSampleRate * frameSizeMs / 1000)

	// First packet.
	if err := src.WritePacket(pkt, 0); err != nil {
		t.Fatalf("WritePacket 1: %v", err)
	}
	// Second packet with a gap of 3 frames.
	if err := src.WritePacket(pkt, frameSamples*3); err != nil {
		t.Fatalf("WritePacket 2 (gap): %v", err)
	}
	// Expect PLC frame + real frame = 2 frames in buffer.
	if src.count < 2 {
		t.Errorf("expected at least 2 frames after PLC, got %d", src.count)
	}
}
