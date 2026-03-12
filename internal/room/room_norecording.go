//go:build !recording || audiomix

package room

import (
	"errors"

	"github.com/HMasataka/Prism/pkg/config"
)

// StartRecording returns an error when the recording build tag is absent.
func (r *Room) StartRecording(_ config.RecordingConfig) error {
	return errors.New("recording not supported: build without recording tag")
}

// StopRecording is a no-op when the recording build tag is absent.
func (r *Room) StopRecording() error { return nil }

// IsRecording always returns false when the recording build tag is absent.
func (r *Room) IsRecording() bool { return false }
