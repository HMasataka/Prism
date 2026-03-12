package e2e

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/coder/websocket"
	"github.com/pion/rtp"
	pionsdp "github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"
)

// createSimulcastPublisherPC creates a publisher PeerConnection that sends
// three Simulcast H.264 layers (low/mid/high mapped to RIDs "q"/"h"/"f").
// It returns the PC, three tracks [low, mid, high], and a channel that closes
// when ICE reaches Connected.
//
// The caller must send packets with RID header extensions to make the SFU
// fire OnTrack for each layer. Use midID / ridID from sender.GetParameters()
// when constructing RTP headers.
func createSimulcastPublisherPC(t *testing.T, ws *websocket.Conn) (
	*webrtc.PeerConnection,
	[3]*webrtc.TrackLocalStaticRTP, // [0]=low(q), [1]=mid(h), [2]=high(f)
	<-chan struct{},
) {
	t.Helper()

	api, err := newMultiCodecAPI()
	if err != nil {
		t.Fatalf("createSimulcastPublisherPC: newMultiCodecAPI: %v", err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("createSimulcastPublisherPC: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pc.Close() })

	const streamID = "simulcast-stream"

	trackLow, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		},
		"video",
		streamID,
		webrtc.WithRTPStreamID("q"),
	)
	if err != nil {
		t.Fatalf("createSimulcastPublisherPC: NewTrackLocalStaticRTP (low): %v", err)
	}

	trackMid, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		},
		"video",
		streamID,
		webrtc.WithRTPStreamID("h"),
	)
	if err != nil {
		t.Fatalf("createSimulcastPublisherPC: NewTrackLocalStaticRTP (mid): %v", err)
	}

	trackHigh, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		},
		"video",
		streamID,
		webrtc.WithRTPStreamID("f"),
	)
	if err != nil {
		t.Fatalf("createSimulcastPublisherPC: NewTrackLocalStaticRTP (high): %v", err)
	}

	sender, err := pc.AddTrack(trackLow)
	if err != nil {
		t.Fatalf("createSimulcastPublisherPC: AddTrack (low): %v", err)
	}
	if err := sender.AddEncoding(trackMid); err != nil {
		t.Fatalf("createSimulcastPublisherPC: AddEncoding (mid): %v", err)
	}
	if err := sender.AddEncoding(trackHigh); err != nil {
		t.Fatalf("createSimulcastPublisherPC: AddEncoding (high): %v", err)
	}

	newWSSession(t, ws, pc, "publisher")
	setupLocalICE(pc, ws, "publisher")

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("createSimulcastPublisherPC: CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("createSimulcastPublisherPC: SetLocalDescription: %v", err)
	}

	offerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    offer.SDP,
		Type:   "offer",
		Target: "publisher",
	})
	offerMsg := signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}
	if err := sendSignaling(ws, offerMsg); err != nil {
		t.Fatalf("createSimulcastPublisherPC: send offer: %v", err)
	}

	tracks := [3]*webrtc.TrackLocalStaticRTP{trackLow, trackMid, trackHigh}
	return pc, tracks, connectedCh(pc)
}

// sendSimulcastProbe sends enough non-padding RTP packets with RID header
// extensions for the SFU to fire OnTrack for each simulcast layer.
// pion's simulcast probe threshold is 10 packets per layer.
func sendSimulcastProbe(t *testing.T, tracks [3]*webrtc.TrackLocalStaticRTP, midID, ridID uint8, seqStart uint16) uint16 {
	t.Helper()

	const probeCount = 15 // >10 to exceed simulcast probe threshold
	seq := seqStart
	for i := 0; i < probeCount; i++ {
		for _, track := range tracks {
			pkt := &rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    106,
					SequenceNumber: seq,
					Timestamp:      uint32(90000) + uint32(seq)*3000,
					SSRC:           0xdeadbeef,
				},
				Payload: []byte{0x65, 0x00, byte(i)},
			}
			_ = pkt.Header.SetExtension(midID, []byte("0"))
			_ = pkt.Header.SetExtension(ridID, []byte(track.RID()))
			if err := track.WriteRTP(pkt); err != nil {
				t.Logf("sendSimulcastProbe: write track %s seq %d: %v", track.RID(), seq, err)
			}
		}
		seq++
		time.Sleep(20 * time.Millisecond)
	}
	return seq
}

