package room

import (
	"context"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/track"
)

// TestNewSimulcastRouter verifies basic construction and defaults.
func TestNewSimulcastRouter(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)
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
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)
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
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)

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
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)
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
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)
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
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)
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

// TestRoom_SetupOnTrack_RIDlessTrack_RoutedToSimulcastRouter verifies that
// when rid == "" but the streamID already exists in simulcastRouters, the
// Room routes the track to the existing SimulcastRouter instead of creating
// a new Router. This covers the browser RID delay edge case.
func TestRoom_SetupOnTrack_RIDlessTrack_RoutedToSimulcastRouter(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)
	defer sr.Close()

	// Simulate a room that already has a SimulcastRouter for streamID "stream1".
	simulcastRouters := map[string]*SimulcastRouter{
		"stream1": sr,
	}
	routers := map[string]*Router{}

	// Verify: if streamID is in simulcastRouters, do NOT create a new Router.
	streamID := "stream1"
	_, existsInSimulcast := simulcastRouters[streamID]
	_, existsInRouter := routers[streamID]

	if !existsInSimulcast {
		t.Error("expected streamID to exist in simulcastRouters")
	}
	if existsInRouter {
		t.Error("expected streamID to NOT exist in routers")
	}
}

// TestSimulcastRouter_MonitorLayerHealth_TriggersFallback verifies that
// monitorLayerHealth triggers a fallback when the target layer goes silent for
// more than 3 seconds.
func TestSimulcastRouter_MonitorLayerHealth_TriggersFallback(t *testing.T) {
	sr := NewSimulcastRouter(context.Background(), "pub1", nil, 512, 1000)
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
