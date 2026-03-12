//go:build audiomix

package room

import (
	"github.com/HMasataka/Prism/internal/audio"
	"log/slog"
)

// initAudioMixer creates and starts the audio Mixer when AudioMix.Enabled is true.
// Called from NewRoom after the Room is fully initialised.
func (r *Room) initAudioMixer() {
	if !r.cfg.AudioMix.Enabled {
		return
	}
	mixer := audio.NewMixer(r.ctx, &r.cfg.AudioMix)
	r.audioMixer = mixer
	go mixer.Run(r.ctx)
	slog.Info("audio mixer started", "roomID", r.ID)
}
