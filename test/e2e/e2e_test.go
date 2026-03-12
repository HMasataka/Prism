package e2e

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/internal/server"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v4"
)

// setupSFU starts an in-process SFU using httptest.Server and returns its URL
// along with a cleanup function.
func setupSFU(t *testing.T) (srvURL string, cleanup func()) {
	t.Helper()
	cfg := config.DefaultConfig()
	rm := room.NewRoomManager(&cfg)
	srv := server.NewServer(&cfg, rm)
	ts := httptest.NewServer(srv.Handler())
	return ts.URL, func() { ts.Close() }
}

// wsConnect dials a WebSocket connection to srvURL/ws and registers cleanup.
func wsConnect(t *testing.T, srvURL string) *websocket.Conn {
	t.Helper()
	wsURL := strings.Replace(srvURL, "http://", "ws://", 1) + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("wsConnect: dial failed: %v", err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

// joinRoom sends a TypeJoin message with the given roomID over ws.
func joinRoom(t *testing.T, ws *websocket.Conn, roomID string) {
	t.Helper()
	payload, err := json.Marshal(signaling.JoinPayload{RoomID: roomID})
	if err != nil {
		t.Fatalf("joinRoom: marshal failed: %v", err)
	}
	msg := signaling.SignalingMessage{
		Type:    signaling.TypeJoin,
		Payload: payload,
	}
	if err := sendSignaling(ws, msg); err != nil {
		t.Fatalf("joinRoom: send failed: %v", err)
	}
}

// newOpusAPI creates a webrtc.API with Opus registered.
func newOpusAPI() (*webrtc.API, error) {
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
	i := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, i); err != nil {
		return nil, err
	}
	return webrtc.NewAPI(
		webrtc.WithMediaEngine(m),
		webrtc.WithInterceptorRegistry(i),
	), nil
}

// newMultiCodecAPI creates a webrtc.API with Opus (audio) and H.264 (video) registered.
// newOpusAPI is preserved for backward compatibility with audio-only tests.
func newMultiCodecAPI() (*webrtc.API, error) {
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

// wsSession manages the WS connection for a single peer, dispatching incoming
// messages to registered handlers.
type wsSession struct {
	ws      *websocket.Conn
	pc      *webrtc.PeerConnection
	target  string
	onOffer chan signaling.SDPPayload
}

// newWSSession creates a wsSession and starts the dispatch loop in the background.
func newWSSession(t *testing.T, ws *websocket.Conn, pc *webrtc.PeerConnection, target string) *wsSession {
	s := &wsSession{
		ws:      ws,
		pc:      pc,
		target:  target,
		onOffer: make(chan signaling.SDPPayload, 4),
	}
	go s.run(t)
	return s
}

// run continuously reads messages from the WS and dispatches them.
func (s *wsSession) run(t *testing.T) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		var msg signaling.SignalingMessage
		err := wsjson.Read(ctx, s.ws, &msg)
		cancel()
		if err != nil {
			return
		}
		switch msg.Type {
		case signaling.TypeAnswer:
			var payload signaling.SDPPayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				continue
			}
			if payload.Target != s.target {
				continue
			}
			if err := s.pc.SetRemoteDescription(webrtc.SessionDescription{
				Type: webrtc.SDPTypeAnswer,
				SDP:  payload.SDP,
			}); err != nil {
				t.Logf("wsSession[%s]: SetRemoteDescription(answer): %v", s.target, err)
			}
		case signaling.TypeOffer:
			var payload signaling.SDPPayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				continue
			}
			select {
			case s.onOffer <- payload:
			default:
			}
		case signaling.TypeCandidate:
			var cp signaling.CandidatePayload
			if err := json.Unmarshal(msg.Payload, &cp); err != nil {
				continue
			}
			if cp.Target != s.target {
				continue
			}
			sdpMid := cp.SDPMid
			sdpMLineIndex := cp.SDPMLineIndex
			if err := s.pc.AddICECandidate(webrtc.ICECandidateInit{
				Candidate:     cp.Candidate,
				SDPMid:        &sdpMid,
				SDPMLineIndex: &sdpMLineIndex,
			}); err != nil {
				t.Logf("wsSession[%s]: AddICECandidate: %v", s.target, err)
			}
		}
	}
}

// connectedCh returns a channel that is closed when pc reaches Connected state.
func connectedCh(pc *webrtc.PeerConnection) <-chan struct{} {
	ch := make(chan struct{})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			select {
			case <-ch:
			default:
				close(ch)
			}
		}
	})
	return ch
}

