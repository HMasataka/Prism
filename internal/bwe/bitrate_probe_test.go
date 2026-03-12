package bwe

import (
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/track"
)

func TestBitrateProbe_ZeroPackets(t *testing.T) {
	p := NewBitrateProbe(time.Second)
	for _, layer := range []track.Layer{track.LayerLow, track.LayerMid, track.LayerHigh} {
		if got := p.Bitrate(layer); got != 0 {
			t.Errorf("Bitrate(%v) = %d, want 0 (no packets recorded)", layer, got)
		}
	}
}

func TestBitrateProbe_RecordAndBitrate(t *testing.T) {
	p := NewBitrateProbe(time.Second)

	// Record 1000 bytes on LayerLow; expect ~8000 bps when span ≈ 0.
	// Because all packets are recorded at approximately the same instant, we
	// use a small epsilon check: just verify the result is > 0.
	p.RecordPacket(track.LayerLow, 1000)
	p.RecordPacket(track.LayerLow, 1000)

	bps := p.Bitrate(track.LayerLow)
	if bps <= 0 {
		t.Errorf("Bitrate(LayerLow) = %d, want > 0 after recording packets", bps)
	}
}

func TestBitrateProbe_LayersAreIndependent(t *testing.T) {
	p := NewBitrateProbe(time.Second)

	p.RecordPacket(track.LayerLow, 500)
	p.RecordPacket(track.LayerHigh, 2000)

	if p.Bitrate(track.LayerMid) != 0 {
		t.Error("Bitrate(LayerMid) should be 0: no packets recorded on Mid layer")
	}
	if p.Bitrate(track.LayerLow) <= 0 {
		t.Error("Bitrate(LayerLow) should be > 0 after recording Low packets")
	}
	if p.Bitrate(track.LayerHigh) <= 0 {
		t.Error("Bitrate(LayerHigh) should be > 0 after recording High packets")
	}
}

func TestBitrateProbe_WindowExcludesOldData(t *testing.T) {
	p := NewBitrateProbe(100 * time.Millisecond)

	// Directly inject an old entry by manipulating the rateBucket so we can
	// test window exclusion without sleeping.
	oldTime := time.Now().Add(-200 * time.Millisecond) // 200 ms ago – outside 100 ms window
	p.buckets[track.LayerLow].record(oldTime, 10000)

	// The old packet should be excluded from the window.
	if got := p.Bitrate(track.LayerLow); got != 0 {
		t.Errorf("Bitrate(LayerLow) = %d, want 0: old packet should be excluded by window", got)
	}

	// A recent packet should still count.
	p.RecordPacket(track.LayerLow, 1000)
	if got := p.Bitrate(track.LayerLow); got <= 0 {
		t.Errorf("Bitrate(LayerLow) = %d, want > 0 after recording a recent packet", got)
	}
}

func TestBitrateProbe_DefaultWindow(t *testing.T) {
	// window <= 0 should default to 1 second.
	p := NewBitrateProbe(0)
	if p.window != time.Second {
		t.Errorf("default window = %v, want %v", p.window, time.Second)
	}
}

func TestBitrateProbe_ThreeLayersSeparate(t *testing.T) {
	p := NewBitrateProbe(time.Second)

	layers := []track.Layer{track.LayerLow, track.LayerMid, track.LayerHigh}
	bytesPerLayer := []int{100, 200, 400}

	for i, l := range layers {
		p.RecordPacket(l, bytesPerLayer[i])
	}

	for _, l := range layers {
		if p.Bitrate(l) <= 0 {
			t.Errorf("Bitrate(%v) = 0, want > 0", l)
		}
	}

	// Verify high > mid > low (proportional to bytes recorded).
	bLow := p.Bitrate(track.LayerLow)
	bMid := p.Bitrate(track.LayerMid)
	bHigh := p.Bitrate(track.LayerHigh)
	if !(bHigh > bMid && bMid > bLow) {
		t.Errorf("expected bHigh(%d) > bMid(%d) > bLow(%d)", bHigh, bMid, bLow)
	}
}
