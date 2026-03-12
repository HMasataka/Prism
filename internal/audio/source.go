//go:build audiomix

package audio

import (
	"context"
	"fmt"
	"sync"
	"time"

	"gopkg.in/hraban/opus.v2"
)

const (
	// opusSampleRate is the required Opus sample rate.
	opusSampleRate = 48000
	// opusChannels is mono.
	opusChannels = 1
	// dtxTimeout is the silence timeout after the last received packet.
	dtxTimeout = 60 * time.Millisecond
)

// AudioSource holds an Opus decoder and a fixed-size PCM ring buffer for a
// single audio stream. WritePacket decodes incoming Opus packets and pushes
// the resulting PCM frames into the ring buffer. ReadFrame pops the oldest
// frame; if the buffer is empty or DTX timeout has elapsed it returns silence.
type AudioSource struct {
	mu           sync.Mutex
	dec          *opus.Decoder
	ring         [][]int16 // ring buffer of PCM frames
	depth        int       // capacity of ring buffer
	head         int       // next read slot
	tail         int       // next write slot
	count        int       // number of filled slots
	frameSamples int       // samples per frame (sampleRate * frameSizeMs / 1000)
	lastRecv     time.Time
	lastTS       uint32
	cancel       context.CancelFunc
}

// NewAudioSource creates an AudioSource with the given ring-buffer depth and
// frame size in milliseconds. cancel is called when Close is invoked to stop
// the associated read goroutine.
func NewAudioSource(bufferDepth, frameSizeMs int, cancel context.CancelFunc) (*AudioSource, error) {
	if bufferDepth <= 0 {
		return nil, fmt.Errorf("NewAudioSource: bufferDepth must be > 0, got %d", bufferDepth)
	}
	if frameSizeMs <= 0 {
		return nil, fmt.Errorf("NewAudioSource: frameSizeMs must be > 0, got %d", frameSizeMs)
	}
	dec, err := opus.NewDecoder(opusSampleRate, opusChannels)
	if err != nil {
		return nil, err
	}
	frameSamples := opusSampleRate * frameSizeMs / 1000
	ring := make([][]int16, bufferDepth)
	for i := range ring {
		ring[i] = make([]int16, frameSamples)
	}
	return &AudioSource{
		dec:          dec,
		ring:         ring,
		depth:        bufferDepth,
		frameSamples: frameSamples,
		lastRecv:     time.Time{},
		cancel:       cancel,
	}, nil
}

// WritePacket decodes an Opus packet and appends the resulting PCM frame to
// the ring buffer. If the buffer is full the oldest frame is overwritten
// (drop-oldest strategy). ts is the RTP timestamp of the packet; a gap larger
// than one frame triggers Opus PLC before storing the new frame.
func (s *AudioSource) WritePacket(data []byte, ts uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()

	// PLC: detect timestamp gap (more than one frame worth of samples).
	if !s.lastRecv.IsZero() {
		gap := int32(ts - s.lastTS) // signed to handle wrap-around
		if gap > int32(s.frameSamples) {
			// Fill one concealment frame.
			pcm := make([]int16, s.frameSamples)
			if err := s.dec.DecodePLC(pcm); err == nil {
				s.push(pcm)
			}
		}
	}

	pcm := make([]int16, s.frameSamples)
	n, err := s.dec.Decode(data, pcm)
	if err != nil {
		return err
	}
	s.push(pcm[:n])

	s.lastRecv = now
	s.lastTS = ts
	return nil
}

// push appends a PCM frame to the ring buffer.
// If the buffer is full the oldest frame is silently overwritten.
func (s *AudioSource) push(pcm []int16) {
	dst := s.ring[s.tail]
	copy(dst, pcm)
	// Zero-pad if decoded frame is shorter.
	for i := len(pcm); i < len(dst); i++ {
		dst[i] = 0
	}
	s.tail = (s.tail + 1) % s.depth
	if s.count < s.depth {
		s.count++
	} else {
		// Overwrite oldest: advance head.
		s.head = (s.head + 1) % s.depth
	}
}

// ReadFrame copies the oldest PCM frame into out and returns it. If the
// buffer is empty or the DTX timeout has elapsed, out is filled with silence.
// out must have length >= frameSamples.
func (s *AudioSource) ReadFrame(out []int16) []int16 {
	s.mu.Lock()
	defer s.mu.Unlock()

	silence := func() []int16 {
		for i := range out {
			out[i] = 0
		}
		return out[:s.frameSamples]
	}

	// DTX: if last packet was more than 60 ms ago, return silence.
	if s.lastRecv.IsZero() || time.Since(s.lastRecv) > dtxTimeout {
		return silence()
	}

	if s.count == 0 {
		return silence()
	}

	src := s.ring[s.head]
	copy(out, src)
	s.head = (s.head + 1) % s.depth
	s.count--
	return out[:s.frameSamples]
}

// Close cancels the associated goroutine context and releases resources.
func (s *AudioSource) Close() {
	if s.cancel != nil {
		s.cancel()
	}
}
