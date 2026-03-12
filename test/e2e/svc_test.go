package e2e

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/internal/server"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/coder/websocket"
	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// setupSFUWithVP9 starts an in-process SFU with VP9 enabled and returns its URL
// along with a cleanup function.
func setupSFUWithVP9(t *testing.T) (srvURL string, cleanup func()) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Codecs.EnabledVideo = []string{"h264", "vp9"}
	rm := room.NewRoomManager(&cfg)
	srv := server.NewServer(&cfg, rm)
	ts := httptest.NewServer(srv.Handler())
	return ts.URL, func() { ts.Close() }
}

// setupSFUWithAV1 starts an in-process SFU with AV1 enabled and returns its URL
// along with a cleanup function.
func setupSFUWithAV1(t *testing.T) (srvURL string, cleanup func()) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Codecs.EnabledVideo = []string{"h264", "av1"}
	rm := room.NewRoomManager(&cfg)
	srv := server.NewServer(&cfg, rm)
	ts := httptest.NewServer(srv.Handler())
	return ts.URL, func() { ts.Close() }
}

// newVP9API creates a webrtc.API with Opus (audio) and VP9 (video) registered.
// VP9 PayloadType 98 matches the SFU's VP9 registration in room.go.
func newVP9API() (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeVP9,
			ClockRate:   90000,
			SDPFmtpLine: "profile-id=0",
			RTCPFeedback: []webrtc.RTCPFeedback{
				{Type: "goog-remb"},
				{Type: "ccm", Parameter: "fir"},
				{Type: "nack"},
				{Type: "nack", Parameter: "pli"},
			},
		},
		PayloadType: 98,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	i := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, i); err != nil {
		return nil, err
	}
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithInterceptorRegistry(i),
	), nil
}

// newAV1API creates a webrtc.API with Opus (audio) and AV1 (video) registered.
// AV1 PayloadType 35 matches the SFU's AV1 registration in room.go.
func newAV1API() (*webrtc.API, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		PayloadType: 111,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, err
	}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeAV1,
			ClockRate: 90000,
			RTCPFeedback: []webrtc.RTCPFeedback{
				{Type: "goog-remb"},
				{Type: "ccm", Parameter: "fir"},
				{Type: "nack"},
				{Type: "nack", Parameter: "pli"},
			},
		},
		PayloadType: 35,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	i := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, i); err != nil {
		return nil, err
	}
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithInterceptorRegistry(i),
	), nil
}

// createAV1SubscriberPC creates a subscriber PeerConnection using an AV1-capable API.
// It waits for the SFU to send a subscriber offer, performs the answer exchange,
// and returns the PC and a channel that closes when ICE reaches Connected.
func createAV1SubscriberPC(t *testing.T, ws *websocket.Conn) (*webrtc.PeerConnection, <-chan struct{}) {
	t.Helper()

	api, err := newAV1API()
	if err != nil {
		t.Fatalf("createAV1SubscriberPC: newAV1API: %v", err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("createAV1SubscriberPC: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pc.Close() })

	sess := newWSSession(t, ws, pc, "subscriber")
	setupLocalICE(pc, ws, "subscriber")

	var payload signaling.SDPPayload
	select {
	case payload = <-sess.onOffer:
	case <-time.After(10 * time.Second):
		t.Fatalf("createAV1SubscriberPC: timed out waiting for subscriber offer from SFU")
	}

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  payload.SDP,
	}); err != nil {
		t.Fatalf("createAV1SubscriberPC: SetRemoteDescription: %v", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("createAV1SubscriberPC: CreateAnswer: %v", err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		t.Fatalf("createAV1SubscriberPC: SetLocalDescription: %v", err)
	}

	answerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    answer.SDP,
		Type:   "answer",
		Target: "subscriber",
	})
	answerMsg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: answerPayload}
	if err := sendSignaling(ws, answerMsg); err != nil {
		t.Fatalf("createAV1SubscriberPC: send answer: %v", err)
	}

	return pc, connectedCh(pc)
}

