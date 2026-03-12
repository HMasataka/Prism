//go:build audiomix

package audio

import (
	"github.com/pion/webrtc/v4"
	"gopkg.in/hraban/opus.v2"
)

// newTestEncoder creates a VoIP Opus encoder for generating test packets.
func newTestEncoder() (*opus.Encoder, error) {
	return opus.NewEncoder(opusSampleRate, opusChannels, opus.AppVoIP)
}

// newNopTrack creates a TrackLocalStaticRTP that accepts writes but discards
// all data. Useful for benchmarks and tests where no real PeerConnection is needed.
func newNopTrack() (*webrtc.TrackLocalStaticRTP, error) {
	return webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus},
		"audio-bench",
		"prism-bench",
	)
}