// createPublisherPC creates a publisher PeerConnection with an Opus track,
// performs the SDP offer/answer exchange with the SFU, and returns the PC,
// track, and a channel that closes when ICE reaches Connected.
// ICE candidate forwarding runs in the background via sess.
func createPublisherPC(t *testing.T, ws *websocket.Conn) (*webrtc.PeerConnection, *webrtc.TrackLocalStaticRTP, <-chan struct{}) {
	t.Helper()

	api, err := newOpusAPI()
	if err != nil {
		t.Fatalf("createPublisherPC: newOpusAPI: %v", err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("createPublisherPC: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pc.Close() })

	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		"audio",
		"test",
	)
	if err != nil {
		t.Fatalf("createPublisherPC: NewTrackLocalStaticRTP: %v", err)
	}

	if _, err := pc.AddTrack(track); err != nil {
		t.Fatalf("createPublisherPC: AddTrack: %v", err)
	}

	// Start dispatch loop before offer so ICE candidates are handled immediately.
	newWSSession(t, ws, pc, "publisher")
	setupLocalICE(pc, ws, "publisher")

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("createPublisherPC: CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("createPublisherPC: SetLocalDescription: %v", err)
	}

	offerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    offer.SDP,
		Type:   "offer",
		Target: "publisher",
	})
	offerMsg := signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}
	if err := sendSignaling(ws, offerMsg); err != nil {
		t.Fatalf("createPublisherPC: send offer: %v", err)
	}

	return pc, track, connectedCh(pc)
}

// createVideoPublisherPC creates a publisher PeerConnection with an Opus audio track
// and an H.264 video track, performs the SDP offer/answer exchange with the SFU,
// and returns the PC, audio track, video track, and a channel that closes when
// ICE reaches Connected.
func createVideoPublisherPC(t *testing.T, ws *websocket.Conn) (*webrtc.PeerConnection, *webrtc.TrackLocalStaticRTP, *webrtc.TrackLocalStaticRTP, <-chan struct{}) {
	t.Helper()

	api, err := newMultiCodecAPI()
	if err != nil {
		t.Fatalf("createVideoPublisherPC: newMultiCodecAPI: %v", err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("createVideoPublisherPC: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pc.Close() })

	audioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeOpus,
			ClockRate:   48000,
			Channels:    2,
			SDPFmtpLine: "minptime=10;useinbandfec=1",
		},
		"audio",
		"test-audio",
	)
	if err != nil {
		t.Fatalf("createVideoPublisherPC: NewTrackLocalStaticRTP (audio): %v", err)
	}
	if _, err := pc.AddTrack(audioTrack); err != nil {
		t.Fatalf("createVideoPublisherPC: AddTrack (audio): %v", err)
	}

	videoTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
		},
		"video",
		"test-video",
	)
	if err != nil {
		t.Fatalf("createVideoPublisherPC: NewTrackLocalStaticRTP (video): %v", err)
	}
	if _, err := pc.AddTrack(videoTrack); err != nil {
		t.Fatalf("createVideoPublisherPC: AddTrack (video): %v", err)
	}

	// Start dispatch loop before offer so ICE candidates are handled immediately.
	newWSSession(t, ws, pc, "publisher")
	setupLocalICE(pc, ws, "publisher")

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("createVideoPublisherPC: CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("createVideoPublisherPC: SetLocalDescription: %v", err)
	}

	offerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    offer.SDP,
		Type:   "offer",
		Target: "publisher",
	})
	offerMsg := signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}
	if err := sendSignaling(ws, offerMsg); err != nil {
		t.Fatalf("createVideoPublisherPC: send offer: %v", err)
	}

	return pc, audioTrack, videoTrack, connectedCh(pc)
}

// createSubscriberPC waits for the SFU to send a subscriber offer, performs
// the answer exchange, and returns the PC and a channel that closes when ICE
// reaches Connected.
func createSubscriberPC(t *testing.T, ws *websocket.Conn) (*webrtc.PeerConnection, <-chan struct{}) {
	t.Helper()

	api, err := newMultiCodecAPI()
	if err != nil {
		t.Fatalf("createSubscriberPC: newMultiCodecAPI: %v", err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("createSubscriberPC: NewPeerConnection: %v", err)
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
		t.Fatalf("createSubscriberPC: timed out waiting for subscriber offer from SFU")
	}

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  payload.SDP,
	}); err != nil {
		t.Fatalf("createSubscriberPC: SetRemoteDescription: %v", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("createSubscriberPC: CreateAnswer: %v", err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		t.Fatalf("createSubscriberPC: SetLocalDescription: %v", err)
	}

	answerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    answer.SDP,
		Type:   "answer",
		Target: "subscriber",
	})
	answerMsg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: answerPayload}
	if err := sendSignaling(ws, answerMsg); err != nil {
		t.Fatalf("createSubscriberPC: send answer: %v", err)
	}

	return pc, connectedCh(pc)
}

// setupLocalICE registers OnICECandidate on pc to send candidates to the SFU.
func setupLocalICE(pc *webrtc.PeerConnection, ws *websocket.Conn, target string) {
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		ci := c.ToJSON()
		sdpMid := ""
		if ci.SDPMid != nil {
			sdpMid = *ci.SDPMid
		}
		var sdpMLineIndex uint16
		if ci.SDPMLineIndex != nil {
			sdpMLineIndex = *ci.SDPMLineIndex
		}
		payload, _ := json.Marshal(signaling.CandidatePayload{
			Candidate:     ci.Candidate,
			SDPMid:        sdpMid,
			SDPMLineIndex: sdpMLineIndex,
			Target:        target,
		})
		msg := signaling.SignalingMessage{Type: signaling.TypeCandidate, Payload: payload}
		_ = sendSignaling(ws, msg)
	})
}

// sendSignaling writes a SignalingMessage over ws using wsjson.
func sendSignaling(ws *websocket.Conn, msg signaling.SignalingMessage) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return wsjson.Write(ctx, ws, msg)
}
