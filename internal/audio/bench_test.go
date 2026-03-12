//go:build audiomix

package audio

import (
	"context"
	"testing"

	"github.com/HMasataka/Prism/pkg/config"
	"gopkg.in/hraban/opus.v2"
)

// BenchmarkMixFrames measures the time to mix 10 PCM sources into one frame.
func BenchmarkMixFrames(b *testing.B) {
	frames := make(map[string][]int16, 10)
	ids := []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9"}
	for i, id := range ids {
		frames[id] = makeConstFrame(int16(i * 100))
	}
	buf := make([]int16, frameSamples)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = mixFrames(frames, "nobody", buf)
	}
}

// BenchmarkOpusEncode measures the time to encode a single 960-sample mono frame.
func BenchmarkOpusEncode(b *testing.B) {
	enc, err := opus.NewEncoder(opusSampleRate, opusChannels, opus.AppVoIP)
	if err != nil {
		b.Fatal(err)
	}
	pcm := make([]int16, frameSamples)
	out := make([]byte, 4000)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := enc.Encode(pcm, out)
		if err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkMixerTick measures the full tick() path with 10 sources and 10
// subscribers. AudioSources are registered directly (no webrtc.TrackRemote
// needed) and subscriber tracks are stubbed out via a nopTrack.
func BenchmarkMixerTick(b *testing.B) {
	cfg := &config.AudioMixConfig{
		BufferDepth: 5,
		FrameSizeMs: 20,
		MaxSources:  0,
	}
	ctx := context.Background()
	m := NewMixer(ctx, cfg)

	srcIDs := []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9"}
	// Register 10 sources directly.
	for i := 0; i < 10; i++ {
		id := srcIDs[i]
		_, cancel := context.WithCancel(ctx)
		src, err := NewAudioSource(cfg.BufferDepth, cfg.FrameSizeMs, cancel)
		if err != nil {
			b.Fatal(err)
		}
		m.mu.Lock()
		m.sources[id] = src
		m.mu.Unlock()
	}

	// Register 10 subscribers with real encoders but no PC (track writes are no-ops on closed track).
	subIDs := []string{"sub0", "sub1", "sub2", "sub3", "sub4", "sub5", "sub6", "sub7", "sub8", "sub9"}
	for _, sid := range subIDs {
		enc, err := opus.NewEncoder(opusSampleRate, opusChannels, opus.AppVoIP)
		if err != nil {
			b.Fatal(err)
		}
		track, err := newNopTrack()
		if err != nil {
			b.Fatal(err)
		}
		m.mu.Lock()
		m.subscribers[sid] = &subscriberTrack{
			track:   track,
			encoder: enc,
		}
		m.mu.Unlock()
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m.tick()
	}
}

// BenchmarkOpusDecode measures the time to decode a single Opus packet into
// 960 PCM samples.
func BenchmarkOpusDecode(b *testing.B) {
	// Encode a silent frame once to obtain a real Opus packet.
	enc, err := opus.NewEncoder(opusSampleRate, opusChannels, opus.AppVoIP)
	if err != nil {
		b.Fatal(err)
	}
	silentPCM := make([]int16, frameSamples)
	encodedBuf := make([]byte, 4000)
	n, err := enc.Encode(silentPCM, encodedBuf)
	if err != nil {
		b.Fatal(err)
	}
	packet := encodedBuf[:n]

	dec, err := opus.NewDecoder(opusSampleRate, opusChannels)
	if err != nil {
		b.Fatal(err)
	}
	out := make([]int16, frameSamples)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := dec.Decode(packet, out)
		if err != nil {
			b.Fatal(err)
		}
	}
}
