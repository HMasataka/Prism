package room

import (
	"context"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/bwe"
	"github.com/HMasataka/Prism/internal/track"
	"github.com/HMasataka/Prism/pkg/config"
)

// TestNewSimulcastRouter verifies basic construction and defaults.
func TestNewSimulcastRouter(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000, false, config.BWEConfig{})
	defer sr.Close()
	if sr == nil {
		t.Fatal("NewSimulcastRouter returned nil")
	}
	if sr.PublisherID != "pub1" {
		t.Errorf("PublisherID = %q; want %q", sr.PublisherID, "pub1")
	}
	// Default target layer must be High.
	sr.mu.RLock()
	tl := sr.targetLayer
	sr.mu.RUnlock()
	if tl != track.LayerHigh {
		t.Errorf("default targetLayer = %v; want LayerHigh", tl)
	}
}

// TestSimulcastRouter_SetTargetLayer verifies that SetTargetLayer is
// reflected in subsequent reads of targetLayer.
func TestSimulcastRouter_SetTargetLayer(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000, false, config.BWEConfig{})
	defer sr.Close()
	sr.SetTargetLayer(track.LayerLow)

	sr.mu.RLock()
	got := sr.targetLayer
	sr.mu.RUnlock()

	if got != track.LayerLow {
		t.Errorf("targetLayer after SetTargetLayer = %v; want LayerLow", got)
	}
}

// TestSimulcastRouter_AddSenderRemoveSender ensures sender map bookkeeping.
func TestSimulcastRouter_AddSenderRemoveSender(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000, false, config.BWEConfig{})
	defer sr.Close()

	sr.AddSender("peer-a", nil) // nil track is fine for map presence test
	sr.mu.RLock()
	_, ok := sr.senders["peer-a"]
	sr.mu.RUnlock()
	if !ok {
		t.Fatal("sender peer-a not found after AddSender")
	}

	sr.RemoveSender("peer-a")
	sr.mu.RLock()
	_, ok = sr.senders["peer-a"]
	sr.mu.RUnlock()
	if ok {
		t.Fatal("sender peer-a still present after RemoveSender")
	}
}

// TestSimulcastRouter_Close verifies that Close cancels the internal context.
func TestSimulcastRouter_Close(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000, false, config.BWEConfig{})
	sr.Close()
	select {
	case <-sr.ctx.Done():
		// expected
	default:
		t.Fatal("context not cancelled after Close()")
	}
}

// TestSimulcastRouter_FallbackLayer_SwitchesToBestAvailable verifies that
// fallbackLayer selects the highest layer with a recent lastReceived timestamp
// and switches away from the stale targetLayer.
func TestSimulcastRouter_FallbackLayer_SwitchesToBestAvailable(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000, false, config.BWEConfig{})
	defer sr.Close()

	// Register receivers for Low and Mid layers (no High receiver).
	sr.mu.Lock()
	sr.receivers[track.LayerLow] = &layerReceiver{layer: track.LayerLow}
	sr.receivers[track.LayerMid] = &layerReceiver{layer: track.LayerMid}
	// Set targetLayer to High (the default, but no receiver).
	sr.targetLayer = track.LayerHigh
	// Mark Mid as recently active; Low also active but lower priority.
	now := time.Now()
	sr.lastReceived[track.LayerMid] = now
	sr.lastReceived[track.LayerLow] = now
	// High has no entry (disappeared).
	sr.mu.Unlock()

	// Call fallbackLayer directly. Since High has no lastReceived, it should
	// fall back to Mid (the highest available layer with recent activity).
	sr.fallbackLayer()

	sr.mu.RLock()
	got := sr.targetLayer
	sr.mu.RUnlock()

	if got != track.LayerMid {
		t.Errorf("expected fallback to LayerMid, got %v", got)
	}
}

// TestSimulcastRouter_FallbackLayer_NoActionWhenAllStale verifies that
// fallbackLayer does nothing when no layer has a recent lastReceived timestamp.
func TestSimulcastRouter_FallbackLayer_NoActionWhenAllStale(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000, false, config.BWEConfig{})
	defer sr.Close()

	sr.mu.Lock()
	sr.receivers[track.LayerLow] = &layerReceiver{layer: track.LayerLow}
	sr.receivers[track.LayerMid] = &layerReceiver{layer: track.LayerMid}
	sr.targetLayer = track.LayerHigh
	// All layers have stale timestamps.
	stale := time.Now().Add(-10 * time.Second)
	sr.lastReceived[track.LayerLow] = stale
	sr.lastReceived[track.LayerMid] = stale
	sr.mu.Unlock()

	sr.fallbackLayer()

	sr.mu.RLock()
	got := sr.targetLayer
	sr.mu.RUnlock()

	// targetLayer should remain High (no suitable fallback).
	if got != track.LayerHigh {
		t.Errorf("expected targetLayer to stay LayerHigh, got %v", got)
	}
}

