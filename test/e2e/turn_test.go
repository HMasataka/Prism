package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/internal/server"
	"github.com/HMasataka/Prism/internal/signaling"
	intturn "github.com/HMasataka/Prism/internal/turn"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/interceptor"
	"github.com/pion/rtp"
	"github.com/pion/turn/v4"
	"github.com/pion/webrtc/v4"
)

// setupTURNSFU starts an in-process TURN server and an SFU configured to
// distribute TURN credentials. It returns the SFU URL, the TURN server port,
// and a cleanup function.
func setupTURNSFU(t *testing.T) (srvURL string, turnPort int, cleanup func()) {
	t.Helper()

	const authSecret = "test-turn-secret"

	turnCfg := &config.TURNConfig{
		Addr:       "127.0.0.1:0",
		Realm:      "prism",
		AuthSecret: authSecret,
		PublicIP:   "127.0.0.1",
		MinPort:    50000,
		MaxPort:    50100,
	}
	turnSrv, err := intturn.NewTURNServer(turnCfg)
	if err != nil {
		t.Fatalf("setupTURNSFU: NewTURNServer: %v", err)
	}
	t.Cleanup(func() {
		if cerr := turnSrv.Close(); cerr != nil {
			t.Logf("setupTURNSFU: TURN server Close: %v", cerr)
		}
	})

	port := turnSrv.Port()

	cfg := config.DefaultConfig()
	cfg.TURN.AuthSecret = authSecret
	cfg.TURN.URL = fmt.Sprintf("turn:127.0.0.1:%d", port)
	cfg.TURN.CredentialTTL = time.Hour

	rm := room.NewRoomManager(&cfg)
	srv := server.NewServer(&cfg, rm)
	ts := httptest.NewServer(srv.Handler())

	return ts.URL, port, func() { ts.Close() }
}

// newRelayOpusAPI creates a webrtc.API with Opus and H.264 codecs registered,
// and returns a webrtc.Configuration that forces relay-only ICE via the given
// TURN server.
func newRelayOpusAPI(t *testing.T, turnPort int, authSecret string) (*webrtc.API, webrtc.Configuration) {
	t.Helper()

	username, password, err := turn.GenerateLongTermTURNRESTCredentials(authSecret, "test-relay-peer", time.Hour)
	if err != nil {
		t.Fatalf("newRelayOpusAPI: GenerateLongTermTURNRESTCredentials: %v", err)
	}

	pcCfg := webrtc.Configuration{
		ICETransportPolicy: webrtc.ICETransportPolicyRelay,
		ICEServers: []webrtc.ICEServer{
			{
				URLs:       []string{fmt.Sprintf("turn:127.0.0.1:%d", turnPort)},
				Username:   username,
				Credential: password,
			},
		},
	}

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
		t.Fatalf("newRelayOpusAPI: RegisterCodec opus: %v", err)
	}
	// Register H.264 so the subscriber can handle offers that include video.
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
			RTCPFeedback: []webrtc.RTCPFeedback{
				{Type: "goog-remb"},
				{Type: "ccm", Parameter: "fir"},
				{Type: "nack"},
				{Type: "nack", Parameter: "pli"},
			},
		},
		PayloadType: 106,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		t.Fatalf("newRelayOpusAPI: RegisterCodec H264: %v", err)
	}

	reg := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, reg); err != nil {
		t.Fatalf("newRelayOpusAPI: RegisterDefaultInterceptors: %v", err)
	}

	api := webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithInterceptorRegistry(reg),
	)
	return api, pcCfg
}

