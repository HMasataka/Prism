package bwe

import (
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/track"
)

func defaultLayerSelectorConfig() LayerSelectorConfig {
	return LayerSelectorConfig{
		HysteresisUp:    1.2,
		HysteresisDown:  0.8,
		MinHoldDuration: 2 * time.Second,
	}
}

func defaultSelector() *LayerSelector {
	return NewLayerSelector(defaultLayerSelectorConfig())
}

// setLastSwitch sets lastSwitch to a time far enough in the past so that
// MinHoldDuration is no longer blocking.
func clearHold(ls *LayerSelector) {
	ls.mu.Lock()
	ls.lastSwitch = time.Now().Add(-3 * time.Second)
	ls.mu.Unlock()
}

// TestLayerUpgrade verifies hysteresis-based layer upgrade behaviour.
// - estimated == 119% of next layer bitrate → no upgrade
// - estimated > 120% of next layer bitrate → upgrade
func TestLayerUpgrade(t *testing.T) {
	ls := defaultSelector()
	// Start at LayerLow; set LayerMid bitrate to 1_000_000 bps.
	ls.UpdateLayerBitrate(track.LayerMid, 1_000_000)
	clearHold(ls)

	// 119% of 1_000_000 = 1_190_000 → should NOT upgrade.
	layer, changed := ls.UpdateBitrate(1_190_000)
	if changed {
		t.Fatalf("expected no upgrade at 119%% threshold, got layer=%v", layer)
	}

	clearHold(ls)
	// 1_200_001 > 120% of 1_000_000 → should upgrade.
	layer, changed = ls.UpdateBitrate(1_200_001)
	if !changed {
		t.Fatal("expected upgrade at >120% threshold")
	}
	if layer != track.LayerMid {
		t.Fatalf("expected LayerMid after upgrade, got %v", layer)
	}
}

// TestLayerDowngrade verifies hysteresis-based layer downgrade behaviour.
// - estimated == 81% of current layer bitrate → no downgrade
// - estimated < 80% of current layer bitrate → downgrade
func TestLayerDowngrade(t *testing.T) {
	ls := defaultSelector()
	// Manually set current layer to Mid.
	ls.UpdateLayerBitrate(track.LayerLow, 300_000)
	ls.UpdateLayerBitrate(track.LayerMid, 1_000_000)
	ls.SetManualLayer(track.LayerMid)
	ls.SetMode(ModeAuto)
	clearHold(ls)

	// 81% of 1_000_000 = 810_000 → should NOT downgrade.
	layer, changed := ls.UpdateBitrate(810_000)
	if changed {
		t.Fatalf("expected no downgrade at 81%% threshold, got layer=%v", layer)
	}

	clearHold(ls)
	// 799_999 < 80% of 1_000_000 = 800_000 → should downgrade.
	layer, changed = ls.UpdateBitrate(799_999)
	if !changed {
		t.Fatal("expected downgrade at <80% threshold")
	}
	if layer != track.LayerLow {
		t.Fatalf("expected LayerLow after downgrade, got %v", layer)
	}
}

// TestMinHoldDuration verifies that no layer switch occurs within the hold period.
func TestMinHoldDuration(t *testing.T) {
	ls := defaultSelector()
	ls.UpdateLayerBitrate(track.LayerMid, 1_000_000)
	// lastSwitch is zero value — that is old enough. First call upgrades.
	_, changed := ls.UpdateBitrate(1_200_001)
	if !changed {
		t.Fatal("expected first upgrade to succeed")
	}

	// Immediately call again: hold duration (2s) not elapsed → no switch.
	ls.UpdateLayerBitrate(track.LayerLow, 300_000)
	layer, changed := ls.UpdateBitrate(100) // very low bandwidth
	if changed {
		t.Fatalf("expected no switch within hold duration, got layer=%v", layer)
	}
}

// TestModeManual verifies that UpdateBitrate is a no-op in ModeManual.
func TestModeManual(t *testing.T) {
	ls := defaultSelector()
	ls.UpdateLayerBitrate(track.LayerMid, 1_000_000)
	ls.SetManualLayer(track.LayerMid)
	clearHold(ls)

	// Even with very high bandwidth, no auto switch in manual mode.
	layer, changed := ls.UpdateBitrate(100_000_000)
	if changed {
		t.Fatalf("expected no change in manual mode, got layer=%v", layer)
	}
	if layer != track.LayerMid {
		t.Fatalf("expected LayerMid in manual mode, got %v", layer)
	}
}

