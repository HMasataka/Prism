//go:build recording && !audiomix

package room

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/HMasataka/Prism/internal/recording"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/pkg/config"
)

// StartRecording starts server-side recording for the room using the provided config.
// Returns an error if recording is already in progress.
func (r *Room) StartRecording(cfg config.RecordingConfig) error {
	r.mu.Lock()
	if r.recording != nil {
		r.mu.Unlock()
		return errors.New("recording already in progress")
	}

	if err := os.MkdirAll(filepath.Join(cfg.OutputDir, r.ID), 0o755); err != nil {
		r.mu.Unlock()
		return err
	}

	session := recording.NewSession(r.ID, cfg.OutputDir, cfg.MaxDuration, cfg.MaxFileSize)
	r.recording = session

	// Set sink on all existing routers.
	for trackID, router := range r.routers {
		tl := router.TrackLocal()
		if tl == nil {
			continue
		}
		mimeType := tl.Codec().MimeType
		sink, err := session.AddTrack(trackID, mimeType)
		if err != nil {
			slog.Error("StartRecording: failed to add track", "trackID", trackID, "error", err)
			continue
		}
		if sink != nil {
			router.SetRecordingSink(sink)
		}
	}

	// Set sink on all existing simulcast routers.
	for streamID, sr := range r.simulcastRouters {
		tl := sr.TrackLocal()
		if tl == nil {
			continue
		}
		mimeType := tl.Codec().MimeType
		sink, err := session.AddTrack(streamID, mimeType)
		if err != nil {
			slog.Error("StartRecording: failed to add simulcast track", "streamID", streamID, "error", err)
			continue
		}
		if sink != nil {
			sr.SetRecordingSink(sink)
		}
	}

	// Collect peers for notification.
	peers := make([]*Peer, 0, len(r.peers))
	for _, p := range r.peers {
		peers = append(peers, p)
	}
	r.mu.Unlock()

	// Notify all peers that recording has started.
	payload, _ := json.Marshal(signaling.RecordingEventPayload{RoomID: r.ID})
	msg := signaling.SignalingMessage{
		Type:    signaling.TypeRecordingStarted,
		Payload: payload,
	}
	for _, p := range peers {
		if p.SendMessage == nil {
			continue
		}
		if err := p.SendMessage(msg); err != nil {
			slog.Error("StartRecording: failed to send recording_started", "peerID", p.ID, "error", err)
		}
	}

	slog.Info("recording started", "roomID", r.ID, "outputDir", cfg.OutputDir)
	return nil
}

// StopRecording stops the recording session and finalizes all track files.
// Idempotent: returns nil if no recording is in progress.
func (r *Room) StopRecording() error {
	r.mu.Lock()
	if r.recording == nil {
		r.mu.Unlock()
		return nil
	}
	session := r.recording
	r.recording = nil

	// Remove sinks from all routers.
	for _, router := range r.routers {
		router.SetRecordingSink(nil)
	}
	for _, sr := range r.simulcastRouters {
		sr.SetRecordingSink(nil)
	}

	// Collect peers for notification.
	peers := make([]*Peer, 0, len(r.peers))
	for _, p := range r.peers {
		peers = append(peers, p)
	}
	r.mu.Unlock()

	if err := session.Stop(); err != nil {
		slog.Error("StopRecording: session.Stop failed", "roomID", r.ID, "error", err)
		return err
	}

	// Notify all peers that recording has stopped.
	payload, _ := json.Marshal(signaling.RecordingEventPayload{RoomID: r.ID})
	msg := signaling.SignalingMessage{
		Type:    signaling.TypeRecordingStopped,
		Payload: payload,
	}
	for _, p := range peers {
		if p.SendMessage == nil {
			continue
		}
		if err := p.SendMessage(msg); err != nil {
			slog.Error("StopRecording: failed to send recording_stopped", "peerID", p.ID, "error", err)
		}
	}

	slog.Info("recording stopped", "roomID", r.ID)
	return nil
}

// IsRecording reports whether a recording session is currently active.
func (r *Room) IsRecording() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.recording != nil
}