// TestJoinResponseICEServers verifies that the join_response message includes
// TURN credentials when the SFU is configured with a TURN auth secret and URL.
func TestJoinResponseICEServers(t *testing.T) {
	srvURL, turnPort, cleanup := setupTURNSFU(t)
	defer cleanup()

	ws := wsConnect(t, srvURL)

	// Send join request.
	joinRoom(t, ws, "ice-servers-test-room")

	// Read the first message, which must be join_response.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var msg signaling.SignalingMessage
	if err := wsjson.Read(ctx, ws, &msg); err != nil {
		t.Fatalf("TestJoinResponseICEServers: read join_response: %v", err)
	}
	if msg.Type != signaling.TypeJoinResponse {
		t.Fatalf("TestJoinResponseICEServers: expected %q message, got %q", signaling.TypeJoinResponse, msg.Type)
	}

	var resp signaling.JoinResponsePayload
	if err := json.Unmarshal(msg.Payload, &resp); err != nil {
		t.Fatalf("TestJoinResponseICEServers: unmarshal payload: %v", err)
	}

	// Find the TURN entry among the ICE servers.
	turnURL := fmt.Sprintf("turn:127.0.0.1:%d", turnPort)
	var found bool
	for _, srv := range resp.ICEServers {
		for _, u := range srv.URLs {
			if u == turnURL {
				found = true
				if srv.Username == "" {
					t.Error("TestJoinResponseICEServers: TURN entry has empty username")
				}
				if srv.Credential == "" {
					t.Error("TestJoinResponseICEServers: TURN entry has empty credential")
				}
			}
		}
	}
	if !found {
		t.Errorf("TestJoinResponseICEServers: TURN URL %q not found in ice_servers: %v", turnURL, resp.ICEServers)
	}
}

