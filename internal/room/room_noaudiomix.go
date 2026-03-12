//go:build !audiomix

package room

// initAudioMixer is a no-op when the audiomix build tag is absent.
// audioMixer remains nil and the existing per-track Router path is used.
func (r *Room) initAudioMixer() {}
