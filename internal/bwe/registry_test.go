package bwe

import (
	"testing"

	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/rtcp"
)

// mockEstimator is a test double for cc.BandwidthEstimator.
type mockEstimator struct {
	targetBitrate int
	callback      func(bitrate int)
}

func (m *mockEstimator) AddStream(info *interceptor.StreamInfo, writer interceptor.RTPWriter) interceptor.RTPWriter {
	return writer
}

func (m *mockEstimator) WriteRTCP(pkts []rtcp.Packet, attrs interceptor.Attributes) error {
	return nil
}

func (m *mockEstimator) GetTargetBitrate() int {
	return m.targetBitrate
}

func (m *mockEstimator) OnTargetBitrateChange(f func(bitrate int)) {
	m.callback = f
}

func (m *mockEstimator) GetStats() map[string]any {
	return nil
}

func (m *mockEstimator) Close() error {
	return nil
}

// ensure mockEstimator satisfies the interface at compile time.
var _ cc.BandwidthEstimator = (*mockEstimator)(nil)

func TestBWERegistry_RegisterUnregister(t *testing.T) {
	r := NewBWERegistry()

	est := &mockEstimator{targetBitrate: 1_000_000}
	r.Register("peer1", est)

	if got := r.MinBitrate(); got != 1_000_000 {
		t.Fatalf("expected 1000000, got %d", got)
	}

	r.Unregister("peer1")

	if got := r.MinBitrate(); got != 0 {
		t.Fatalf("expected 0 after unregister, got %d", got)
	}
}

func TestBWERegistry_OnBitrateChange(t *testing.T) {
	r := NewBWERegistry()

	est := &mockEstimator{targetBitrate: 500_000}
	r.Register("peer1", est)

	var gotPeerID string
	var gotBitrate int
	r.OnBitrateChange(func(peerID string, bitrate int) {
		gotPeerID = peerID
		gotBitrate = bitrate
	})

	// Simulate a bitrate change notification from the estimator.
	est.callback(750_000)

	if gotPeerID != "peer1" {
		t.Errorf("expected peerID peer1, got %q", gotPeerID)
	}
	if gotBitrate != 750_000 {
		t.Errorf("expected bitrate 750000, got %d", gotBitrate)
	}
}

func TestBWERegistry_MinBitrate_NoEstimators(t *testing.T) {
	r := NewBWERegistry()

	if got := r.MinBitrate(); got != 0 {
		t.Fatalf("expected 0 for empty registry, got %d", got)
	}
}

func TestBWERegistry_MinBitrate_ExcludesZero(t *testing.T) {
	r := NewBWERegistry()

	// peer1 returns 0 (should be excluded), peer2 returns 2_000_000.
	r.Register("peer1", &mockEstimator{targetBitrate: 0})
	r.Register("peer2", &mockEstimator{targetBitrate: 2_000_000})

	if got := r.MinBitrate(); got != 2_000_000 {
		t.Fatalf("expected 2000000 (excluding zero), got %d", got)
	}
}

func TestBWERegistry_MinBitrate_MultipleEstimators(t *testing.T) {
	r := NewBWERegistry()

	r.Register("peer1", &mockEstimator{targetBitrate: 3_000_000})
	r.Register("peer2", &mockEstimator{targetBitrate: 1_500_000})
	r.Register("peer3", &mockEstimator{targetBitrate: 2_000_000})

	if got := r.MinBitrate(); got != 1_500_000 {
		t.Fatalf("expected minimum 1500000, got %d", got)
	}
}

func TestBWERegistry_MinBitrate_AllZero(t *testing.T) {
	r := NewBWERegistry()

	r.Register("peer1", &mockEstimator{targetBitrate: 0})
	r.Register("peer2", &mockEstimator{targetBitrate: 0})

	if got := r.MinBitrate(); got != 0 {
		t.Fatalf("expected 0 when all estimators report 0, got %d", got)
	}
}

func TestBWERegistry_OnBitrateChange_MultipleListeners(t *testing.T) {
	r := NewBWERegistry()

	est := &mockEstimator{targetBitrate: 1_000_000}
	r.Register("peer1", est)

	count := 0
	r.OnBitrateChange(func(peerID string, bitrate int) { count++ })
	r.OnBitrateChange(func(peerID string, bitrate int) { count++ })

	est.callback(800_000)

	if count != 2 {
		t.Fatalf("expected 2 listener calls, got %d", count)
	}
}
