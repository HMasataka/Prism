package recording

import "github.com/pion/rtp"

// RecordingSink receives RTP packets for a single track and writes them to a container file.
// Implementations must be safe for concurrent use.
type RecordingSink interface {
	// WriteRTP enqueues an RTP packet for writing. It must not block the caller.
	WriteRTP(pkt *rtp.Packet, codecMimeType string)
	// Close stops the sink and finalizes the output file.
	Close() error
}

// RecordingSession manages recording of all tracks in a room.
type RecordingSession interface {
	// AddTrack creates a RecordingSink for the given track and starts recording.
	AddTrack(trackID string, codecMimeType string) (RecordingSink, error)
	// RemoveTrack stops recording the specified track and finalizes its file.
	RemoveTrack(trackID string)
	// Stop stops the session and finalizes all track files.
	Stop() error
	// IsRecording reports whether the session is currently active.
	IsRecording() bool
}

// noOpSession is a no-op RecordingSession used when the recording build tag is absent.
type noOpSession struct{}

func (n *noOpSession) AddTrack(_ string, _ string) (RecordingSink, error) { return nil, nil }
func (n *noOpSession) RemoveTrack(_ string)                                {}
func (n *noOpSession) Stop() error                                         { return nil }
func (n *noOpSession) IsRecording() bool                                   { return false }

// NewNoOpSession returns a RecordingSession that does nothing.
// It is used as a placeholder when the recording build tag is absent.
func NewNoOpSession() RecordingSession {
	return &noOpSession{}
}
