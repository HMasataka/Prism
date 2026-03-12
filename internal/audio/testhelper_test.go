//go:build audiomix

package audio

import (
	"gopkg.in/hraban/opus.v2"
)

// newTestEncoder creates a VoIP Opus encoder for generating test packets.
func newTestEncoder(frameSizeMs int) (*opus.Encoder, error) {
	return opus.NewEncoder(opusSampleRate, opusChannels, opus.AppVoIP)
}