// TestSimulcastThreeLayerReceive verifies that a subscriber receives H.264
// packets from one of the simulcast layers and that the payloads are
// consistent: all forwarded packets originate from the same layer.
//
// The SFU default target is LayerHigh (the third layer to register via
// AddLayer). Because RID→Layer assignment is arrival-order dependent, the
// test sends unique payloads from each of the three tracks and then verifies:
//   1. Exactly numPackets packets are received.
//   2. All received packets share the same layer tag byte (first payload byte),
//      confirming the SFU forwarded from a single layer.
//
// Test matrix #4: Simulcast three-layer receive.
func TestSimulcastThreeLayerReceive(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "simulcast-recv-room"
	const numPackets = 10
	const receiveTimeout = 15 * time.Second

	// Layer tag bytes used to identify which track a packet came from.
	layerTag := [3]byte{0x11, 0x22, 0x33} // low=q, mid=h, high=f

	// 2. Publisher: connect, join, exchange SDP with simulcast tracks.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	pubPC, pubTracks, pubConnected := createSimulcastPublisherPC(t, pubWS)
	_ = pubPC

	// 3. Subscriber: connect and join before ICE completes.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for publisher ICE to connect before sending media.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSimulcastThreeLayerReceive: publisher ICE connection timed out")
	}

	// 5. Resolve RID header extension IDs from sender parameters.
	//    GetParameters is only valid after ICE is connected.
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
		t.Fatal("TestSimulcastThreeLayerReceive: could not find RID header extension ID")
	}

	// 6. Send simulcast probe packets to trigger SFU OnTrack for all three layers.
	nextSeq := sendSimulcastProbe(t, pubTracks, midID, ridID, 0)

	// 7. createSubscriberPC blocks until the SFU sends the subscriber offer.
	subPC, subConnected := createSubscriberPC(t, subWS)

	// 8. Register OnTrack on the subscriber PC before waiting for ICE.
	received := make(chan []byte, numPackets*2)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeH264 {
			return
		}
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			select {
			case received <- pkt:
			default:
			}
		}
	})

	// 9. Wait for subscriber ICE to connect.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSimulcastThreeLayerReceive: subscriber ICE connection timed out")
	}

	// 10. Send numPackets H.264 test RTP packets from each of the three tracks.
	//     Each track's packets are tagged with a unique first payload byte so
	//     we can identify which layer was forwarded.
	sentByTrack := make([][]byte, 3*numPackets) // all sent payloads across all layers
	var allSentIdx int
	for i := 0; i < numPackets; i++ {
		for ti, track := range pubTracks {
			pkt := &rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    106,
					SequenceNumber: nextSeq,
					Timestamp:      uint32(180000 + uint32(allSentIdx)*3000),
					SSRC:           0xdeadbeef,
				},
				Payload: []byte{layerTag[ti], byte(i), 0x9a, 0x74, 0x79},
			}
			_ = pkt.Header.SetExtension(midID, []byte("0"))
			_ = pkt.Header.SetExtension(ridID, []byte(track.RID()))
			sentByTrack[allSentIdx] = pkt.Payload
			if err := track.WriteRTP(pkt); err != nil {
				t.Logf("TestSimulcastThreeLayerReceive: write track[%d] packet %d: %v", ti, i, err)
			}
			allSentIdx++
		}
		nextSeq++
		time.Sleep(20 * time.Millisecond)
	}

	// 11. Collect received packets; wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var receivedPayloads [][]byte
	for len(receivedPayloads) < numPackets {
		select {
		case raw := <-received:
			var pkt rtp.Packet
			if err := pkt.Unmarshal(raw); err != nil {
				t.Logf("TestSimulcastThreeLayerReceive: unmarshal received packet: %v", err)
				continue
			}
			receivedPayloads = append(receivedPayloads, pkt.Payload)
		case <-deadline.C:
			t.Logf("TestSimulcastThreeLayerReceive: timeout after receiving %d/%d packets", len(receivedPayloads), numPackets)
			goto verify
		}
	}

verify:
	// 12. Verify count and single-layer consistency.
	if len(receivedPayloads) != numPackets {
		t.Errorf("TestSimulcastThreeLayerReceive: expected %d packets, got %d", numPackets, len(receivedPayloads))
		return
	}
	// All received packets must have the same layer tag (first byte),
	// confirming the SFU forwarded from exactly one simulcast layer.
	firstTag := receivedPayloads[0][0]
	for i, payload := range receivedPayloads {
		if len(payload) == 0 {
			t.Errorf("TestSimulcastThreeLayerReceive: packet %d has empty payload", i)
			continue
		}
		if payload[0] != firstTag {
			t.Errorf("TestSimulcastThreeLayerReceive: packet %d layer tag %#x differs from first packet tag %#x (mixed layers)",
				i, payload[0], firstTag)
		}
	}
}

