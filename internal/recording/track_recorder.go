//go:build recording && !audiomix

package recording

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/at-wat/ebml-go/webm"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

// sanitizePathComponent replaces path-traversal characters with underscores.
func sanitizePathComponent(s string) string {
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	s = strings.ReplaceAll(s, "..", "_")
	return s
}

const (
	packetChannelSize = 256

	// Matroska/WebM track types.
	trackTypeVideo = 1
	trackTypeAudio = 2
)

// trackRecorder records a single RTP track to a WebM or MKV file.
type trackRecorder struct {
	trackID       string
	codecMimeType string
	ch            chan *rtp.Packet
	closeOnce     sync.Once
	done          chan struct{}
	ctx           context.Context
	writer        webm.BlockWriteCloser
	baseTS        uint32
	baseTSSet     bool
	maxFileSize   int64
	bytesWritten  int64
	depacketizer  depacketizerIface
	// accumulated frame state for codecs that span multiple RTP packets.
	frameAccum []byte
	frameIsKey bool
	framePktTS uint32
}

func newTrackRecorder(
	ctx context.Context,
	trackID string,
	codecMimeType string,
	outputDir string,
	roomID string,
	maxFileSize int64,
) (*trackRecorder, error) {
	safeRoomID := sanitizePathComponent(roomID)
	safeTrackID := sanitizePathComponent(trackID)

	dir := filepath.Join(outputDir, safeRoomID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("recording: mkdir %s: %w", dir, err)
	}

	// Verify the resolved dir is under outputDir to prevent path traversal.
	absOutputDir, err := filepath.Abs(outputDir)
	if err != nil {
		return nil, fmt.Errorf("recording: resolve outputDir: %w", err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("recording: resolve dir: %w", err)
	}
	if !strings.HasPrefix(absDir, absOutputDir+string(filepath.Separator)) && absDir != absOutputDir {
		return nil, fmt.Errorf("recording: path traversal detected for roomID %q", roomID)
	}

	ext, codecID, trackType := codecAttrs(codecMimeType)
	filename := filepath.Join(dir, fmt.Sprintf("%s_%d%s", safeTrackID, time.Now().Unix(), ext))

	f, err := os.OpenFile(filename, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("recording: create file %s: %w", filename, err)
	}

	trackEntry := buildTrackEntry(codecID, trackType)
	writers, err := webm.NewSimpleBlockWriter(f, []webm.TrackEntry{trackEntry})
	if err != nil {
		f.Close() //nolint:errcheck
		return nil, fmt.Errorf("recording: create webm writer: %w", err)
	}

	tr := &trackRecorder{
		trackID:       trackID,
		codecMimeType: codecMimeType,
		ch:            make(chan *rtp.Packet, packetChannelSize),
		done:          make(chan struct{}),
		ctx:           ctx,
		writer:        writers[0],
		maxFileSize:   maxFileSize,
	}

	tr.depacketizer = newDepacketizer(codecMimeType)

	return tr, nil
}

func codecAttrs(mimeType string) (ext, codecID string, trackType uint64) {
	upper := strings.ToUpper(mimeType)
	switch {
	case strings.Contains(upper, "VP9"):
		return ".webm", "V_VP9", trackTypeVideo
	case strings.Contains(upper, "H264"):
		return ".mkv", "V_MPEG4/ISO/AVC", trackTypeVideo
	case strings.Contains(upper, "OPUS"):
		return ".webm", "A_OPUS", trackTypeAudio
	default:
		return ".webm", "V_VP9", trackTypeVideo
	}
}

func buildTrackEntry(codecID string, trackType uint64) webm.TrackEntry {
	entry := webm.TrackEntry{
		TrackNumber: 1,
		TrackUID:    1,
		CodecID:     codecID,
		TrackType:   trackType,
	}
	if trackType == trackTypeVideo {
		entry.Video = &webm.Video{
			PixelWidth:  0,
			PixelHeight: 0,
		}
	} else {
		entry.Audio = &webm.Audio{
			SamplingFrequency: 48000,
			Channels:          2,
		}
	}
	return entry
}

// depacketizerIface abstracts codec-specific depacketizers.
type depacketizerIface interface {
	Unmarshal([]byte) ([]byte, error)
	IsPartitionTail(bool, []byte) bool
}

func newDepacketizer(mimeType string) depacketizerIface {
	upper := strings.ToUpper(mimeType)
	switch {
	case strings.Contains(upper, "VP9"):
		return &codecs.VP9Packet{}
	case strings.Contains(upper, "H264"):
		return &codecs.H264Packet{}
	case strings.Contains(upper, "OPUS"):
		return &opusDepacketizer{}
	default:
		return &codecs.VP9Packet{}
	}
}

// opusDepacketizer is a trivial depacketizer for Opus — the RTP payload is the frame.
type opusDepacketizer struct{}

func (o *opusDepacketizer) Unmarshal(payload []byte) ([]byte, error) {
	return payload, nil
}

func (o *opusDepacketizer) IsPartitionTail(_ bool, _ []byte) bool {
	return true
}

// run processes incoming RTP packets until the context is cancelled or the channel is closed.
func (tr *trackRecorder) run() {
	defer close(tr.done)
	for {
		select {
		case pkt, ok := <-tr.ch:
			if !ok {
				return
			}
			tr.handlePacket(pkt)
		case <-tr.ctx.Done():
			// drain remaining packets.
			for {
				select {
				case pkt, ok := <-tr.ch:
					if !ok {
						return
					}
					tr.handlePacket(pkt)
				default:
					return
				}
			}
		}
	}
}

func (tr *trackRecorder) handlePacket(pkt *rtp.Packet) {
	if !tr.baseTSSet {
		tr.baseTS = pkt.Timestamp
		tr.baseTSSet = true
	}

	frameData, err := tr.depacketizer.Unmarshal(pkt.Payload)
	if err != nil {
		// Depacketize failed; skip until next keyframe.
		tr.frameAccum = nil
		tr.frameIsKey = false
		slog.Debug("recording: depacketize error, skipping", "trackID", tr.trackID, "error", err)
		return
	}

	isEnd := tr.depacketizer.IsPartitionTail(pkt.Marker, pkt.Payload)

	// For Opus each packet is a complete frame.
	upper := strings.ToUpper(tr.codecMimeType)
	if strings.Contains(upper, "OPUS") {
		ts := tr.rtpTimestampToMs(pkt.Timestamp, true)
		tr.writeFrame(frameData, true, ts)
		return
	}

	// For video codecs, accumulate fragments.
	if tr.frameAccum == nil {
		// Start of a new frame.
		tr.frameAccum = make([]byte, 0, len(frameData))
		tr.framePktTS = pkt.Timestamp
		// Keyframe detection: VP9 B=1 & P=0, H264 SPS/IDR.
		tr.frameIsKey = isKeyFrame(tr.codecMimeType, pkt.Payload, frameData)
	}
	tr.frameAccum = append(tr.frameAccum, frameData...)

	if isEnd && len(tr.frameAccum) > 0 {
		ts := tr.rtpTimestampToMs(tr.framePktTS, false)
		tr.writeFrame(tr.frameAccum, tr.frameIsKey, ts)
		tr.frameAccum = nil
		tr.frameIsKey = false
	}
}

func isKeyFrame(mimeType string, payload []byte, _ []byte) bool {
	upper := strings.ToUpper(mimeType)
	if strings.Contains(upper, "VP9") {
		if len(payload) < 1 {
			return false
		}
		// B=1 and P=0 indicates start-of-frame and not inter-predicted.
		b := (payload[0] & 0x08) != 0
		p := (payload[0] & 0x40) != 0
		return b && !p
	}
	if strings.Contains(upper, "H264") {
		if len(payload) < 1 {
			return false
		}
		naluType := payload[0] & 0x1F
		// IDR slice (5) or SPS (7) indicates keyframe.
		return naluType == 5 || naluType == 7
	}
	return true
}

func (tr *trackRecorder) rtpTimestampToMs(ts uint32, isAudio bool) int64 {
	delta := uint32(ts - tr.baseTS)
	if isAudio {
		// Opus: 48000 Hz
		return int64(delta) * 1000 / 48000
	}
	// Video: 90000 Hz -> ms = delta / 90
	return int64(delta) / 90
}

func (tr *trackRecorder) stopCh() {
	tr.closeOnce.Do(func() { close(tr.ch) })
}

func (tr *trackRecorder) writeFrame(data []byte, keyframe bool, timestampMs int64) {
	if tr.maxFileSize > 0 && tr.bytesWritten+int64(len(data)) > tr.maxFileSize {
		slog.Warn("recording: max file size reached, stopping track", "trackID", tr.trackID)
		tr.stopCh()
		return
	}

	n, err := tr.writer.Write(keyframe, timestampMs, data)
	if err != nil {
		slog.Error("recording: write error, stopping track", "trackID", tr.trackID, "error", err)
		tr.stopCh()
		return
	}
	tr.bytesWritten += int64(n)
}

// close signals run() to stop and waits for it to finish, then finalizes the output file.
func (tr *trackRecorder) close() error {
	tr.stopCh()
	<-tr.done
	if err := tr.writer.Close(); err != nil {
		return fmt.Errorf("recording: close writer for track %s: %w", tr.trackID, err)
	}
	return nil
}
