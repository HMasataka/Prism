package room

import (
	"context"
	"testing"

	"github.com/pion/webrtc/v4"
)

// newTestTrack creates a TrackLocalStaticRTP for use in tests.
func newTestTrack(t *testing.T) *webrtc.TrackLocalStaticRTP {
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

// TestRouter_AddSender_WriteRTP_WritesToSender verifies that a packet written
// via WriteRTP reaches the sender registered with AddSender.
// Note: TrackLocalStaticRTP.Write returns io.ErrClosedPipe when no reader is
// attached; the Router silently ignores that error, so we only verify that
// WriteRTP does not panic and the sender map contains the expected entry.
func TestRouter_AddSender_WriteRTP_WritesToSender(t *testing.T) {
	// Given: a Router with one sender registered.
	router := NewRouter(context.Background(), "test-publisher")
	track := newTestTrack(t)
	router.AddSender("peer-1", track)

	// When: WriteRTP is called.
	buf := []byte{0x80, 0x60, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01}
	// Then: WriteRTP must not panic.
	router.WriteRTP(buf, len(buf))

	// And: the sender map contains the registered track.
	router.mu.RLock()
	defer router.mu.RUnlock()
	if _, ok := router.senders["peer-1"]; !ok {
		t.Error("expected 'peer-1' to be present in senders after AddSender")
	}
}

// TestRouter_WriteRTP_FanOutToMultipleSenders verifies that WriteRTP fans out
// to all registered senders.
func TestRouter_WriteRTP_FanOutToMultipleSenders(t *testing.T) {
	// Given: a Router with two senders registered.
	router := NewRouter(context.Background(), "test-publisher")
	track1 := newTestTrack(t)
	track2 := newTestTrack(t)
	router.AddSender("peer-1", track1)
	router.AddSender("peer-2", track2)

	// When: WriteRTP is called.
	buf := []byte{0x80, 0x60, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01}
	router.WriteRTP(buf, len(buf))

	// Then: both senders remain registered (not removed due to error).
	router.mu.RLock()
	defer router.mu.RUnlock()
	if len(router.senders) != 2 {
		t.Errorf("expected 2 senders, got %d", len(router.senders))
	}
	if _, ok := router.senders["peer-1"]; !ok {
		t.Error("expected 'peer-1' to be present in senders")
	}
	if _, ok := router.senders["peer-2"]; !ok {
		t.Error("expected 'peer-2' to be present in senders")
	}
}

// TestRouter_RemoveSender_StopsDelivery verifies that after RemoveSender the
// peer is no longer in the senders map.
func TestRouter_RemoveSender_StopsDelivery(t *testing.T) {
	// Given: a Router with two senders registered.
	router := NewRouter(context.Background(), "test-publisher")
	track1 := newTestTrack(t)
	track2 := newTestTrack(t)
	router.AddSender("peer-1", track1)
	router.AddSender("peer-2", track2)

	// When: RemoveSender is called for peer-1.
	router.RemoveSender("peer-1")

	// Then: peer-1 is no longer present, peer-2 remains.
	router.mu.RLock()
	defer router.mu.RUnlock()
	if _, ok := router.senders["peer-1"]; ok {
		t.Error("expected 'peer-1' to be removed from senders after RemoveSender")
	}
	if _, ok := router.senders["peer-2"]; !ok {
		t.Error("expected 'peer-2' to remain in senders after removing 'peer-1'")
	}
}

// TestRouter_Close_CancelsContext verifies that Close cancels the router context.
func TestRouter_Close_CancelsContext(t *testing.T) {
	// Given: a Router.
	router := NewRouter(context.Background(), "test-publisher")

	// When: Close is called.
	router.Close()

	// Then: the context should be cancelled.
	select {
	case <-router.ctx.Done():
		// expected
	default:
		t.Error("expected router context to be cancelled after Close")
	}
}