// TestDowngradeSelectsBestLayer verifies that on downgrade the highest layer
// that fits within estimated bandwidth is chosen.
func TestDowngradeSelectsBestLayer(t *testing.T) {
	ls := defaultSelector()
	ls.UpdateLayerBitrate(track.LayerLow, 300_000)
	ls.UpdateLayerBitrate(track.LayerMid, 700_000)
	ls.UpdateLayerBitrate(track.LayerHigh, 1_500_000)

	// Start at High.
	ls.SetManualLayer(track.LayerHigh)
	ls.SetMode(ModeAuto)
	clearHold(ls)

	// Estimated = 650_000 → below 80% of High (1_200_000) but above Mid (700_000).
	// Best layer that fits: LayerMid (700_000 <= 650_000? No — 650k < 700k)
	// Actually 650_000 < 700_000 so Mid doesn't fit; best = LayerLow.
	layer, changed := ls.UpdateBitrate(650_000)
	if !changed {
		t.Fatal("expected downgrade")
	}
	if layer != track.LayerLow {
		t.Fatalf("expected LayerLow for 650_000 bps, got %v", layer)
	}

	// Reset to High and try estimated = 750_000 → fits Mid.
	ls.SetManualLayer(track.LayerHigh)
	ls.SetMode(ModeAuto)
	clearHold(ls)
	layer, changed = ls.UpdateBitrate(750_000)
	if !changed {
		t.Fatal("expected downgrade")
	}
	if layer != track.LayerMid {
		t.Fatalf("expected LayerMid for 750_000 bps, got %v", layer)
	}
}

// TestNotifyFallback verifies that NotifyFallback updates currentLayer.
func TestNotifyFallback(t *testing.T) {
	ls := defaultSelector()
	ls.UpdateLayerBitrate(track.LayerMid, 1_000_000)
	// Upgrade to Mid first.
	clearHold(ls)
	ls.UpdateBitrate(1_200_001)
	if ls.CurrentLayer() != track.LayerMid {
		t.Fatal("expected LayerMid after upgrade")
	}

	// Simulate health monitor fallback to Low.
	ls.NotifyFallback(track.LayerLow)
	if ls.CurrentLayer() != track.LayerLow {
		t.Fatalf("expected LayerLow after NotifyFallback, got %v", ls.CurrentLayer())
	}
}

// TestLayerLowIsFloor verifies that downgrade never goes below LayerLow.
func TestLayerLowIsFloor(t *testing.T) {
	ls := defaultSelector()
	ls.UpdateLayerBitrate(track.LayerLow, 300_000)
	// Already at Low; bandwidth below 80% of Low.
	clearHold(ls)
	layer, changed := ls.UpdateBitrate(100)
	if changed {
		t.Fatalf("should not downgrade below LayerLow, got layer=%v", layer)
	}
	if layer != track.LayerLow {
		t.Fatalf("expected LayerLow floor, got %v", layer)
	}
}

// TestSetModeAutoAfterManual verifies that switching back to ModeAuto
// re-enables automatic layer selection.
func TestSetModeAutoAfterManual(t *testing.T) {
	ls := defaultSelector()
	ls.UpdateLayerBitrate(track.LayerMid, 1_000_000)
	ls.SetManualLayer(track.LayerLow)

	// In manual mode, upgrade should not happen.
	clearHold(ls)
	_, changed := ls.UpdateBitrate(1_200_001)
	if changed {
		t.Fatal("expected no change in manual mode")
	}

	// Switch back to auto.
	ls.SetMode(ModeAuto)
	clearHold(ls)
	layer, changed := ls.UpdateBitrate(1_200_001)
	if !changed {
		t.Fatal("expected upgrade after switching to auto mode")
	}
	if layer != track.LayerMid {
		t.Fatalf("expected LayerMid after auto upgrade, got %v", layer)
	}
}