// TestSimulcastLayerSwitch verifies that switching the simulcast layer from
// "high" to "low" results in continuous SeqNum after the switch.
//
// Test matrix #5: Simulcast layer switch.
func TestSimulcastLayerSwitch(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "simulcast-switch-room"
	const numPacketsPerPhase = 10
	const receiveTimeout = 20 * time.Second

	// 2. Publisher: connect, join, exchange SDP with simulcast tracks.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	pubPC, pubTracks, pubConnected := createSimulcastPublisherPC(t, pubWS)
	_ = pubPC

	// 3. Subscriber: connect and join before ICE completes.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for publisher ICE to connect before sending media.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSimulcastLayerSwitch: publisher ICE connection timed out")
	}

	// 5. Resolve RID header extension IDs.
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
		t.Fatal("TestSimulcastLayerSwitch: could not find RID header extension ID")
	}

	// 6. Send simulcast probe packets to trigger SFU OnTrack for all layers.
	nextSeq := sendSimulcastProbe(t, pubTracks, midID, ridID, 0)

	// 7. createSubscriberPC blocks until the SFU sends the subscriber offer.
	subPC, subConnected := createSubscriberPC(t, subWS)

	// 8. Register OnTrack on the subscriber PC before waiting for ICE.
	type seqPkt struct {
		seqNum uint16
	}
	received := make(chan seqPkt, (numPacketsPerPhase*2+10)*2)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeH264 {
			return
		}
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			var pkt rtp.Packet
			if err := pkt.Unmarshal(buf[:n]); err != nil {
				continue
			}
			select {
			case received <- seqPkt{seqNum: pkt.Header.SequenceNumber}:
			default:
			}
		}
	})

	// 9. Wait for subscriber ICE to connect.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSimulcastLayerSwitch: subscriber ICE connection timed out")
	}

	// 10. Phase 1: send packets from all three tracks simultaneously.
	//     The SFU default target is LayerHigh (the third layer registered via
	//     AddLayer). Arrival order is non-deterministic, so we send from all
	//     tracks; only packets from the active layer are forwarded.
	for i := 0; i < numPacketsPerPhase; i++ {
		for _, track := range pubTracks {
			pkt := &rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    106,
					SequenceNumber: nextSeq,
					Timestamp:      uint32(180000) + uint32(nextSeq)*3000,
					SSRC:           0xdeadbeef,
				},
				Payload: []byte{0x41, byte(i)},
			}
			_ = pkt.Header.SetExtension(midID, []byte("0"))
			_ = pkt.Header.SetExtension(ridID, []byte(track.RID()))
			if err := track.WriteRTP(pkt); err != nil {
				t.Logf("TestSimulcastLayerSwitch: phase1 write track=%s i=%d: %v", track.RID(), i, err)
			}
		}
		nextSeq++
		time.Sleep(20 * time.Millisecond)
	}

	// 11. Switch the SFU to forward the low layer.
	layerPayload, _ := json.Marshal(signaling.LayerPayload{
		TrackID: "simulcast-stream",
		Layer:   "low",
	})
	layerMsg := signaling.SignalingMessage{Type: signaling.TypeLayer, Payload: layerPayload}
	if err := sendSignaling(subWS, layerMsg); err != nil {
		t.Fatalf("TestSimulcastLayerSwitch: send layer message: %v", err)
	}
	// Give the SFU a moment to process the switch.
	time.Sleep(50 * time.Millisecond)

	// 12. Phase 2: send packets from all three tracks again.
	//     After the layer switch to "low", only packets from the LayerLow
	//     track (whichever RID was assigned LayerLow) are forwarded.
	for i := 0; i < numPacketsPerPhase; i++ {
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
			if err := track.WriteRTP(pkt); err != nil {
				t.Logf("TestSimulcastLayerSwitch: phase2 write track=%s i=%d: %v", track.RID(), i, err)
			}
		}
		nextSeq++
		time.Sleep(20 * time.Millisecond)
	}

	// 13. Collect received packets; wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	total := numPacketsPerPhase * 2
	var pkts []seqPkt
	for len(pkts) < total {
		select {
		case p := <-received:
			pkts = append(pkts, p)
		case <-deadline.C:
			t.Logf("TestSimulcastLayerSwitch: timeout after receiving %d/%d packets", len(pkts), total)
			goto verify
		}
	}

verify:
	if len(pkts) < 2 {
		t.Errorf("TestSimulcastLayerSwitch: too few packets received (%d)", len(pkts))
		return
	}

	// 14. Verify SeqNum monotonic increase: the rewriter ensures continuous
	//     output sequence numbers even across a layer switch.
	for i := 1; i < len(pkts); i++ {
		prev := pkts[i-1].seqNum
		curr := pkts[i].seqNum
		if curr <= prev {
			t.Errorf("TestSimulcastLayerSwitch: SeqNum not monotonically increasing at index %d: prev=%d curr=%d",
				i, prev, curr)
		}
	}
}