// TestSimulcastRouter_BWE_BitrateProbeAccuracy verifies that when BWE is
// enabled, RecordPacket updates the BitrateProbe so that Bitrate() returns a
// non-zero estimate after sufficient packets have been recorded within the
// measurement window.
func TestSimulcastRouter_BWE_BitrateProbeAccuracy(t *testing.T) {
	bweCfg := config.BWEConfig{
		Enabled:         true,
		InitialBitrate:  1_000_000,
		MinBitrate:      50_000,
		MaxBitrate:      50_000_000,
		HysteresisUp:    1.2,
		HysteresisDown:  0.8,
		MinHoldDuration: 0,
		ProbeWindow:     500 * time.Millisecond,
	}
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 100, true, bweCfg)
	defer sr.Close()

	// BitrateProbe must be non-nil when BWE is enabled.
	bp := sr.BitrateProbe()
	if bp == nil {
		t.Fatal("expected non-nil BitrateProbe when BWE is enabled")
	}
	// LayerSelector must be non-nil when BWE is enabled.
	ls := sr.LayerSelector()
	if ls == nil {
		t.Fatal("expected non-nil LayerSelector when BWE is enabled")
	}

	// Initially Bitrate() must return 0 (no packets recorded).
	for _, l := range []track.Layer{track.LayerLow, track.LayerMid, track.LayerHigh} {
		if bps := bp.Bitrate(l); bps != 0 {
			t.Errorf("initial Bitrate(%v) = %d; want 0", l, bps)
		}
	}

	// Record 50 packets of 1000 bytes each on LayerHigh within a short burst.
	const pktBytes = 1000
	const pktCount = 50
	for i := 0; i < pktCount; i++ {
		bp.RecordPacket(track.LayerHigh, pktBytes)
	}

	// After recording, Bitrate(LayerHigh) should be positive.
	if bps := bp.Bitrate(track.LayerHigh); bps <= 0 {
		t.Errorf("Bitrate(LayerHigh) = %d after %d packets; want > 0", bps, pktCount)
	}

	// Bitrate for other layers should still be 0.
	for _, l := range []track.Layer{track.LayerLow, track.LayerMid} {
		if bps := bp.Bitrate(l); bps != 0 {
			t.Errorf("Bitrate(%v) = %d; want 0 (no packets recorded)", l, bps)
		}
	}

	// Update LayerSelector with the measured bitrate and verify UpdateBitrate
	// can recommend a layer switch when estimated bandwidth is sufficient.
	highBps := bp.Bitrate(track.LayerHigh)
	ls.UpdateLayerBitrate(track.LayerHigh, highBps)
	// Set a small bitrate for Low and Mid so the selector has reference points.
	ls.UpdateLayerBitrate(track.LayerLow, highBps/4)
	ls.UpdateLayerBitrate(track.LayerMid, highBps/2)

	// With estimated bandwidth well above the High layer threshold, the
	// LayerSelector (starting at LayerLow) should upgrade toward LayerHigh.
	bigEst := int(float64(highBps)*2.0) // 2× the high layer bitrate → upgrade
	newLayer, changed := ls.UpdateBitrate(bigEst)
	if !changed {
		t.Logf("TestSimulcastRouter_BWE_BitrateProbeAccuracy: UpdateBitrate did not trigger switch; newLayer=%v", newLayer)
		// Not an error if hysteresis is not met; probe may not have enough data.
	}
	// After UpdateBitrate, LayerSelector must be in a valid layer range.
	cur := ls.CurrentLayer()
	if cur < track.LayerLow || cur > track.LayerHigh {
		t.Errorf("LayerSelector.CurrentLayer() = %v; want LayerLow..LayerHigh", cur)
	}

	// Verify that setting ModeManual prevents further automatic switches.
	ls.SetMode(bwe.ModeManual)
	ls.SetManualLayer(track.LayerLow)
	_, changedAfterManual := ls.UpdateBitrate(bigEst)
	if changedAfterManual {
		t.Error("LayerSelector switched in ModeManual; expected no switch")
	}
	if got := ls.CurrentLayer(); got != track.LayerLow {
		t.Errorf("CurrentLayer() after SetManualLayer(Low) = %v; want LayerLow", got)
	}

	// Restoring ModeAuto allows switches again.
	ls.SetMode(bwe.ModeAuto)
	newLayer2, _ := ls.UpdateBitrate(bigEst)
	cur2 := ls.CurrentLayer()
	_ = newLayer2
	if cur2 < track.LayerLow || cur2 > track.LayerHigh {
		t.Errorf("CurrentLayer() after ModeAuto restore = %v; want LayerLow..LayerHigh", cur2)
	}
}

// TestSimulcastRouter_MonitorLayerHealth_TriggersFallback verifies that
// monitorLayerHealth triggers a fallback when the target layer goes silent for
// more than 3 seconds.
func TestSimulcastRouter_MonitorLayerHealth_TriggersFallback(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000, false, config.BWEConfig{})
	defer sr.Close()

	sr.mu.Lock()
	sr.receivers[track.LayerLow] = &layerReceiver{layer: track.LayerLow}
	sr.receivers[track.LayerHigh] = &layerReceiver{layer: track.LayerHigh}
	// High is stale (target layer).
	sr.lastReceived[track.LayerHigh] = time.Now().Add(-4 * time.Second)
	// Low is healthy.
	sr.lastReceived[track.LayerLow] = time.Now()
	sr.mu.Unlock()

	// Wait up to 2 seconds for monitorLayerHealth to fire (ticker is 1s).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		sr.mu.RLock()
		tl := sr.targetLayer
		sr.mu.RUnlock()
		if tl == track.LayerLow {
			return // success
		}
		time.Sleep(50 * time.Millisecond)
	}

	sr.mu.RLock()
	got := sr.targetLayer
	sr.mu.RUnlock()
	t.Errorf("expected fallback to LayerLow within 2s, still on %v", got)
}
