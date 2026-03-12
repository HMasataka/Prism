//go:build audiomix

package audio

import (
	"context"
	"log/slog"
	"math"
	"math/rand"
	"sync"
	"time"

	"github.com/HMasataka/Prism/pkg/config"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
	"gopkg.in/hraban/opus.v2"
)

const (
	// frameSamples is the number of PCM samples per 20ms frame at 48kHz mono.
	frameSamples = 960
	// tickInterval is the Mixer tick interval (20ms).
	tickInterval = 20 * time.Millisecond
	// opusPayloadType is the dynamic payload type used for Opus tracks.
	opusPayloadType = 111
)

// subscriberTrack holds the outbound track and per-subscriber Opus encoder.
type subscriberTrack struct {
	track     *webrtc.TrackLocalStaticRTP
	encoder   *opus.Encoder
	timestamp uint32
	seqNum    uint16
	ssrc      uint32
}

// Mixer reads PCM frames from all AudioSources, mixes them with
// self-exclusion per subscriber, encodes each mix with a dedicated Opus
// encoder, and writes the resulting RTP packets to each subscriber's track.
type Mixer struct {
	mu          sync.RWMutex
	sources     map[string]*AudioSource
	subscribers map[string]*subscriberTrack
	cfg         *config.AudioMixConfig
	ctx         context.Context
}

// NewMixer creates a Mixer with the given configuration.
// ctx is stored for lifecycle management; Run must be called separately to
// start the tick loop.
func NewMixer(ctx context.Context, cfg *config.AudioMixConfig) *Mixer {
	return &Mixer{
		sources:     make(map[string]*AudioSource),
		subscribers: make(map[string]*subscriberTrack),
		cfg:         cfg,
		ctx:         ctx,
	}
}

// Run starts the 20ms tick loop. It blocks until ctx is cancelled.
func (m *Mixer) Run(ctx context.Context) {
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.tick()
		}
	}
}

// tick reads one frame from every source, builds a per-subscriber mix, encodes
// it, and writes the RTP packet to the subscriber's track.
// The read lock is held only while taking a snapshot of sources and subscribers;
// PCM collection, encoding, and RTP writes happen outside the lock.
func (m *Mixer) tick() {
	// Take snapshots under read lock.
	m.mu.RLock()
	if len(m.sources) == 0 || len(m.subscribers) == 0 {
		m.mu.RUnlock()
		return
	}
	srcSnapshot := make(map[string]*AudioSource, len(m.sources))
	for id, src := range m.sources {
		srcSnapshot[id] = src
	}
	subSnapshot := make(map[string]*subscriberTrack, len(m.subscribers))
	for id, sub := range m.subscribers {
		subSnapshot[id] = sub
	}
	m.mu.RUnlock()

	// Collect one PCM frame per source (outside lock).
	frames := make(map[string][]int16, len(srcSnapshot))
	for id, src := range srcSnapshot {
		out := make([]int16, frameSamples)
		frames[id] = src.ReadFrame(out)
	}

	buf := make([]int16, frameSamples)
	encoded := make([]byte, 4000)

	for subID, sub := range subSnapshot {
		// Mix all sources except this subscriber.
		mixed := mixFrames(frames, subID, buf)

		n, err := sub.encoder.Encode(mixed, encoded)
		if err != nil {
			continue
		}

		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    opusPayloadType,
				Timestamp:      sub.timestamp,
				SSRC:           sub.ssrc,
				SequenceNumber: sub.seqNum,
			},
			Payload: encoded[:n],
		}
		sub.timestamp += frameSamples
		sub.seqNum++

		raw, err := pkt.Marshal()
		if err != nil {
			continue
		}
		_, _ = sub.track.Write(raw)
	}
}

// mixFrames sums all frames except the one keyed by excludeID.
// The result is int16-clipped. buf is used as scratch space and returned.
func mixFrames(frames map[string][]int16, excludeID string, buf []int16) []int16 {
	for i := range buf {
		buf[i] = 0
	}
	for id, frame := range frames {
		if id == excludeID {
			continue
		}
		for i, s := range frame {
			v := int32(buf[i]) + int32(s)
			if v > math.MaxInt16 {
				v = math.MaxInt16
			} else if v < math.MinInt16 {
				v = math.MinInt16
			}
			buf[i] = int16(v)
		}
	}
	return buf
}

// AddSource creates an AudioSource for peerID and starts a goroutine that
// reads RTP packets from remote and feeds them to WritePacket.
func (m *Mixer) AddSource(peerID string, remote *webrtc.TrackRemote) {
	m.mu.Lock()
	if m.cfg.MaxSources > 0 && len(m.sources) >= m.cfg.MaxSources {
		m.mu.Unlock()
		slog.Warn("AddSource: max sources reached, dropping peer", "peerID", peerID, "maxSources", m.cfg.MaxSources)
		return
	}
	m.mu.Unlock()

	ctx, cancel := context.WithCancel(m.ctx)
	src, err := NewAudioSource(m.cfg.BufferDepth, m.cfg.FrameSizeMs, cancel)
	if err != nil {
		cancel()
		slog.Error("AddSource: NewAudioSource failed", "peerID", peerID, "error", err)
		return
	}

	m.mu.Lock()
	m.sources[peerID] = src
	m.mu.Unlock()

	go func() {
		buf := make([]byte, 1500)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			n, _, err := remote.Read(buf)
			if err != nil {
				return
			}
			// Parse as RTP to extract payload and timestamp.
			var pkt rtp.Packet
			if err := pkt.Unmarshal(buf[:n]); err != nil {
				continue
			}
			_ = src.WritePacket(pkt.Payload, pkt.Timestamp)
		}
	}()
}

// RemoveSource closes the AudioSource for peerID and removes it from the map.
func (m *Mixer) RemoveSource(peerID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if src, ok := m.sources[peerID]; ok {
		src.Close()
		delete(m.sources, peerID)
	}
}

// AddSubscriber creates an outbound Opus track, adds it to pc, and registers
// it as a subscriber. The caller is responsible for triggering SDP
// renegotiation after this call.
func (m *Mixer) AddSubscriber(peerID string, pc *webrtc.PeerConnection) (*webrtc.TrackLocalStaticRTP, error) {
	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus},
		"audio-mix",
		"prism-mixer",
	)
	if err != nil {
		return nil, err
	}

	if _, err := pc.AddTrack(track); err != nil {
		return nil, err
	}

	enc, err := opus.NewEncoder(opusSampleRate, opusChannels, opus.AppVoIP)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	m.subscribers[peerID] = &subscriberTrack{
		track:   track,
		encoder: enc,
		ssrc:    rand.Uint32(),
	}
	m.mu.Unlock()

	return track, nil
}

// RemoveSubscriber removes the subscriber identified by peerID from the map.
func (m *Mixer) RemoveSubscriber(peerID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.subscribers, peerID)
}

// Close cleans up all sources and subscribers.
func (m *Mixer) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, src := range m.sources {
		src.Close()
		delete(m.sources, id)
	}
	m.subscribers = make(map[string]*subscriberTrack)
}