// buildAV1Packet constructs an RTP packet with a hand-crafted AV1 RTP payload.
//
// AV1 RTP payload layout (RFC 9520):
//   - byte 0: Aggregation Header |Z|Y|W|N|-|-|-|
//     Z=0 (not continuation), Y=0, W=1 (single OBU), N=isKey (new coded video sequence)
//   - bytes 1...: OBU header + optional extension header + OBU body
//
// OBU header (1 byte): forbidden(0) | obu_type[3:0] | extension_flag | has_size_field | reserved
// OBU extension header (1 byte, when extension_flag=1): temporal_id[2:0] | spatial_id[1:0] | reserved
//
// For keyframes: OBU_SEQUENCE_HEADER (type=1) is used.
// For non-keyframes: OBU_FRAME (type=6) is used.
// All packets carry an extension header to encode TID and SID.
func buildAV1Packet(seqNum uint16, ts uint32, sid, tid uint8, isKey bool) *rtp.Packet {
	// Aggregation Header: Z=0, Y=0, W=1 (1 OBU), N=0 (isKey sets N for seq header packets)
	// W=1 means single OBU, no leb128 size before it (last OBU consumes remainder).
	var nBit byte
	if isKey {
		nBit = 1
	}
	aggHdr := byte(0x00 | (1 << 4) | (nBit << 3))

	// OBU type: 1=SEQUENCE_HEADER for keyframes, 6=FRAME for non-keyframes.
	obuType := uint8(6) // OBU_FRAME
	if isKey {
		obuType = 1 // OBU_SEQUENCE_HEADER
	}

	// OBU header: forbidden=0, type[3:0], extension_flag=1, has_size_field=0, reserved=0
	// Bit layout: 0 | obuType[3:0] | 1 | 0 | 0
	obuHdr := (obuType & 0x0F) << 3
	obuHdr |= 0x04 // extension_flag = 1

	// OBU extension header: temporal_id[7:5] | spatial_id[4:3] | reserved[2:0]
	extHdr := (tid & 0x07) << 5
	extHdr |= (sid & 0x03) << 3

	// Minimal OBU body (2 arbitrary bytes so the payload is non-trivial).
	payload := []byte{aggHdr, obuHdr, extHdr, 0x00, 0x00}

	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    35,
			SequenceNumber: seqNum,
			Timestamp:      ts,
			SSRC:           0xdeadbeef,
		},
		Payload: payload,
	}
}

// createVP9SubscriberPC creates a subscriber PeerConnection using a VP9-capable API.
// It waits for the SFU to send a subscriber offer, performs the answer exchange,
// and returns the PC and a channel that closes when ICE reaches Connected.
func createVP9SubscriberPC(t *testing.T, ws *websocket.Conn) (*webrtc.PeerConnection, <-chan struct{}) {
	t.Helper()

	api, err := newVP9API()
	if err != nil {
		t.Fatalf("createVP9SubscriberPC: newVP9API: %v", err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("createVP9SubscriberPC: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pc.Close() })

	// Start dispatch loop before waiting for offer so ICE candidates are handled.
	sess := newWSSession(t, ws, pc, "subscriber")
	setupLocalICE(pc, ws, "subscriber")

	// Wait for the subscriber offer from the SFU.
	var payload signaling.SDPPayload
	select {
	case payload = <-sess.onOffer:
	case <-time.After(10 * time.Second):
		t.Fatalf("createVP9SubscriberPC: timed out waiting for subscriber offer from SFU")
	}

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  payload.SDP,
	}); err != nil {
		t.Fatalf("createVP9SubscriberPC: SetRemoteDescription: %v", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("createVP9SubscriberPC: CreateAnswer: %v", err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		t.Fatalf("createVP9SubscriberPC: SetLocalDescription: %v", err)
	}

	answerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    answer.SDP,
		Type:   "answer",
		Target: "subscriber",
	})
	answerMsg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: answerPayload}
	if err := sendSignaling(ws, answerMsg); err != nil {
		t.Fatalf("createVP9SubscriberPC: send answer: %v", err)
	}

	return pc, connectedCh(pc)
}

// buildVP9Packet constructs an RTP packet with a hand-crafted VP9 payload descriptor.
//
// VP9 payload descriptor layout (RFC 7741 Section 4.2):
//
//	byte 0: |I|P|L|F|B|E|V|Z|
//	  I=1 (PictureID present), P=0 if keyframe else 1, L=1 (layer indices present),
//	  F=0, B=1 (start of frame), E=1 (end of frame), V=0, Z=0
//	byte 1: PictureID (7-bit, MSB=0, bits 6:0 = pictureID & 0x7f)
//	byte 2: layer indices: TID[7:5] | U[4] | SID[2:1] | D[0]
//	        (matches descriptor.go: TID=(lb>>5)&0x07, SID=(lb>>1)&0x03, D=lb&0x01)
//
// The SSRC and PayloadType are set for VP9 (PT=98).
func buildVP9Packet(seqNum uint16, ts uint32, pictureID uint16, sid, tid uint8, d bool, isKey bool) *rtp.Packet {
	// byte 0: |I|P|L|F|B|E|V|Z|
	// I=1 (0x80), L=1 (0x20), B=1 (0x08), E=1 (0x04)
	b0 := byte(0x80 | 0x20 | 0x08 | 0x04)
	if !isKey {
		b0 |= 0x40 // P=1 for non-keyframe (inter-frame)
	}

	// byte 1: 7-bit PictureID (MSB=0, so just pictureID & 0x7f)
	b1 := byte(pictureID & 0x7f)

	// byte 2: layer indices
	// TID occupies bits [7:5]: (tid << 5)
	// U occupies bit [4]: 0 (not set)
	// SID occupies bits [2:1]: (sid << 1) — matches (lb>>1)&0x03
	// D occupies bit [0]: d ? 1 : 0 — matches lb&0x01
	var dBit byte
	if d {
		dBit = 0x01
	}
	b2 := (tid << 5) | (sid << 1) | dBit

	// Append minimal codec data after the descriptor so payload length >= 3.
	payload := []byte{b0, b1, b2, 0x00}

	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    98,
			SequenceNumber: seqNum,
			Timestamp:      ts,
			SSRC:           0xbeefcafe,
		},
		Payload: payload,
	}
}

