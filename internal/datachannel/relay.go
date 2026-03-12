package datachannel

import (
	"log/slog"
	"sort"
	"sync"

	"github.com/pion/webrtc/v4"
)

// LabelFilter is a predicate that decides whether a DataChannel label should
// be relayed. Return true to allow, false to drop.
type LabelFilter func(label string) bool

// AllowAll is a LabelFilter that permits every label.
func AllowAll(_ string) bool { return true }

// Relay performs fan-out DataChannel message delivery from a publisher to
// all registered subscriber DataChannels. It is safe for concurrent use.
//
// channels layout: peerID -> label -> *webrtc.DataChannel
type Relay struct {
	mu           sync.RWMutex
	channels     map[string]map[string]*webrtc.DataChannel
	filter       LabelFilter
	activeLabels map[string]struct{}
}

// NewRelay returns a new Relay. If filter is nil, AllowAll is used.
func NewRelay(filter LabelFilter) *Relay {
	if filter == nil {
		filter = AllowAll
	}
	return &Relay{
		channels:     make(map[string]map[string]*webrtc.DataChannel),
		filter:       filter,
		activeLabels: make(map[string]struct{}),
	}
}

// Filter reports whether the given label is permitted by the Relay's LabelFilter.
func (r *Relay) Filter(label string) bool {
	return r.filter(label)
}

// RegisterSubscriberChannel stores dc as the subscriber-side DataChannel for
// the given peerID and label. A second call with the same (peerID, label)
// overwrites the previous entry.
func (r *Relay) RegisterSubscriberChannel(peerID, label string, dc *webrtc.DataChannel) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.channels[peerID] == nil {
		r.channels[peerID] = make(map[string]*webrtc.DataChannel)
	}
	r.channels[peerID][label] = dc
}

// RemovePeer removes all subscriber channels registered for peerID.
func (r *Relay) RemovePeer(peerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.channels, peerID)
}

// Broadcast delivers msg to every subscriber DataChannel whose label matches
// label, excluding senderID. DataChannels that are not in the Open state are
// skipped. Send errors are logged at Warn level.
func (r *Relay) Broadcast(senderID, label string, msg webrtc.DataChannelMessage) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for peerID, labels := range r.channels {
		if peerID == senderID {
			continue
		}
		dc, ok := labels[label]
		if !ok {
			continue
		}
		if dc.ReadyState() != webrtc.DataChannelStateOpen {
			continue
		}
		var err error
		if msg.IsString {
			err = dc.SendText(string(msg.Data))
		} else {
			err = dc.Send(msg.Data)
		}
		if err != nil {
			slog.Warn("datachannel: failed to send message",
				"peerID", peerID, "label", label, "error", err)
		}
	}
}

// AddActiveLabel records label as an active DataChannel label. Duplicate calls
// for the same label are no-ops.
func (r *Relay) AddActiveLabel(label string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.activeLabels[label] = struct{}{}
}

// ActiveLabels returns a sorted slice of currently active DataChannel labels.
func (r *Relay) ActiveLabels() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	labels := make([]string, 0, len(r.activeLabels))
	for l := range r.activeLabels {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	return labels
}
