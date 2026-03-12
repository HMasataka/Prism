package track

import (
	"errors"
	"fmt"
	"sync"
)

// Layer represents a simulcast quality layer.
type Layer int

const (
	LayerLow  Layer = iota // lowest quality
	LayerMid               // medium quality
	LayerHigh              // highest quality
)

// maxLayers is the maximum number of simulcast layers supported.
const maxLayers = 3

// String returns the human-readable name of the layer.
func (l Layer) String() string {
	switch l {
	case LayerLow:
		return "low"
	case LayerMid:
		return "mid"
	case LayerHigh:
		return "high"
	default:
		return fmt.Sprintf("layer(%d)", int(l))
	}
}

// ParseLayer converts a string ("low", "mid", "high") to its Layer value.
// Returns an error if the string is not recognised.
func ParseLayer(s string) (Layer, error) {
	switch s {
	case "low":
		return LayerLow, nil
	case "mid":
		return LayerMid, nil
	case "high":
		return LayerHigh, nil
	default:
		return 0, fmt.Errorf("track: unknown layer %q", s)
	}
}

// LayerMapping associates a RID string and SSRC with a Layer.
type LayerMapping struct {
	RID   string
	SSRC  uint32
	Layer Layer
}

// LayerTable maintains bidirectional mappings between RID, SSRC, and Layer.
// It is safe for concurrent use.
type LayerTable struct {
	mu     sync.RWMutex
	layers map[Layer]*LayerMapping
	byRID  map[string]Layer
	bySSRC map[uint32]Layer
}

// NewLayerTable returns an empty LayerTable.
func NewLayerTable() *LayerTable {
	return &LayerTable{
		layers: make(map[Layer]*LayerMapping),
		byRID:  make(map[string]Layer),
		bySSRC: make(map[uint32]Layer),
	}
}

// ErrTooManyLayers is returned when Add is called after all three layers are
// already registered.
var ErrTooManyLayers = errors.New("track: layer table full (max 3 layers)")

// Add registers a new RID/SSRC → Layer mapping.
// It returns ErrTooManyLayers if a fourth mapping would be added.
func (lt *LayerTable) Add(rid string, ssrc uint32, layer Layer) error {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if len(lt.layers) >= maxLayers {
		return ErrTooManyLayers
	}
	m := &LayerMapping{RID: rid, SSRC: ssrc, Layer: layer}
	lt.layers[layer] = m
	lt.byRID[rid] = layer
	lt.bySSRC[ssrc] = layer
	return nil
}

// LayerForRID returns the Layer associated with the given RID.
func (lt *LayerTable) LayerForRID(rid string) (Layer, bool) {
	lt.mu.RLock()
	defer lt.mu.RUnlock()
	l, ok := lt.byRID[rid]
	return l, ok
}

// LayerForSSRC returns the Layer associated with the given SSRC.
func (lt *LayerTable) LayerForSSRC(ssrc uint32) (Layer, bool) {
	lt.mu.RLock()
	defer lt.mu.RUnlock()
	l, ok := lt.bySSRC[ssrc]
	return l, ok
}

// SSRCForLayer returns the SSRC registered for the given Layer.
func (lt *LayerTable) SSRCForLayer(layer Layer) (uint32, bool) {
	lt.mu.RLock()
	defer lt.mu.RUnlock()
	m, ok := lt.layers[layer]
	if !ok {
		return 0, false
	}
	return m.SSRC, true
}
