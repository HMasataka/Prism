package bwe

import (
	"sync"

	"github.com/pion/interceptor/pkg/cc"
)

// BWERegistry manages per-subscriber BandwidthEstimators and notifies listeners on bitrate changes.
type BWERegistry struct {
	mu         sync.RWMutex
	estimators map[string]cc.BandwidthEstimator
	listeners  []func(peerID string, bitrate int)
}

// NewBWERegistry creates a new BWERegistry.
func NewBWERegistry() *BWERegistry {
	return &BWERegistry{
		estimators: make(map[string]cc.BandwidthEstimator),
	}
}

// Register adds an estimator for the given peerID and sets up a bitrate change callback.
func (r *BWERegistry) Register(peerID string, estimator cc.BandwidthEstimator) {
	r.mu.Lock()
	r.estimators[peerID] = estimator
	r.mu.Unlock()

	estimator.OnTargetBitrateChange(func(bitrate int) {
		r.mu.RLock()
		listeners := make([]func(peerID string, bitrate int), len(r.listeners))
		copy(listeners, r.listeners)
		r.mu.RUnlock()

		for _, fn := range listeners {
			fn(peerID, bitrate)
		}
	})
}

// Unregister removes the estimator for the given peerID.
func (r *BWERegistry) Unregister(peerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	delete(r.estimators, peerID)
}

// OnBitrateChange registers a listener that is called whenever any estimator's target bitrate changes.
func (r *BWERegistry) OnBitrateChange(fn func(peerID string, bitrate int)) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.listeners = append(r.listeners, fn)
}

// MinBitrate returns the minimum target bitrate across all registered estimators, excluding zeros.
// Returns 0 if there are no estimators or all report 0.
func (r *BWERegistry) MinBitrate() int {
	r.mu.RLock()
	defer r.mu.RUnlock()

	min := 0
	for _, estimator := range r.estimators {
		bps := estimator.GetTargetBitrate()
		if bps <= 0 {
			continue
		}
		if min == 0 || bps < min {
			min = bps
		}
	}

	return min
}
