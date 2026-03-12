// Package bwe provides bandwidth estimation utilities for simulcast layer selection.
package bwe

import (
	"sync"
	"time"

	"github.com/HMasataka/Prism/internal/track"
)

// entry records a single packet observation: when it arrived and how many bytes it carried.
type entry struct {
	at    time.Time
	bytes int
}

// rateBucket is a ring-buffer that accumulates per-packet observations for one layer.
// The capacity is fixed at bucketSize slots; older entries are overwritten as new ones arrive.
const bucketSize = 512

type rateBucket struct {
	mu    sync.Mutex
	slots [bucketSize]entry
	head  int // next write position (mod bucketSize)
	count int // number of valid entries (capped at bucketSize)
}

// record appends a new observation. The critical section covers only the slot write.
func (b *rateBucket) record(at time.Time, bytes int) {
	b.mu.Lock()
	b.slots[b.head] = entry{at: at, bytes: bytes}
	b.head = (b.head + 1) % bucketSize
	if b.count < bucketSize {
		b.count++
	}
	b.mu.Unlock()
}

// sum returns the total bytes recorded within the given window ending at now,
// along with the actual span of the oldest qualifying entry to now (used for bps calculation).
func (b *rateBucket) sum(now time.Time, window time.Duration) (totalBytes int64, span time.Duration) {
	cutoff := now.Add(-window)

	b.mu.Lock()
	count := b.count
	head := b.head
	// Snapshot the relevant entries while holding the lock.
	snapshot := make([]entry, count)
	for i := 0; i < count; i++ {
		idx := (head - count + i + bucketSize) % bucketSize
		snapshot[i] = b.slots[idx]
	}
	b.mu.Unlock()

	var oldest time.Time
	for _, e := range snapshot {
		if e.at.Before(cutoff) {
			continue
		}
		totalBytes += int64(e.bytes)
		if oldest.IsZero() || e.at.Before(oldest) {
			oldest = e.at
		}
	}
	if oldest.IsZero() || totalBytes == 0 {
		return 0, 0
	}
	span = now.Sub(oldest)
	return totalBytes, span
}

// BitrateProbe measures the per-layer receive bitrate using a sliding time window.
// It is safe for concurrent use.
type BitrateProbe struct {
	window  time.Duration
	buckets [track.LayerHigh + 1]rateBucket
}

// NewBitrateProbe returns a BitrateProbe with the given measurement window.
// A window of 0 defaults to 1 second.
func NewBitrateProbe(window time.Duration) *BitrateProbe {
	if window <= 0 {
		window = time.Second
	}
	return &BitrateProbe{window: window}
}

// RecordPacket records that a packet of the given size (in bytes) was received
// on the specified layer. The call is deliberately lightweight: the critical
// section is a single slot write inside rateBucket.record.
func (p *BitrateProbe) RecordPacket(layer track.Layer, bytes int) {
	if layer < track.LayerLow || layer > track.LayerHigh {
		return
	}
	p.buckets[layer].record(time.Now(), bytes)
}

// Bitrate returns the estimated receive bitrate for the given layer in bits per
// second. It considers only packets recorded within the configured window.
// Returns 0 if no packets have been recorded within the window.
func (p *BitrateProbe) Bitrate(layer track.Layer) int64 {
	if layer < track.LayerLow || layer > track.LayerHigh {
		return 0
	}
	now := time.Now()
	totalBytes, span := p.buckets[layer].sum(now, p.window)
	if totalBytes == 0 || span <= 0 {
		return 0
	}
	// Convert bytes/span to bits per second.
	return int64(float64(totalBytes*8) / span.Seconds())
}
