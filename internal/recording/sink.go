//go:build recording && !audiomix

package recording

import "github.com/pion/rtp"

// sinkImpl implements RecordingSink by forwarding packets to a trackRecorder via a channel.
type sinkImpl struct {
	recorder *trackRecorder
}

// WriteRTP enqueues pkt for writing. Drops the packet if the channel is full to avoid blocking.
func (s *sinkImpl) WriteRTP(pkt *rtp.Packet, _ string) {
	select {
	case s.recorder.ch <- pkt:
	default:
		// Channel full; drop packet to avoid blocking ForwardPackets.
	}
}

// Close stops the sink's underlying track recorder.
func (s *sinkImpl) Close() error {
	return s.recorder.close()
}