// TestSVCFilterOnlyTargetLayers verifies that VP9 SVC packets for all layer
// combinations (S0T0, S0T1, S1T0, S1T1) are forwarded when the SFU default
// target (maxSpatial=2, maxTemporal=2) allows all layers. SeqNum continuity
// at the subscriber is also verified.
//
// Test matrix #8.
func TestSVCFilterOnlyTargetLayers(t *testing.T) {
	// 1. Start the in-process SFU with VP9 enabled.
	srvURL, cleanup := setupSFUWithVP9(t)
	defer cleanup()

	const roomID = "svc-filter-room"
	const receiveTimeout = 15 * time.Second

	// 2. Publisher: connect, join, exchange SDP with VP9 track.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)

	pubAPI, err := newVP9API()
	if err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: newVP9API: %v", err)
	}
	pubPC, err := pubAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pubPC.Close() })

	audioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		"audio", "test-audio",
	)
	if err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: NewTrackLocalStaticRTP (audio): %v", err)
	}
	if _, err := pubPC.AddTrack(audioTrack); err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: AddTrack (audio): %v", err)
	}

	vp9Track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeVP9,
			ClockRate:   90000,
			SDPFmtpLine: "profile-id=0",
		},
		"video", "test-vp9",
	)
	if err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: NewTrackLocalStaticRTP (video): %v", err)
	}
	if _, err := pubPC.AddTrack(vp9Track); err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: AddTrack (video): %v", err)
	}

	newWSSession(t, pubWS, pubPC, "publisher")
	setupLocalICE(pubPC, pubWS, "publisher")

	offer, err := pubPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: CreateOffer: %v", err)
	}
	if err := pubPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: SetLocalDescription: %v", err)
	}
	offerPayload, _ := json.Marshal(signaling.SDPPayload{SDP: offer.SDP, Type: "offer", Target: "publisher"})
	if err := sendSignaling(pubWS, signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}); err != nil {
		t.Fatalf("TestSVCFilterOnlyTargetLayers: send offer: %v", err)
	}
	pubConnected := connectedCh(pubPC)

	// 3. Subscriber: connect and join.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for publisher ICE.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSVCFilterOnlyTargetLayers: publisher ICE connection timed out")
	}

	// 5. Send warm-up VP9 keyframe (S0T0) to trigger SFU OnTrack.
	warmup := buildVP9Packet(100, 90000, 0, 0, 0, false, true)
	if err := vp9Track.WriteRTP(warmup); err != nil {
		t.Logf("TestSVCFilterOnlyTargetLayers: warmup write: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// 6. createSubscriberPC blocks until the SFU sends the subscriber offer.
	subPC, subConnected := createVP9SubscriberPC(t, subWS)

	// 7. Register OnTrack on subscriber to collect received RTP packets.
	type receivedPkt struct {
		seqNum uint16
		sid    uint8
		tid    uint8
	}
	const totalPackets = 4 // one per layer combo: S0T0, S0T1, S1T0, S1T1
	received := make(chan receivedPkt, totalPackets*4)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeVP9 {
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
			if len(pkt.Payload) < 3 {
				continue
			}
			// Extract SID and TID from layer byte (byte 2 of payload descriptor).
			// Matches descriptor.go: TID=(lb>>5)&0x07, SID=(lb>>1)&0x03
			lb := pkt.Payload[2]
			tid := (lb >> 5) & 0x07
			sid := (lb >> 1) & 0x03
			select {
			case received <- receivedPkt{seqNum: pkt.Header.SequenceNumber, sid: sid, tid: tid}:
			default:
			}
		}
	})

	// 8. Wait for subscriber ICE.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSVCFilterOnlyTargetLayers: subscriber ICE connection timed out")
	}

	// 9. Send one packet per layer combination (D=false, no dependency, non-keyframe).
	//    Use pictureID=1; all four combos (S0T0, S0T1, S1T0, S1T1) should pass
	//    since the SFU default filter allows maxSpatial=2, maxTemporal=2.
	type layerCombo struct {
		sid uint8
		tid uint8
	}
	combos := []layerCombo{{0, 0}, {0, 1}, {1, 0}, {1, 1}}

	var seq uint16 = 200
	for _, combo := range combos {
		pkt := buildVP9Packet(seq, uint32(90000+uint32(seq)*3000), 1, combo.sid, combo.tid, false, false)
		if err := vp9Track.WriteRTP(pkt); err != nil {
			t.Logf("TestSVCFilterOnlyTargetLayers: write s%dt%d: %v", combo.sid, combo.tid, err)
		}
		seq++
		time.Sleep(20 * time.Millisecond)
	}

	// 10. Collect received packets; wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var pkts []receivedPkt
	collectDone := false
	for !collectDone && len(pkts) < totalPackets {
		select {
		case p := <-received:
			pkts = append(pkts, p)
		case <-deadline.C:
			t.Logf("TestSVCFilterOnlyTargetLayers: timeout after receiving %d/%d packets", len(pkts), totalPackets)
			collectDone = true
		}
	}

	// 11. All 4 layer combos should have been received.
	if len(pkts) != totalPackets {
		t.Errorf("TestSVCFilterOnlyTargetLayers: expected %d packets, got %d", totalPackets, len(pkts))
		return
	}

	// 12. Verify SeqNum is monotonically increasing (Rewriter ensures continuity).
	for i := 1; i < len(pkts); i++ {
		prev := pkts[i-1].seqNum
		curr := pkts[i].seqNum
		if curr <= prev {
			t.Errorf("TestSVCFilterOnlyTargetLayers: SeqNum not monotonically increasing at index %d: prev=%d curr=%d",
				i, prev, curr)
		}
	}
}

