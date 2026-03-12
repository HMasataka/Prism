package room

import (
	"context"
	"testing"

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
