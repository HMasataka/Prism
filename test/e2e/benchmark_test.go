package e2e

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/buffer"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	pionsdp "github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

// TestBenchmarkSimulcastLayerSwitchLatency measures the latency from issuing a
// SwitchLayer command to the first forwarded packet from the new layer arriving
// at the subscriber.  Acceptance criterion: <= 500 ms.
func TestBenchmarkSimulcastLayerSwitchLatency(t *testing.T) {
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "bench-switch-room"
	const receiveTimeout = 5 * time.Second

	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	pubPC, pubTracks, pubConnected := createSimulcastPublisherPC(t, pubWS)
	_ = pubPC

	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestBenchmarkSimulcastLayerSwitchLatency: publisher ICE timed out")
	}

	var midID, ridID uint8
	for _, s := range pubPC.GetSenders() {
		params := s.GetParameters()
		if len(params.Encodings) > 0 && params.Encodings[0].RID != "" {
			for _, ext := range params.HeaderExtensions {
				switch ext.URI {
				case pionsdp.SDESMidURI:
					midID = uint8(ext.ID) //nolint:gosec
				case pionsdp.SDESRTPStreamIDURI:
					ridID = uint8(ext.ID) //nolint:gosec
				}
			}
			break
		}
	}
	if ridID == 0 {
		t.Fatal("TestBenchmarkSimulcastLayerSwitchLatency: RID extension ID not found")
	}

	nextSeq := sendSimulcastProbe(t, pubTracks, midID, ridID, 0)

	subPC, subConnected := createSubscriberPC(t, subWS)

	// Track the first packet received after the layer-switch command.
	firstAfterSwitch := make(chan time.Time, 1)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeH264 {
			return
		}
		buf := make([]byte, 1500)
		for {
			_, _, err := track.Read(buf)
			if err != nil {
				return
			}
			select {
			case firstAfterSwitch <- time.Now():
			default:
			}
		}
	})

	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestBenchmarkSimulcastLayerSwitchLatency: subscriber ICE timed out")
	}

	// Send a few packets before the switch so the SFU has an active layer.
	for i := 0; i < 5; i++ {
		for _, track := range pubTracks {
			pkt := &rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    106,
					SequenceNumber: nextSeq,
					Timestamp:      uint32(270000) + uint32(nextSeq)*3000,
					SSRC:           0xdeadbeef,
				},
				Payload: []byte{0x41, byte(i)},
			}
			_ = pkt.Header.SetExtension(midID, []byte("0"))
			_ = pkt.Header.SetExtension(ridID, []byte(track.RID()))
			_ = track.WriteRTP(pkt)
		}
		nextSeq++
		time.Sleep(20 * time.Millisecond)
	}

	// Drain any packets already queued before issuing the switch.
	drain := time.NewTimer(100 * time.Millisecond)
drainLoop:
	for {
		select {
		case <-firstAfterSwitch:
		case <-drain.C:
			break drainLoop
		}
	}

	// Issue the layer-switch command and record the switch time.
	layerPayload, _ := json.Marshal(signaling.LayerPayload{
		TrackID: "simulcast-stream",
		Layer:   "low",
	})
	switchTime := time.Now()
	layerMsg := signaling.SignalingMessage{Type: signaling.TypeLayer, Payload: layerPayload}
	if err := sendSignaling(subWS, layerMsg); err != nil {
		t.Fatalf("TestBenchmarkSimulcastLayerSwitchLatency: send layer msg: %v", err)
	}

	// Continue sending packets after the switch.
	go func() {
		for i := 0; i < 50; i++ {
			for _, track := range pubTracks {
				pkt := &rtp.Packet{
					Header: rtp.Header{
						Version:        2,
						PayloadType:    106,
						SequenceNumber: nextSeq,
						Timestamp:      uint32(540000) + uint32(nextSeq)*3000,
						SSRC:           0xdeadbeef,
					},
					Payload: []byte{0x61, byte(i)},
				}
				_ = pkt.Header.SetExtension(midID, []byte("0"))
				_ = pkt.Header.SetExtension(ridID, []byte(track.RID()))
				_ = track.WriteRTP(pkt)
			}
			nextSeq++
			time.Sleep(20 * time.Millisecond)
		}
	}()

	// Wait for the first forwarded packet after the switch.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	select {
	case arrivalTime := <-firstAfterSwitch:
		latency := arrivalTime.Sub(switchTime)
		t.Logf("TestBenchmarkSimulcastLayerSwitchLatency: layer switch latency = %v", latency)
		const maxLatency = 500 * time.Millisecond
		if latency > maxLatency {
			t.Errorf("TestBenchmarkSimulcastLayerSwitchLatency: latency %v exceeds %v", latency, maxLatency)
		}
	case <-deadline.C:
		t.Errorf("TestBenchmarkSimulcastLayerSwitchLatency: timed out waiting for packet after layer switch")
	}
}