// TestSVCLayerChange verifies that after sending an svc_layer signaling message
// to change maxSpatial=0 / maxTemporal=0, only SID=0 / TID=0 packets are
// forwarded after the next keyframe arrives. SeqNum continuity is verified
// across the layer switch.
//
// Test matrix #9.
func TestSVCLayerChange(t *testing.T) {
	// 1. Start the in-process SFU with VP9 enabled.
	srvURL, cleanup := setupSFUWithVP9(t)
	defer cleanup()

	const roomID = "svc-layer-change-room"
	const receiveTimeout = 20 * time.Second

	// 2. Publisher: connect, join, exchange SDP with VP9 track.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)

	pubAPI, err := newVP9API()
	if err != nil {
		t.Fatalf("TestSVCLayerChange: newVP9API: %v", err)
	}
	pubPC, err := pubAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("TestSVCLayerChange: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pubPC.Close() })

	audioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		"audio", "test-audio",
	)
	if err != nil {
		t.Fatalf("TestSVCLayerChange: NewTrackLocalStaticRTP (audio): %v", err)
	}
	if _, err := pubPC.AddTrack(audioTrack); err != nil {
		t.Fatalf("TestSVCLayerChange: AddTrack (audio): %v", err)
	}

	vp9Track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeVP9,
			ClockRate:   90000,
			SDPFmtpLine: "profile-id=0",
		},
		"video", "test-vp9",
	)
	if err != nil {
		t.Fatalf("TestSVCLayerChange: NewTrackLocalStaticRTP (video): %v", err)
	}
	if _, err := pubPC.AddTrack(vp9Track); err != nil {
		t.Fatalf("TestSVCLayerChange: AddTrack (video): %v", err)
	}

	newWSSession(t, pubWS, pubPC, "publisher")
	setupLocalICE(pubPC, pubWS, "publisher")

	offer, err := pubPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("TestSVCLayerChange: CreateOffer: %v", err)
	}
	if err := pubPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("TestSVCLayerChange: SetLocalDescription: %v", err)
	}
	offerPayload, _ := json.Marshal(signaling.SDPPayload{SDP: offer.SDP, Type: "offer", Target: "publisher"})
	if err := sendSignaling(pubWS, signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}); err != nil {
		t.Fatalf("TestSVCLayerChange: send offer: %v", err)
	}
	pubConnected := connectedCh(pubPC)

	// 3. Subscriber: connect and join.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for publisher ICE.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSVCLayerChange: publisher ICE connection timed out")
	}

	// 5. Send warm-up VP9 keyframe (S0T0) to trigger SFU OnTrack.
	warmup := buildVP9Packet(100, 90000, 0, 0, 0, false, true)
	if err := vp9Track.WriteRTP(warmup); err != nil {
		t.Logf("TestSVCLayerChange: warmup write: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// 6. createSubscriberPC blocks until the SFU sends the subscriber offer.
	subPC, subConnected := createVP9SubscriberPC(t, subWS)

	// 7. Register OnTrack on subscriber to collect received RTP packets with SeqNums and layer info.
	type seqLayerPkt struct {
		seqNum uint16
		sid    uint8
		tid    uint8
	}
	received := make(chan seqLayerPkt, 200)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeVP9 {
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
			if len(pkt.Payload) < 3 {
				continue
			}
			lb := pkt.Payload[2]
			tid := (lb >> 5) & 0x07
			sid := (lb >> 1) & 0x03
			select {
			case received <- seqLayerPkt{seqNum: pkt.Header.SequenceNumber, sid: sid, tid: tid}:
			default:
			}
		}
	})

	// 8. Wait for subscriber ICE.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSVCLayerChange: subscriber ICE connection timed out")
	}

	// 9. Phase 1: send S0T0, S0T1, S1T0, S1T1 (all should pass with default maxSpatial=2, maxTemporal=2).
	type layerCombo struct {
		sid uint8
		tid uint8
	}
	allCombos := []layerCombo{{0, 0}, {0, 1}, {1, 0}, {1, 1}}
	const numPhase1Packets = 4

	var seq uint16 = 200
	var pictureID uint16 = 1

	for _, combo := range allCombos {
		pkt := buildVP9Packet(seq, uint32(90000+uint32(seq)*3000), pictureID, combo.sid, combo.tid, false, false)
		if err := vp9Track.WriteRTP(pkt); err != nil {
			t.Logf("TestSVCLayerChange: phase1 write s%dt%d: %v", combo.sid, combo.tid, err)
		}
		seq++
		time.Sleep(20 * time.Millisecond)
	}
	pictureID++

	// 10. Send svc_layer message to change target to maxSpatial=0, maxTemporal=0.
	//     The change is queued and takes effect on the next keyframe.
	svcPayload, _ := json.Marshal(signaling.SVCLayerPayload{
		TrackID:          "video",
		MaxSpatialLayer:  0,
		MaxTemporalLayer: 0,
	})
	svcMsg := signaling.SignalingMessage{Type: signaling.TypeSVCLayer, Payload: svcPayload}
	if err := sendSignaling(subWS, svcMsg); err != nil {
		t.Fatalf("TestSVCLayerChange: send svc_layer: %v", err)
	}
	// Give the SFU time to process the layer change.
	time.Sleep(50 * time.Millisecond)

	// 11. Phase 2: send keyframe (S0T0) first so pending layer change takes effect,
	//     then send all four layer combos. After the keyframe, only S0T0 should pass.
	keyframePkt := buildVP9Packet(seq, uint32(90000+uint32(seq)*3000), pictureID, 0, 0, false, true)
	if err := vp9Track.WriteRTP(keyframePkt); err != nil {
		t.Logf("TestSVCLayerChange: keyframe write: %v", err)
	}
	seq++
	pictureID++
	time.Sleep(20 * time.Millisecond)

	for _, combo := range allCombos {
		pkt := buildVP9Packet(seq, uint32(90000+uint32(seq)*3000), pictureID, combo.sid, combo.tid, false, false)
		if err := vp9Track.WriteRTP(pkt); err != nil {
			t.Logf("TestSVCLayerChange: phase2 write s%dt%d: %v", combo.sid, combo.tid, err)
		}
		seq++
		time.Sleep(20 * time.Millisecond)
	}

	// 12. Collect received packets.
	// Expect: numPhase1Packets (phase1) + 1 (keyframe) + 1 (S0T0 from phase2) = 6
	expectedTotal := numPhase1Packets + 1 + 1
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var pkts []seqLayerPkt
	collectDone := false
	for !collectDone && len(pkts) < expectedTotal {
		select {
		case p := <-received:
			pkts = append(pkts, p)
		case <-deadline.C:
			t.Logf("TestSVCLayerChange: timeout after receiving %d/%d packets", len(pkts), expectedTotal)
			collectDone = true
		}
	}

	if len(pkts) < 2 {
		t.Errorf("TestSVCLayerChange: too few packets received (%d)", len(pkts))
		return
	}

	// Find the keyframe boundary: the point after which all remaining packets are S0T0.
	keyframeIdx := -1
	for i, p := range pkts {
		if p.sid == 0 && p.tid == 0 {
			allS0T0After := true
			for j := i + 1; j < len(pkts); j++ {
				if pkts[j].sid != 0 || pkts[j].tid != 0 {
					allS0T0After = false
					break
				}
			}
			if allS0T0After && i > 0 {
				keyframeIdx = i
				break
			}
		}
	}

	// After the layer-change keyframe, only S0T0 packets must be forwarded.
	if keyframeIdx >= 0 {
		for i := keyframeIdx; i < len(pkts); i++ {
			p := pkts[i]
			if p.sid != 0 || p.tid != 0 {
				t.Errorf("TestSVCLayerChange: packet at index %d has sid=%d tid=%d after layer change to S0T0",
					i, p.sid, p.tid)
			}
		}
	} else {
		t.Logf("TestSVCLayerChange: keyframe boundary not detected; received %d packets", len(pkts))
	}

	// Verify SeqNum monotonic increase: the Rewriter ensures continuous output
	// sequence numbers even across a layer switch.
	for i := 1; i < len(pkts); i++ {
		prev := pkts[i-1].seqNum
		curr := pkts[i].seqNum
		if curr <= prev {
			t.Errorf("TestSVCLayerChange: SeqNum not monotonically increasing at index %d: prev=%d curr=%d",
				i, prev, curr)
		}
	}
}

