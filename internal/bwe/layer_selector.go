package bwe

import (
	"sync"
	"time"

	"github.com/HMasataka/Prism/internal/track"
)

// Mode represents the layer selection mode.
type Mode int

const (
	// ModeAuto selects layers automatically based on bandwidth estimation.
	ModeAuto Mode = iota
	// ModeManual disables automatic layer selection.
	ModeManual
)

// LayerSelectorConfig holds configuration for LayerSelector.
type LayerSelectorConfig struct {
	// HysteresisUp is the multiplier applied to the next-higher layer's bitrate
	// before upgrading. Default: 1.2
	HysteresisUp float64
	// HysteresisDown is the multiplier applied to the current layer's bitrate
	// before downgrading. Default: 0.8
	HysteresisDown float64
	// MinHoldDuration is the minimum time between layer switches. Default: 2s
	MinHoldDuration time.Duration
}

// DefaultLayerSelectorConfig returns a LayerSelectorConfig with default values.
func DefaultLayerSelectorConfig() LayerSelectorConfig {
	return LayerSelectorConfig{
		HysteresisUp:    1.2,
		HysteresisDown:  0.8,
		MinHoldDuration: 2 * time.Second,
	}
}

// LayerSelector selects the optimal simulcast layer based on bandwidth
// estimation using hysteresis to avoid rapid layer switching.
type LayerSelector struct {
	mu           sync.Mutex
	config       LayerSelectorConfig
	mode         Mode
	currentLayer track.Layer
	lastSwitch   time.Time
	// layerBitrates is indexed by track.Layer value.
	// LayerLow=1, LayerMid=2, LayerHigh=3, so we need at least 4 slots.
	layerBitrates [4]int64
}

// NewLayerSelector returns a new LayerSelector with the given config.
func NewLayerSelector(cfg LayerSelectorConfig) *LayerSelector {
	return &LayerSelector{
		config:       cfg,
		mode:         ModeAuto,
		currentLayer: track.LayerLow,
	}
}

// SetMode switches the layer selection mode.
func (ls *LayerSelector) SetMode(m Mode) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.mode = m
}

// UpdateBitrate evaluates the estimated bandwidth and, when in auto mode,
// switches to the most appropriate layer.
//
// Returns the current (or new) layer and whether a switch occurred.
func (ls *LayerSelector) UpdateBitrate(estimated int) (newLayer track.Layer, changed bool) {
	ls.mu.Lock()
	defer ls.mu.Unlock()

	// 1. Manual mode: do nothing.
	if ls.mode == ModeManual {
		return ls.currentLayer, false
	}

	// 2. Hold duration guard.
	if time.Since(ls.lastSwitch) < ls.config.MinHoldDuration {
		return ls.currentLayer, false
	}

	est := int64(estimated)

	// 3. Try to upgrade: check if estimated > next higher layer bitrate * HysteresisUp.
	if ls.currentLayer < track.LayerHigh {
		nextLayer := ls.currentLayer + 1
		threshold := int64(float64(ls.layerBitrates[nextLayer]) * ls.config.HysteresisUp)
		if ls.layerBitrates[nextLayer] > 0 && est > threshold {
			ls.currentLayer = nextLayer
			ls.lastSwitch = time.Now()
			return ls.currentLayer, true
		}
	}

	// 4. Try to downgrade: if estimated < current layer bitrate * HysteresisDown,
	// select the highest layer whose bitrate fits within estimated bandwidth.
	if ls.currentLayer > track.LayerLow {
		threshold := int64(float64(ls.layerBitrates[ls.currentLayer]) * ls.config.HysteresisDown)
		if ls.layerBitrates[ls.currentLayer] > 0 && est < threshold {
			// Find the highest layer that fits.
			best := track.LayerLow
			for l := track.LayerHigh; l >= track.LayerLow; l-- {
				if ls.layerBitrates[l] == 0 {
					continue
				}
				if est >= ls.layerBitrates[l] {
					best = l
					break
				}
			}
			// Only switch if the target layer is different from current.
			if best != ls.currentLayer {
				ls.currentLayer = best
				ls.lastSwitch = time.Now()
				return ls.currentLayer, true
			}
		}
	}

	return ls.currentLayer, false
}

// UpdateLayerBitrate stores the measured bitrate for a layer, typically
// provided by BitrateProbe.
func (ls *LayerSelector) UpdateLayerBitrate(layer track.Layer, bps int64) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if layer >= track.LayerLow && int(layer) < len(ls.layerBitrates) {
		ls.layerBitrates[layer] = bps
	}
}

// SetManualLayer switches to ModeManual and sets the current layer.
func (ls *LayerSelector) SetManualLayer(l track.Layer) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.mode = ModeManual
	ls.currentLayer = l
}

// NotifyFallback synchronises the current layer after a health-monitor
// fallback event.
func (ls *LayerSelector) NotifyFallback(l track.Layer) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	ls.currentLayer = l
}

// CurrentLayer returns the currently selected layer.
func (ls *LayerSelector) CurrentLayer() track.Layer {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.currentLayer
}