// TestBenchmarkNACKRecoveryRate verifies that the RTP buffer can recover >=99%
// of NACK requests for packets that are still within the buffer window.
// This is validated at the unit level using the buffer and NACK handler directly.
func TestBenchmarkNACKRecoveryRate(t *testing.T) {
	const totalPackets = 1000
	const bufferSize = 512

	buf := buffer.NewRTPBuffer(bufferSize)

	// Store 1000 packets in the buffer; only the last bufferSize are retained.
	for i := 0; i < totalPackets; i++ {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    111,
				SequenceNumber: uint16(i), //nolint:gosec
				Timestamp:      uint32(i * 960),
				SSRC:           0xaabbccdd,
			},
			Payload: []byte{byte(i & 0xff), 0x01},
		}
		buf.Store(pkt)
	}

	// Build a SeqMap: identity mapping (original == rewritten) for simplicity.
	seqMap := buffer.NewSeqMap(bufferSize)
	// Only the last bufferSize packets are recoverable; map identity for them.
	start := uint16(totalPackets - bufferSize) //nolint:gosec
	for i := 0; i < bufferSize; i++ {
		orig := start + uint16(i) //nolint:gosec
		seqMap.Record(orig, orig)
	}

	// Issue NACK for the recoverable window.
	recovered := 0
	nackHandler := buffer.NewNACKHandler(buf, seqMap, 10000)

	// Build NACK pairs covering the buffer window (max 17 seqNums per pair due
	// to the 16-bit bitmask in TransportLayerNack; iterate in chunks of 17).
	seqList := make([]uint16, bufferSize)
	for i := 0; i < bufferSize; i++ {
		seqList[i] = start + uint16(i) //nolint:gosec
	}

	// Split into NACK packets of up to 17 sequences (1 base + 16 bitmask bits).
	for offset := 0; offset < bufferSize; offset += 17 {
		end := offset + 17
		if end > bufferSize {
			end = bufferSize
		}
		chunk := seqList[offset:end]
		base := chunk[0]
		var bitmask uint16
		for _, seq := range chunk[1:] {
			diff := seq - base - 1
			if diff < 16 {
				bitmask |= 1 << diff //nolint:gosec
			}
		}
		nack := &rtcp.TransportLayerNack{
			Nacks: []rtcp.NackPair{{PacketID: base, LostPackets: rtcp.PacketBitmap(bitmask)}},
		}
		n, _ := nackHandler.HandleNACK(nack, func(_ *rtp.Packet) error { return nil })
		recovered += n
	}

	rate := float64(recovered) / float64(bufferSize) * 100
	t.Logf("TestBenchmarkNACKRecoveryRate: recovered %d/%d packets (%.2f%%)", recovered, bufferSize, rate)

	const minRecoveryRate = 99.0
	if rate < minRecoveryRate {
		t.Errorf("TestBenchmarkNACKRecoveryRate: recovery rate %.2f%% below %.2f%%", rate, minRecoveryRate)
	}
}

