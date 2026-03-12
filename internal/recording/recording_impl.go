//go:build recording && !audiomix

package recording

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// sessionImpl implements RecordingSession.
type sessionImpl struct {
	mu          sync.Mutex
	roomID      string
	outputDir   string
	maxDuration time.Duration
	maxFileSize int64
	tracks      map[string]*trackRecorder
	ctx         context.Context
	cancel      context.CancelFunc
	startedAt   time.Time
	recording   bool
}

// NewSession creates a new RecordingSession for the given room.
func NewSession(roomID string, outputDir string, maxDuration time.Duration, maxFileSize int64) RecordingSession {
	ctx, cancel := context.WithCancel(context.Background())
	s := &sessionImpl{
		roomID:      roomID,
		outputDir:   outputDir,
		maxDuration: maxDuration,
		maxFileSize: maxFileSize,
		tracks:      make(map[string]*trackRecorder),
		ctx:         ctx,
		cancel:      cancel,
		startedAt:   time.Now(),
		recording:   true,
	}
	if maxDuration > 0 {
		go s.watchDuration()
	}
	return s
}

func (s *sessionImpl) watchDuration() {
	select {
	case <-time.After(s.maxDuration):
		slog.Info("recording: max duration reached, stopping session", "roomID", s.roomID)
		s.Stop() //nolint:errcheck
	case <-s.ctx.Done():
	}
}

// AddTrack creates a RecordingSink for the given track.
func (s *sessionImpl) AddTrack(trackID string, codecMimeType string) (RecordingSink, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.recording {
		return nil, errors.New("session is not recording")
	}

	tr, err := newTrackRecorder(s.ctx, trackID, codecMimeType, s.outputDir, s.roomID, s.maxFileSize)
	if err != nil {
		return nil, fmt.Errorf("recording: failed to create track recorder for %s: %w", trackID, err)
	}
	s.tracks[trackID] = tr
	go tr.run()

	sink := &sinkImpl{recorder: tr}
	return sink, nil
}

// RemoveTrack stops recording the specified track and finalizes its file.
func (s *sessionImpl) RemoveTrack(trackID string) {
	s.mu.Lock()
	tr, ok := s.tracks[trackID]
	if ok {
		delete(s.tracks, trackID)
	}
	s.mu.Unlock()

	if ok {
		if err := tr.close(); err != nil {
			slog.Error("recording: failed to close track recorder", "trackID", trackID, "error", err)
		}
	}
}

// Stop stops the session and finalizes all track files.
func (s *sessionImpl) Stop() error {
	s.mu.Lock()
	if !s.recording {
		s.mu.Unlock()
		return nil
	}
	s.recording = false
	tracks := make(map[string]*trackRecorder, len(s.tracks))
	for k, v := range s.tracks {
		tracks[k] = v
	}
	s.tracks = make(map[string]*trackRecorder)
	s.mu.Unlock()

	s.cancel()

	var firstErr error
	for trackID, tr := range tracks {
		if err := tr.close(); err != nil {
			slog.Error("recording: failed to close track recorder on stop", "trackID", trackID, "error", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// IsRecording reports whether the session is currently active.
func (s *sessionImpl) IsRecording() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recording
}
