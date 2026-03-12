package room

import "github.com/pion/rtp"

// Rewriter rewrites the SequenceNumber and Timestamp of RTP packets so that
// packets forwarded from multiple publishers appear as a single continuous
// stream to subscribers. SSRC is intentionally left unchanged because pion
// sets it automatically when calling WriteRTP.
type Rewriter struct {
	seqNum          uint16
	tsOffset        uint32
	firstTS         uint32
	firstTSReceived bool
	lastTS          uint32
}

// NewRewriter returns a Rewriter whose next SequenceNumber will be initialSeqNum.
func NewRewriter(initialSeqNum uint16) *Rewriter {
	return &Rewriter{
		seqNum: initialSeqNum,
	}
}

// Rewrite rewrites the SequenceNumber and Timestamp fields of pkt in-place.
// The payload and all other header fields are left unchanged.
func (r *Rewriter) Rewrite(pkt *rtp.Packet) {
	// Assign the next sequence number and then increment for the next call.
	pkt.Header.SequenceNumber = r.seqNum
	r.seqNum++

	// On the first packet, record the source timestamp as the baseline.
	if !r.firstTSReceived {
		r.firstTS = pkt.Header.Timestamp
		r.firstTSReceived = true
	}

	// Rewrite the timestamp as an offset from the first packet's timestamp.
	pkt.Header.Timestamp = pkt.Header.Timestamp - r.firstTS + r.tsOffset

	// Track the last rewritten timestamp for layer switch continuity.
	r.lastTS = pkt.Header.Timestamp
}

// SwitchLayer prepares the Rewriter for a layer switch. The next packet
// received will establish a new timestamp baseline, and tsOffset is set to
// lastTS+1 so the new layer's timestamps continue monotonically from the
// previous layer's last rewritten timestamp.
func (r *Rewriter) SwitchLayer() {
	r.tsOffset = r.lastTS + 1
	r.firstTSReceived = false
}
