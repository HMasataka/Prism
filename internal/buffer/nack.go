package buffer

import (
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"golang.org/x/time/rate"
)

// NACKHandler handles retransmission of RTP packets in response to NACK
// requests from subscribers. It uses a rate limiter to prevent flooding.
type NACKHandler struct {
	buffer  *RTPBuffer
	limiter *rate.Limiter
	seqMap  *SeqMap
}

// NewNACKHandler creates a NACKHandler. rateLimit is the maximum number of
// retransmissions per second.
func NewNACKHandler(buffer *RTPBuffer, seqMap *SeqMap, rateLimit int) *NACKHandler {
	return &NACKHandler{
		buffer:  buffer,
		limiter: rate.NewLimiter(rate.Limit(rateLimit), rateLimit),
		seqMap:  seqMap,
	}
}

// HandleNACK processes a TransportLayerNack RTCP packet by retransmitting the
// requested packets. For each NACK'd sequence number:
//  1. The rewritten sequence number is reverse-mapped to the original via SeqMap.
//  2. The original packet is fetched from RTPBuffer.
//  3. A rate limiter controls the retransmission rate.
//  4. A clone is sent with the rewritten sequence number via writeRTP.
//
// Returns the number of packets retransmitted and needsPLI which is true when
// 50% or more of the NACK'd packets were not found in the buffer.
func (h *NACKHandler) HandleNACK(nack *rtcp.TransportLayerNack, writeRTP func(*rtp.Packet) error) (int, bool) {
	retransmitted := 0
	total := 0
	bufferMisses := 0
	for _, pair := range nack.Nacks {
		for _, rewrittenSeq := range pair.PacketList() {
			total++
			originalSeq, ok := h.seqMap.OriginalSeqNum(rewrittenSeq)
			if !ok {
				bufferMisses++
				continue
			}
			pkt, ok := h.buffer.Get(originalSeq)
			if !ok {
				bufferMisses++
				continue
			}
			if !h.limiter.Allow() {
				continue
			}
			// Clone the packet so the stored copy is not mutated.
			clone := &rtp.Packet{
				Header:  pkt.Header,
				Payload: pkt.Payload,
			}
			clone.Header.SequenceNumber = rewrittenSeq
			if err := writeRTP(clone); err != nil {
				continue
			}
			retransmitted++
		}
	}
	needsPLI := total > 0 && bufferMisses*2 >= total
	return retransmitted, needsPLI
}
