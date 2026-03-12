package vp9

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/pion/rtp"
)

// ErrInvalidLayer is returned when spatial or temporal layer values exceed the allowed maximum.
var ErrInvalidLayer = errors.New("vp9: layer value out of range (maxSpatial<=3, maxTemporal<=7)")

// layerTarget holds a pair of maxSpatialLayer and maxTemporalLayer.
type layerTarget struct {
	spatial  uint8
	temporal uint8
}

// SVCFilter filters VP9 RTP packets by spatial and temporal layer.
// It tracks forwarded frames per PictureID to correctly handle D-bit dependencies.
type SVCFilter struct {
	mu      sync.RWMutex
	current layerTarget
	pending layerTarget
	hasPending    bool
	needsPLI      bool
	pendingSetAt  time.Time
	pendingRetries int

	// forwarded is a ring buffer indexed by pictureID % 256.
	// Each element is a bitmask of forwarded SIDs for that pictureID slot.
	forwarded [256]uint8
}

// NewSVCFilter creates a new SVCFilter with the given maximum spatial and temporal layers.
// maxSpatial must be 0-3, maxTemporal must be 0-7.
func NewSVCFilter(maxSpatial, maxTemporal uint8) (*SVCFilter, error) {
	if maxSpatial > 3 || maxTemporal > 7 {
		return nil, ErrInvalidLayer
	}
	return &SVCFilter{
		current: layerTarget{spatial: maxSpatial, temporal: maxTemporal},
	}, nil
}

// SetTargetLayers queues a layer target change. The change takes effect when
// the next keyframe arrives. A PLI is flagged so the caller can request one.
// Returns ErrInvalidLayer if maxSpatial > 3 or maxTemporal > 7.
func (f *SVCFilter) SetTargetLayers(maxSpatial, maxTemporal uint8) error {
	if maxSpatial > 3 || maxTemporal > 7 {
		return ErrInvalidLayer
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending = layerTarget{spatial: maxSpatial, temporal: maxTemporal}
	f.hasPending = true
	f.needsPLI = true
	f.pendingSetAt = time.Now()
	f.pendingRetries = 0
	return nil
}

// NeedsPLI reports whether a PLI should be sent to the remote. It returns true
// exactly once per SetTargetLayers call, then resets to false.
func (f *SVCFilter) NeedsPLI() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.needsPLI {
		f.needsPLI = false
		return true
	}
	return false
}

// Allow returns true if the packet should be forwarded.
// It parses the VP9 payload descriptor and applies TID/SID filtering and
// D-bit dependency checks.
func (f *SVCFilter) Allow(pkt *rtp.Packet) bool {
	if pkt == nil || len(pkt.Payload) == 0 {
		return false
	}

	desc, err := Parse(pkt.Payload)
	if err != nil {
		// Cannot parse descriptor: drop.
		return false
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	// On keyframe, promote pending target to current.
	if desc.IsKeyframe && f.hasPending {
		f.current = f.pending
		f.hasPending = false
		f.pendingRetries = 0
	}

	// If pending and no keyframe yet, check for timeout.
	if f.hasPending && !desc.IsKeyframe {
		if time.Since(f.pendingSetAt) > 5*time.Second {
			if f.pendingRetries < 3 {
				f.needsPLI = true
				f.pendingSetAt = time.Now()
				f.pendingRetries++
			} else {
				slog.Error("svc: keyframe not received after retries, discarding pending target",
					"pendingRetries", f.pendingRetries)
				f.hasPending = false
				f.pendingRetries = 0
			}
		}
	}

	cur := f.current

	// Drop if TID or SID exceeds the current target.
	if desc.TID > cur.temporal {
		return false
	}
	if desc.SID > cur.spatial {
		return false
	}

	// D-bit dependency check: if D=1 and SID>0, the SID-1 layer must have been
	// forwarded for this pictureID.
	if desc.D && desc.SID > 0 && desc.HasPictureID {
		slot := desc.PictureID % 256
		lowerSID := desc.SID - 1
		if f.forwarded[slot]&(1<<lowerSID) == 0 {
			// Lower layer not forwarded for this pictureID; drop.
			return false
		}
	}

	// Record this SID as forwarded for this pictureID.
	if desc.HasPictureID {
		slot := desc.PictureID % 256
		if desc.StartOfFrame && desc.SID == 0 {
			// Clear the slot on the first packet of a new frame to avoid stale data.
			f.forwarded[slot] = 0
		}
		f.forwarded[slot] |= 1 << desc.SID
	}

	return true
}
