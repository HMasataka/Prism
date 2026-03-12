package rtcp

import (
	"log/slog"
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"golang.org/x/time/rate"
)

// Handler handles RTCP feedback messages (PLI, FIR) forwarded from subscribers
// to the publisher PeerConnection. It throttles PLI to avoid overwhelming the
// publisher with keyframe requests.
type Handler struct {
	pliThrottle    *rate.Limiter
	lastFIRSeqNum  map[uint32]uint8
	mu             sync.Mutex
	pubPC          *webrtc.PeerConnection
}

// NewHandler creates an Handler. pliInterval is the minimum duration between
// PLI requests forwarded to pubPC.
func NewHandler(pliInterval time.Duration, pubPC *webrtc.PeerConnection) *Handler {
	return &Handler{
		pliThrottle:   rate.NewLimiter(rate.Every(pliInterval), 1),
		lastFIRSeqNum: make(map[uint32]uint8),
		pubPC:         pubPC,
	}
}

// ForwardPLI forwards a PLI for the given SSRC to the publisher PC, subject
// to the PLI throttle interval. Returns true if the PLI was forwarded.
func (h *Handler) ForwardPLI(ssrc uint32) bool {
	if !h.pliThrottle.Allow() {
		return false
	}
	pli := &rtcp.PictureLossIndication{MediaSSRC: ssrc}
	if err := h.pubPC.WriteRTCP([]rtcp.Packet{pli}); err != nil {
		slog.Warn("rtcp handler: failed to forward PLI", "ssrc", ssrc, "error", err)
		return false
	}
	return true
}

// ForwardFIR forwards a FullIntraRequest to the publisher PC. Duplicate FIR
// entries (same SSRC and sequence number as or before the last seen) are
// dropped. Returns true if at least one FIR entry was forwarded.
func (h *Handler) ForwardFIR(fir *rtcp.FullIntraRequest) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	var entries []rtcp.FIREntry
	for _, e := range fir.FIR {
		last, seen := h.lastFIRSeqNum[e.SSRC]
		if seen && e.SequenceNumber <= last {
			continue
		}
		h.lastFIRSeqNum[e.SSRC] = e.SequenceNumber
		entries = append(entries, e)
	}

	if len(entries) == 0 {
		return false
	}

	newFIR := &rtcp.FullIntraRequest{
		MediaSSRC: fir.MediaSSRC,
		FIR:       entries,
	}
	if err := h.pubPC.WriteRTCP([]rtcp.Packet{newFIR}); err != nil {
		slog.Warn("rtcp handler: failed to forward FIR", "error", err)
		return false
	}
	return true
}