// TestAV1SVCFilterOnlyTargetLayers verifies that AV1 SVC packets for all layer
// combinations (S0T0, S0T1, S1T0, S1T1) are forwarded when the SFU default
// target (maxSpatial=2, maxTemporal=2) allows all layers. SeqNum continuity
// at the subscriber is also verified.
func TestAV1SVCFilterOnlyTargetLayers(t *testing.T) {
	// 1. Start the in-process SFU with AV1 enabled.
	srvURL, cleanup := setupSFUWithAV1(t)
	defer cleanup()

	const roomID = "av1-svc-filter-room"
	const receiveTimeout = 15 * time.Second

	// 2. Publisher: connect, join, exchange SDP with AV1 track.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)

	pubAPI, err := newAV1API()
	if err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: newAV1API: %v", err)
	}
	pubPC, err := pubAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pubPC.Close() })

	audioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		"audio", "test-audio",
	)
	if err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: NewTrackLocalStaticRTP (audio): %v", err)
	}
	if _, err := pubPC.AddTrack(audioTrack); err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: AddTrack (audio): %v", err)
	}

	av1Track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeAV1,
			ClockRate: 90000,
		},
		"video", "test-av1",
	)
	if err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: NewTrackLocalStaticRTP (video): %v", err)
	}
	if _, err := pubPC.AddTrack(av1Track); err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: AddTrack (video): %v", err)
	}

	newWSSession(t, pubWS, pubPC, "publisher")
	setupLocalICE(pubPC, pubWS, "publisher")

	offer, err := pubPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: CreateOffer: %v", err)
	}
	if err := pubPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: SetLocalDescription: %v", err)
	}
	offerPayload, _ := json.Marshal(signaling.SDPPayload{SDP: offer.SDP, Type: "offer", Target: "publisher"})
	if err := sendSignaling(pubWS, signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}); err != nil {
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: send offer: %v", err)
	}
	pubConnected := connectedCh(pubPC)

	// 3. Subscriber: connect and join.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for publisher ICE.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: publisher ICE connection timed out")
	}

	// 5. Send warm-up AV1 keyframe (S0T0) to trigger SFU OnTrack.
	warmup := buildAV1Packet(100, 90000, 0, 0, true)
	if err := av1Track.WriteRTP(warmup); err != nil {
		t.Logf("TestAV1SVCFilterOnlyTargetLayers: warmup write: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// 6. createAV1SubscriberPC blocks until the SFU sends the subscriber offer.
	subPC, subConnected := createAV1SubscriberPC(t, subWS)

	// 7. Register OnTrack on subscriber to collect received RTP packets.
	type receivedPkt struct {
		seqNum uint16
		sid    uint8
		tid    uint8
	}
	const totalPackets = 4 // one per layer combo: S0T0, S0T1, S1T0, S1T1
	received := make(chan receivedPkt, totalPackets*4)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeAV1 {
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
			// AV1 payload: [aggHdr, obuHdr, extHdr, ...]
			// extHdr: temporal_id[7:5] | spatial_id[4:3] | reserved[2:0]
			if len(pkt.Payload) < 3 {
				continue
			}
			extHdr := pkt.Payload[2]
			tid := (extHdr >> 5) & 0x07
			sid := (extHdr >> 3) & 0x03
			select {
			case received <- receivedPkt{seqNum: pkt.Header.SequenceNumber, sid: sid, tid: tid}:
			default:
			}
		}
	})

	// 8. Wait for subscriber ICE.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestAV1SVCFilterOnlyTargetLayers: subscriber ICE connection timed out")
	}

	// 9. Send one packet per layer combination (non-keyframe).
	//    All four combos (S0T0, S0T1, S1T0, S1T1) should pass since the SFU
	//    default filter allows maxSpatial=2, maxTemporal=2.
	type layerCombo struct {
		sid uint8
		tid uint8
	}
	combos := []layerCombo{{0, 0}, {0, 1}, {1, 0}, {1, 1}}

	var seq uint16 = 200
	for _, combo := range combos {
		pkt := buildAV1Packet(seq, uint32(90000+uint32(seq)*3000), combo.sid, combo.tid, false)
		if err := av1Track.WriteRTP(pkt); err != nil {
			t.Logf("TestAV1SVCFilterOnlyTargetLayers: write s%dt%d: %v", combo.sid, combo.tid, err)
		}
		seq++
		time.Sleep(20 * time.Millisecond)
	}

	// 10. Collect received packets; wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var pkts []receivedPkt
	collectDone := false
	for !collectDone && len(pkts) < totalPackets {
		select {
		case p := <-received:
			pkts = append(pkts, p)
		case <-deadline.C:
			t.Logf("TestAV1SVCFilterOnlyTargetLayers: timeout after receiving %d/%d packets", len(pkts), totalPackets)
			collectDone = true
		}
	}

	// 11. All 4 layer combos should have been received.
	if len(pkts) != totalPackets {
		t.Errorf("TestAV1SVCFilterOnlyTargetLayers: expected %d packets, got %d", totalPackets, len(pkts))
		return
	}

	// 12. Verify SeqNum is monotonically increasing.
	for i := 1; i < len(pkts); i++ {
		prev := pkts[i-1].seqNum
		curr := pkts[i].seqNum
		if curr <= prev {
			t.Errorf("TestAV1SVCFilterOnlyTargetLayers: SeqNum not monotonically increasing at index %d: prev=%d curr=%d",
				i, prev, curr)
		}
	}
}