// TestTURNRelayE2E verifies that two peers can exchange media exclusively
// through a TURN relay (ICETransportPolicyRelay). The publisher sends RTP
// packets and the subscriber must receive them routed via the relay.
func TestTURNRelayE2E(t *testing.T) {
	srvURL, turnPort, cleanup := setupTURNSFU(t)
	defer cleanup()

	const authSecret = "test-turn-secret"
	const roomID = "turn-relay-room"
	const numPackets = 10
	const receiveTimeout = 15 * time.Second

	// 1. Publisher: connect WS, join room, create relay-only PeerConnection.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)

	pubAPI, pubPCCfg := newRelayOpusAPI(t, turnPort, authSecret)
	pubPC, err := pubAPI.NewPeerConnection(pubPCCfg)
	if err != nil {
		t.Fatalf("TestTURNRelayE2E: publisher NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pubPC.Close() })

	pubTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		"audio",
		"test-turn",
	)
	if err != nil {
		t.Fatalf("TestTURNRelayE2E: NewTrackLocalStaticRTP: %v", err)
	}
	if _, err := pubPC.AddTrack(pubTrack); err != nil {
		t.Fatalf("TestTURNRelayE2E: AddTrack: %v", err)
	}

	// Start dispatch loop and ICE forwarding before creating the offer.
	newWSSession(t, pubWS, pubPC, "publisher")
	setupLocalICE(pubPC, pubWS, "publisher")

	pubOffer, err := pubPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("TestTURNRelayE2E: publisher CreateOffer: %v", err)
	}
	if err := pubPC.SetLocalDescription(pubOffer); err != nil {
		t.Fatalf("TestTURNRelayE2E: publisher SetLocalDescription: %v", err)
	}
	offerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    pubOffer.SDP,
		Type:   "offer",
		Target: "publisher",
	})
	if err := sendSignaling(pubWS, signaling.SignalingMessage{
		Type:    signaling.TypeOffer,
		Payload: offerPayload,
	}); err != nil {
		t.Fatalf("TestTURNRelayE2E: send publisher offer: %v", err)
	}
	pubConnected := connectedCh(pubPC)

	// 2. Subscriber: connect and join before publisher ICE connects so the SFU
	//    can deliver the subscriber offer as soon as OnTrack fires.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 3. Wait for publisher ICE to connect through the relay.
	select {
	case <-pubConnected:
	case <-time.After(20 * time.Second):
		t.Fatalf("TestTURNRelayE2E: publisher ICE connection timed out")
	}

	// 4. Send warm-up packets so the SFU's OnTrack fires and it sends a
	//    subscriber offer to the waiting subscriber peer.
	warmup := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: 1,
			Timestamp:      48000,
			SSRC:           0xcafebabe,
		},
		Payload: []byte{0xff, 0x00},
	}
	for i := 0; i < 5; i++ {
		raw, wErr := warmup.Marshal()
		if wErr != nil {
			t.Fatalf("TestTURNRelayE2E: marshal warmup: %v", wErr)
		}
		if _, wErr := pubTrack.Write(raw); wErr != nil {
			t.Logf("TestTURNRelayE2E: warmup write %d: %v", i, wErr)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 5. Create subscriber PeerConnection with relay-only ICE.
	subAPI, subPCCfg := newRelayOpusAPI(t, turnPort, authSecret)
	subPC, err := subAPI.NewPeerConnection(subPCCfg)
	if err != nil {
		t.Fatalf("TestTURNRelayE2E: subscriber NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { subPC.Close() })

	// Start dispatch loop and ICE forwarding before waiting for the SFU offer.
	subSess := newWSSession(t, subWS, subPC, "subscriber")
	setupLocalICE(subPC, subWS, "subscriber")

	// Wait for the subscriber offer from the SFU (triggered by OnTrack above).
	var subOfferPayload signaling.SDPPayload
	select {
	case subOfferPayload = <-subSess.onOffer:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestTURNRelayE2E: timed out waiting for subscriber offer from SFU")
	}

	if err := subPC.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  subOfferPayload.SDP,
	}); err != nil {
		t.Fatalf("TestTURNRelayE2E: subscriber SetRemoteDescription: %v", err)
	}
	subAnswer, err := subPC.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("TestTURNRelayE2E: subscriber CreateAnswer: %v", err)
	}
	if err := subPC.SetLocalDescription(subAnswer); err != nil {
		t.Fatalf("TestTURNRelayE2E: subscriber SetLocalDescription: %v", err)
	}
	answerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    subAnswer.SDP,
		Type:   "answer",
		Target: "subscriber",
	})
	if err := sendSignaling(subWS, signaling.SignalingMessage{
		Type:    signaling.TypeAnswer,
		Payload: answerPayload,
	}); err != nil {
		t.Fatalf("TestTURNRelayE2E: send subscriber answer: %v", err)
	}
	subConnected := connectedCh(subPC)

	// 6. Register OnTrack before waiting for subscriber ICE so we don't miss
	//    packets arriving immediately after connection.
	received := make(chan []byte, numPackets*2)
	subPC.OnTrack(func(remoteTrack *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, readErr := remoteTrack.Read(buf)
			if readErr != nil {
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

	// 7. Wait for subscriber ICE to connect through the relay.
	select {
	case <-subConnected:
	case <-time.After(20 * time.Second):
		t.Fatalf("TestTURNRelayE2E: subscriber ICE connection timed out")
	}

	// 8. Send numbered test RTP packets from the publisher.
	sentPayloads := make([][]byte, numPackets)
	for i := 0; i < numPackets; i++ {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    111,
				SequenceNumber: uint16(3000 + i),
				Timestamp:      uint32(96000 + i*960),
				SSRC:           0xcafebabe,
			},
			Payload: []byte{byte(i), 0x0a, 0x0b, 0x0c},
		}
		raw, mErr := pkt.Marshal()
		if mErr != nil {
			t.Fatalf("TestTURNRelayE2E: marshal RTP packet %d: %v", i, mErr)
		}
		if _, wErr := pubTrack.Write(raw); wErr != nil {
			t.Logf("TestTURNRelayE2E: write packet %d: %v", i, wErr)
		}
		sentPayloads[i] = pkt.Payload
		time.Sleep(20 * time.Millisecond)
	}

	// 9. Collect received packets; wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var receivedPayloads [][]byte
	for len(receivedPayloads) < numPackets {
		select {
		case raw := <-received:
			var pkt rtp.Packet
			if uErr := pkt.Unmarshal(raw); uErr != nil {
				t.Logf("TestTURNRelayE2E: unmarshal received packet: %v", uErr)
				continue
			}
			receivedPayloads = append(receivedPayloads, pkt.Payload)
		case <-deadline.C:
			t.Logf("TestTURNRelayE2E: timeout after receiving %d/%d packets", len(receivedPayloads), numPackets)
			goto verify
		}
	}

verify:
	// 10. Verify payload match.
	if len(receivedPayloads) != numPackets {
		t.Errorf("TestTURNRelayE2E: expected %d packets, got %d", numPackets, len(receivedPayloads))
		return
	}
	for i, got := range receivedPayloads {
		want := sentPayloads[i]
		if !bytes.Equal(got, want) {
			t.Errorf("TestTURNRelayE2E: packet %d payload mismatch: got %v, want %v", i, got, want)
		}
	}
}
