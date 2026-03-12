//go:build recording

package recording

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// buildVP9RTPPacket creates a minimal VP9 RTP packet with the given payload.
// The first byte represents a VP9 RTP header: B=1 (0x08), not P (no inter-predict).
func buildVP9RTPPacket(seq uint16, ts uint32, keyframe bool, payload []byte) *rtp.Packet {
	// VP9 payload descriptor: I=1(0x80), B=1(0x08), if keyframe P=0
	var descriptor byte = 0x80 | 0x08 | 0x04 // I=1, B=1, E=1
	if !keyframe {
		descriptor |= 0x40 // P=1
	}
	header := []byte{descriptor, byte(seq >> 8), byte(seq)}
	full := append(header, payload...)

	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			SequenceNumber: seq,
			Timestamp:      ts,
			Marker:         true,
		},
		Payload: full,
	}
}

// buildH264RTPPacket creates a minimal H264 RTP single-NALU packet.
// naluType 5 = IDR (keyframe), 1 = non-IDR.
func buildH264RTPPacket(seq uint16, ts uint32, naluType byte, payload []byte) *rtp.Packet {
	nalu := append([]byte{naluType}, payload...)
	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			SequenceNumber: seq,
			Timestamp:      ts,
			Marker:         true,
		},
		Payload: nalu,
	}
}

// buildOpusRTPPacket creates a minimal Opus RTP packet.
func buildOpusRTPPacket(seq uint16, ts uint32, payload []byte) *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			SequenceNumber: seq,
			Timestamp:      ts,
			Marker:         true,
		},
		Payload: payload,
	}
}

func TestTrackRecorder_VP9(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	tr, err := newTrackRecorder(ctx, "track1", "video/vp9", dir, "room1", 0)
	if err != nil {
		t.Fatalf("newTrackRecorder: %v", err)
	}
	go tr.run()

	// Send a keyframe packet.
	pkt := buildVP9RTPPacket(1, 90000, true, []byte{0xDE, 0xAD, 0xBE, 0xEF})
	tr.ch <- pkt

	// Give goroutine time to process.
	time.Sleep(50 * time.Millisecond)

	if err := tr.close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "room1"))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("expected at least one output file, got none")
	}
	fi, err := entries[0].Info()
	if err != nil {
		t.Fatalf("file info: %v", err)
	}
	if fi.Size() == 0 {
		t.Error("expected non-empty output file")
	}
}

func TestTrackRecorder_H264(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	tr, err := newTrackRecorder(ctx, "track2", "video/h264", dir, "room1", 0)
	if err != nil {
		t.Fatalf("newTrackRecorder: %v", err)
	}
	go tr.run()

	// IDR (keyframe) NALU type 5.
	pkt := buildH264RTPPacket(1, 90000, 5, []byte{0x01, 0x02, 0x03})
	tr.ch <- pkt

	time.Sleep(50 * time.Millisecond)

	if err := tr.close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "room1"))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("expected at least one output file, got none")
	}
}

func TestRecordingSession_StopFinalizesAllTracks(t *testing.T) {
	dir := t.TempDir()

	sess := NewSession("roomA", dir, 0, 0)

	sink1, err := sess.AddTrack("trackV", "video/vp9")
	if err != nil {
		t.Fatalf("AddTrack VP9: %v", err)
	}
	sink2, err := sess.AddTrack("trackA", "audio/opus")
	if err != nil {
		t.Fatalf("AddTrack Opus: %v", err)
	}

	if !sess.IsRecording() {
		t.Fatal("expected IsRecording=true")
	}

	// Write one packet to each sink.
	pktV := buildVP9RTPPacket(1, 90000, true, []byte{0xAA, 0xBB})
	sink1.WriteRTP(pktV, "video/vp9")

	pktA := buildOpusRTPPacket(1, 0, []byte{0xCC, 0xDD})
	sink2.WriteRTP(pktA, "audio/opus")

	time.Sleep(50 * time.Millisecond)

	if err := sess.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if sess.IsRecording() {
		t.Fatal("expected IsRecording=false after Stop")
	}

	// Files should exist in outputDir/roomA/.
	entries, err := os.ReadDir(filepath.Join(dir, "roomA"))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) < 2 {
		t.Errorf("expected 2 output files, got %d", len(entries))
	}
}

func TestRecordingSession_DropPacketWhenChannelFull(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tr, err := newTrackRecorder(ctx, "trackX", "video/vp9", dir, "roomB", 0)
	if err != nil {
		t.Fatalf("newTrackRecorder: %v", err)
	}
	// Do NOT start tr.run() so the channel fills up.

	sink := &sinkImpl{recorder: tr}

	// Fill the channel and then send one more — should not block.
	done := make(chan struct{})
	go func() {
		for i := 0; i < packetChannelSize+10; i++ {
			pkt := buildVP9RTPPacket(uint16(i), uint32(i)*90, true, []byte{0x01}) //nolint:gosec
			sink.WriteRTP(pkt, "video/vp9")
		}
		close(done)
	}()

	select {
	case <-done:
		// Good — WriteRTP never blocked.
	case <-time.After(2 * time.Second):
		t.Fatal("WriteRTP blocked when channel was full")
	}
}