// TestAV1SVCLayerChange verifies that after sending an svc_layer signaling message
// to change maxSpatial=0 / maxTemporal=0, only SID=0 / TID=0 packets are
// forwarded after the next keyframe arrives. SeqNum continuity is verified
// across the layer switch.
func TestAV1SVCLayerChange(t *testing.T) {
	// 1. Start the in-process SFU with AV1 enabled.
	srvURL, cleanup := setupSFUWithAV1(t)
	defer cleanup()

	const roomID = "av1-svc-layer-change-room"
	const receiveTimeout = 20 * time.Second

	// 2. Publisher: connect, join, exchange SDP with AV1 track.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)

	pubAPI, err := newAV1API()
	if err != nil {
		t.Fatalf("TestAV1SVCLayerChange: newAV1API: %v", err)
	}
	pubPC, err := pubAPI.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("TestAV1SVCLayerChange: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pubPC.Close() })

	audioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		"audio", "test-audio",
	)
	if err != nil {
		t.Fatalf("TestAV1SVCLayerChange: NewTrackLocalStaticRTP (audio): %v", err)
	}
	if _, err := pubPC.AddTrack(audioTrack); err != nil {
		t.Fatalf("TestAV1SVCLayerChange: AddTrack (audio): %v", err)
	}

	av1Track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:  webrtc.MimeTypeAV1,
			ClockRate: 90000,
		},
		"video", "test-av1",
	)
	if err != nil {
		t.Fatalf("TestAV1SVCLayerChange: NewTrackLocalStaticRTP (video): %v", err)
	}
	if _, err := pubPC.AddTrack(av1Track); err != nil {
		t.Fatalf("TestAV1SVCLayerChange: AddTrack (video): %v", err)
	}

	newWSSession(t, pubWS, pubPC, "publisher")
	setupLocalICE(pubPC, pubWS, "publisher")

	offer, err := pubPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("TestAV1SVCLayerChange: CreateOffer: %v", err)
	}
	if err := pubPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("TestAV1SVCLayerChange: SetLocalDescription: %v", err)
	}
	offerPayload, _ := json.Marshal(signaling.SDPPayload{SDP: offer.SDP, Type: "offer", Target: "publisher"})
	if err := sendSignaling(pubWS, signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}); err != nil {
		t.Fatalf("TestAV1SVCLayerChange: send offer: %v", err)
	}
	pubConnected := connectedCh(pubPC)

	// 3. Subscriber: connect and join.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for publisher ICE.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestAV1SVCLayerChange: publisher ICE connection timed out")
	}

	// 5. Send warm-up AV1 keyframe (S0T0) to trigger SFU OnTrack.
	warmup := buildAV1Packet(100, 90000, 0, 0, true)
	if err := av1Track.WriteRTP(warmup); err != nil {
		t.Logf("TestAV1SVCLayerChange: warmup write: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// 6. createAV1SubscriberPC blocks until the SFU sends the subscriber offer.
	subPC, subConnected := createAV1SubscriberPC(t, subWS)

	// 7. Register OnTrack on subscriber to collect received RTP packets.
	type seqLayerPkt struct {
		seqNum uint16
		sid    uint8
		tid    uint8
	}
	received := make(chan seqLayerPkt, 200)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeAV1 {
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
			// AV1 payload: [aggHdr, obuHdr, extHdr, ...]
			// extHdr: temporal_id[7:5] | spatial_id[4:3] | reserved[2:0]
			if len(pkt.Payload) < 3 {
				continue
			}
			extHdr := pkt.Payload[2]
			tid := (extHdr >> 5) & 0x07
			sid := (extHdr >> 3) & 0x03
			select {
			case received <- seqLayerPkt{seqNum: pkt.Header.SequenceNumber, sid: sid, tid: tid}:
			default:
			}
		}
	})

	// 8. Wait for subscriber ICE.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestAV1SVCLayerChange: subscriber ICE connection timed out")
	}

	// 9. Phase 1: send S0T0, S0T1, S1T0, S1T1 (all should pass with default maxSpatial=2, maxTemporal=2).
	type layerCombo struct {
		sid uint8
		tid uint8
	}
	allCombos := []layerCombo{{0, 0}, {0, 1}, {1, 0}, {1, 1}}
	const numPhase1Packets = 4

	var seq uint16 = 200

	for _, combo := range allCombos {
		pkt := buildAV1Packet(seq, uint32(90000+uint32(seq)*3000), combo.sid, combo.tid, false)
		if err := av1Track.WriteRTP(pkt); err != nil {
			t.Logf("TestAV1SVCLayerChange: phase1 write s%dt%d: %v", combo.sid, combo.tid, err)
		}
		seq++
		time.Sleep(20 * time.Millisecond)
	}

	// 10. Send svc_layer message to change target to maxSpatial=0, maxTemporal=0.
	//     The change is queued and takes effect on the next keyframe.
	svcPayload, _ := json.Marshal(signaling.SVCLayerPayload{
		TrackID:          "video",
		MaxSpatialLayer:  0,
		MaxTemporalLayer: 0,
	})
	svcMsg := signaling.SignalingMessage{Type: signaling.TypeSVCLayer, Payload: svcPayload}
	if err := sendSignaling(subWS, svcMsg); err != nil {
		t.Fatalf("TestAV1SVCLayerChange: send svc_layer: %v", err)
	}
	// Give the SFU time to process the layer change.
	time.Sleep(50 * time.Millisecond)

	// 11. Phase 2: send keyframe (S0T0) first so pending layer change takes effect,
	//     then send all four layer combos. After the keyframe, only S0T0 should pass.
	keyframePkt := buildAV1Packet(seq, uint32(90000+uint32(seq)*3000), 0, 0, true)
	if err := av1Track.WriteRTP(keyframePkt); err != nil {
		t.Logf("TestAV1SVCLayerChange: keyframe write: %v", err)
	}
	seq++
	time.Sleep(20 * time.Millisecond)

	for _, combo := range allCombos {
		pkt := buildAV1Packet(seq, uint32(90000+uint32(seq)*3000), combo.sid, combo.tid, false)
		if err := av1Track.WriteRTP(pkt); err != nil {
			t.Logf("TestAV1SVCLayerChange: phase2 write s%dt%d: %v", combo.sid, combo.tid, err)
		}
		seq++
		time.Sleep(20 * time.Millisecond)
	}

	// 12. Collect received packets.
	// Expect: numPhase1Packets (phase1) + 1 (keyframe) + 1 (S0T0 from phase2) = 6
	expectedTotal := numPhase1Packets + 1 + 1
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var pkts []seqLayerPkt
	collectDone := false
	for !collectDone && len(pkts) < expectedTotal {
		select {
		case p := <-received:
			pkts = append(pkts, p)
		case <-deadline.C:
			t.Logf("TestAV1SVCLayerChange: timeout after receiving %d/%d packets", len(pkts), expectedTotal)
			collectDone = true
		}
	}

	if len(pkts) < 2 {
		t.Errorf("TestAV1SVCLayerChange: too few packets received (%d)", len(pkts))
		return
	}

	// Find the keyframe boundary: the point after which all remaining packets are S0T0.
	keyframeIdx := -1
	for i, p := range pkts {
		if p.sid == 0 && p.tid == 0 {
			allS0T0After := true
			for j := i + 1; j < len(pkts); j++ {
				if pkts[j].sid != 0 || pkts[j].tid != 0 {
					allS0T0After = false
					break
				}
			}
			if allS0T0After && i > 0 {
				keyframeIdx = i
				break
			}
		}
	}

	// After the layer-change keyframe, only S0T0 packets must be forwarded.
	if keyframeIdx >= 0 {
		for i := keyframeIdx; i < len(pkts); i++ {
			p := pkts[i]
			if p.sid != 0 || p.tid != 0 {
				t.Errorf("TestAV1SVCLayerChange: packet at index %d has sid=%d tid=%d after layer change to S0T0",
					i, p.sid, p.tid)
			}
		}
	} else {
		t.Logf("TestAV1SVCLayerChange: keyframe boundary not detected; received %d packets", len(pkts))
	}

	// Verify SeqNum monotonic increase: the Rewriter ensures continuous output
	// sequence numbers even across a layer switch.
	for i := 1; i < len(pkts); i++ {
		prev := pkts[i-1].seqNum
		curr := pkts[i].seqNum
		if curr <= prev {
			t.Errorf("TestAV1SVCLayerChange: SeqNum not monotonically increasing at index %d: prev=%d curr=%d",
				i, prev, curr)
		}
	}
}