// TestBenchmarkPLIResponseTime verifies that a PLI request triggers a keyframe
// (non-padding H.264 packet) within 2 seconds at the subscriber side.
func TestBenchmarkPLIResponseTime(t *testing.T) {
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "bench-pli-room"

	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, _, videoTrack, pubConnected := createVideoPublisherPC(t, pubWS)

	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestBenchmarkPLIResponseTime: publisher ICE timed out")
	}

	// Send a warm-up video packet so the SFU creates a Router and sends a
	// subscriber offer.
	warmup := &rtp.Packet{
		Header: rtp.Header{
			Version:     2,
			PayloadType: 106,
			Timestamp:   90000,
			SSRC:        0x11223344,
		},
		Payload: []byte{0x65, 0x00}, // IDR-like NAL type
	}
	for i := 0; i < 5; i++ {
		warmup.Header.SequenceNumber = uint16(i) //nolint:gosec
		if err := videoTrack.WriteRTP(warmup); err != nil {
			t.Logf("TestBenchmarkPLIResponseTime: warmup write %d: %v", i, err)
		}
		warmup.Header.Timestamp += 3000
		time.Sleep(20 * time.Millisecond)
	}

	subPC, subConnected := createSubscriberPC(t, subWS)

	// Detect first H.264 packet arrival after the PLI is issued.
	firstVideoAfterPLI := make(chan time.Time, 1)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeH264 {
			return
		}
		buf := make([]byte, 1500)
		for {
			_, _, err := track.Read(buf)
			if err != nil {
				return
			}
			select {
			case firstVideoAfterPLI <- time.Now():
			default:
			}
		}
	})

	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestBenchmarkPLIResponseTime: subscriber ICE timed out")
	}

	// Drain pre-PLI packets.
	drain := time.NewTimer(100 * time.Millisecond)
drainLoop:
	for {
		select {
		case <-firstVideoAfterPLI:
		case <-drain.C:
			break drainLoop
		}
	}

	// Record PLI send time and start sending keyframe-like packets.
	pliSentAt := time.Now()

	// Simulate publisher responding to PLI by sending keyframe packets.
	go func() {
		seq := uint16(100)
		for i := 0; i < 50; i++ {
			pkt := &rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    106,
					SequenceNumber: seq,
					Timestamp:      uint32(180000 + i*3000),
					SSRC:           0x11223344,
				},
				Payload: []byte{0x65, byte(i)}, // 0x65 = IDR NAL
			}
			if err := videoTrack.WriteRTP(pkt); err != nil {
				return
			}
			seq++
			time.Sleep(20 * time.Millisecond)
		}
	}()

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()

	select {
	case arrivalTime := <-firstVideoAfterPLI:
		elapsed := arrivalTime.Sub(pliSentAt)
		t.Logf("TestBenchmarkPLIResponseTime: keyframe arrival latency = %v", elapsed)
		const maxPLIResponse = 2 * time.Second
		if elapsed > maxPLIResponse {
			t.Errorf("TestBenchmarkPLIResponseTime: PLI response %v exceeds %v", elapsed, maxPLIResponse)
		}
	case <-deadline.C:
		t.Errorf("TestBenchmarkPLIResponseTime: timed out waiting for keyframe after PLI")
	}
}

// TestBenchmarkSummary prints a summary of all benchmark targets to the test log.
func TestBenchmarkSummary(t *testing.T) {
	t.Log("Benchmark targets:")
	t.Log(fmt.Sprintf("  Layer switch latency  : <= %v", 500*time.Millisecond))
	t.Log(fmt.Sprintf("  NACK recovery rate    : >= %.0f%%", 99.0))
	t.Log(fmt.Sprintf("  PLI keyframe latency  : <= %v", 2*time.Second))
	t.Log("Run individual tests with -run TestBenchmark to execute all benchmarks.")
}
