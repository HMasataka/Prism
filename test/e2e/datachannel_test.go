package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/coder/websocket"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// createSubscriberPCWithSession creates a subscriber PC and returns both the PC
// and the wsSession so that subsequent renegotiation offers can be handled.
func createSubscriberPCWithSession(t *testing.T, ws *websocket.Conn) (*webrtc.PeerConnection, *wsSession, <-chan struct{}) {
	t.Helper()

	api, err := newMultiCodecAPI()
	if err != nil {
		t.Fatalf("createSubscriberPCWithSession: newMultiCodecAPI: %v", err)
	}

	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("createSubscriberPCWithSession: NewPeerConnection: %v", err)
	}
	t.Cleanup(func() { pc.Close() })

	sess := newWSSession(t, ws, pc, "subscriber")
	setupLocalICE(pc, ws, "subscriber")

	// Wait for the first subscriber offer from the SFU (track offer).
	var payload signaling.SDPPayload
	select {
	case payload = <-sess.onOffer:
	case <-time.After(10 * time.Second):
		t.Fatalf("createSubscriberPCWithSession: timed out waiting for subscriber offer from SFU")
	}

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  payload.SDP,
	}); err != nil {
		t.Fatalf("createSubscriberPCWithSession: SetRemoteDescription: %v", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("createSubscriberPCWithSession: CreateAnswer: %v", err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		t.Fatalf("createSubscriberPCWithSession: SetLocalDescription: %v", err)
	}

	answerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    answer.SDP,
		Type:   "answer",
		Target: "subscriber",
	})
	answerMsg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: answerPayload}
	if err := sendSignaling(ws, answerMsg); err != nil {
		t.Fatalf("createSubscriberPCWithSession: send answer: %v", err)
	}

	return pc, sess, connectedCh(pc)
}

// handleRenegotiation drains sess.onOffer and answers each offer until ctx is done.
// This handles subsequent renegotiation offers (e.g. for DataChannels) that arrive
// after the initial subscriber offer has already been handled.
func handleRenegotiation(ctx context.Context, t *testing.T, ws *websocket.Conn, pc *webrtc.PeerConnection, sess *wsSession) {
	t.Helper()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case payload, ok := <-sess.onOffer:
				if !ok {
					return
				}
				if err := pc.SetRemoteDescription(webrtc.SessionDescription{
					Type: webrtc.SDPTypeOffer,
					SDP:  payload.SDP,
				}); err != nil {
					t.Logf("handleRenegotiation: SetRemoteDescription: %v", err)
					continue
				}
				answer, err := pc.CreateAnswer(nil)
				if err != nil {
					t.Logf("handleRenegotiation: CreateAnswer: %v", err)
					continue
				}
				if err := pc.SetLocalDescription(answer); err != nil {
					t.Logf("handleRenegotiation: SetLocalDescription: %v", err)
					continue
				}
				answerPayload, _ := json.Marshal(signaling.SDPPayload{
					SDP:    answer.SDP,
					Type:   "answer",
					Target: "subscriber",
				})
				answerMsg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: answerPayload}
				if err := sendSignaling(ws, answerMsg); err != nil {
					t.Logf("handleRenegotiation: send answer: %v", err)
				}
			}
		}
	}()
}

// waitDCOpen waits until dc.ReadyState() == Open, registering OnOpen and also
// polling in case the DC was already open before OnOpen was registered.
func waitDCOpen(t *testing.T, dc *webrtc.DataChannel, timeout time.Duration, testName string) error {
	t.Helper()
	if dc.ReadyState() == webrtc.DataChannelStateOpen {
		return nil
	}
	ch := make(chan struct{}, 1)
	dc.OnOpen(func() {
		select {
		case ch <- struct{}{}:
		default:
		}
	})
	// Double-check after registering, in case it opened between the ReadyState
	// check and registering OnOpen.
	if dc.ReadyState() == webrtc.DataChannelStateOpen {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("%s: DC %q did not open within %s", testName, dc.Label(), timeout)
	}
}

// setupDataChannelPeers sets up a publisher and subscriber peer pair for
// DataChannel testing. It returns the publisher PC, subscriber PC, subscriber
// session (for renegotiation), and connection channels.
func setupDataChannelPeers(t *testing.T, roomID string, labels []string) (
	pubPC *webrtc.PeerConnection,
	dcs map[string]*webrtc.DataChannel,
	subPC *webrtc.PeerConnection,
	subSess *wsSession,
	subWS *websocket.Conn,
	pubConnected <-chan struct{},
	subConnected <-chan struct{},
) {
	t.Helper()

	srvURL, cleanup := setupSFU(t)
	t.Cleanup(cleanup)

	// Publisher
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)

	api, err := newOpusAPI()
	if err != nil {
		t.Fatalf("setupDataChannelPeers: newOpusAPI: %v", err)
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("setupDataChannelPeers: NewPeerConnection: %v", err)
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
		t.Fatalf("setupDataChannelPeers: NewTrackLocalStaticRTP: %v", err)
	}
	if _, err := pc.AddTrack(track); err != nil {
		t.Fatalf("setupDataChannelPeers: AddTrack: %v", err)
	}

	// Create DataChannels before the offer so they are included in SDP.
	dcs = make(map[string]*webrtc.DataChannel, len(labels))
	for _, label := range labels {
		dc, err := pc.CreateDataChannel(label, nil)
		if err != nil {
			t.Fatalf("setupDataChannelPeers: CreateDataChannel(%q): %v", label, err)
		}
		dcs[label] = dc
	}

	newWSSession(t, pubWS, pc, "publisher")
	setupLocalICE(pc, pubWS, "publisher")

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("setupDataChannelPeers: CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("setupDataChannelPeers: SetLocalDescription: %v", err)
	}

	offerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    offer.SDP,
		Type:   "offer",
		Target: "publisher",
	})
	offerMsg := signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}
	if err := sendSignaling(pubWS, offerMsg); err != nil {
		t.Fatalf("setupDataChannelPeers: send offer: %v", err)
	}

	pubConnected = connectedCh(pc)
	pubPC = pc

	// Subscriber
	subWSConn := wsConnect(t, srvURL)
	joinRoom(t, subWSConn, roomID)

	// Wait for publisher ICE to connect.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("setupDataChannelPeers: publisher ICE timed out")
	}

	// Send warm-up RTP so SFU OnTrack fires, triggering subscriber offer.
	warmup := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: 999,
			Timestamp:      47040,
			SSRC:           0xdeadbeef,
		},
		Payload: []byte{0xff, 0x00},
	}
	for i := 0; i < 5; i++ {
		raw, err := warmup.Marshal()
		if err != nil {
			t.Fatalf("setupDataChannelPeers: marshal warmup: %v", err)
		}
		_, _ = track.Write(raw)
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	subPC, subSess, subConnected = createSubscriberPCWithSession(t, subWSConn)
	subWS = subWSConn
	return pubPC, dcs, subPC, subSess, subWS, pubConnected, subConnected
}

// TestDataChannelRelay verifies that a message sent by the publisher on a
// DataChannel is received by the subscriber.
func TestDataChannelRelay(t *testing.T) {
	const roomID = "dc-relay-room"

	pubPC, dcs, subPC, subSess, subWS, _, subConnected := setupDataChannelPeers(t, roomID, []string{"chat"})
	_ = pubPC

	// Register OnDataChannel BEFORE starting renegotiation handling.
	// subDCReady is closed when the subscriber's DC is ready to receive messages.
	subDCReady := make(chan struct{})
	subReceived := make(chan string, 4)
	subPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "chat" {
			return
		}
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			select {
			case subReceived <- string(msg.Data):
			default:
			}
		})
		// Signal that the subscriber DC is ready (either already open or will open).
		dc.OnOpen(func() {
			select {
			case <-subDCReady:
			default:
				close(subDCReady)
			}
		})
		if dc.ReadyState() == webrtc.DataChannelStateOpen {
			select {
			case <-subDCReady:
			default:
				close(subDCReady)
			}
		}
	})

	// Start handling renegotiation offers (e.g. DataChannel offer from SFU).
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	handleRenegotiation(ctx, t, subWS, subPC, subSess)

	// Wait for subscriber ICE.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelRelay: subscriber ICE timed out")
	}

	// Wait for the subscriber's DC to be ready before sending.
	select {
	case <-subDCReady:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelRelay: subscriber DC did not become ready")
	}

	// Publisher: wait for DC to open, then send.
	chatDC := dcs["chat"]
	if err := waitDCOpen(t, chatDC, 10*time.Second, "TestDataChannelRelay"); err != nil {
		t.Fatalf("TestDataChannelRelay: publisher DC open timed out: %v", err)
	}

	const testMsg = "hello from peer A"
	if err := chatDC.SendText(testMsg); err != nil {
		t.Fatalf("TestDataChannelRelay: SendText: %v", err)
	}

	select {
	case got := <-subReceived:
		if got != testMsg {
			t.Errorf("TestDataChannelRelay: got %q, want %q", got, testMsg)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelRelay: timed out waiting for subscriber to receive message")
	}
}

// TestDataChannelLabelIsolation verifies that a message sent on the "chat"
// DataChannel is not delivered to the "control" DataChannel.
func TestDataChannelLabelIsolation(t *testing.T) {
	const roomID = "dc-isolation-room"

	pubPC, dcs, subPC, subSess, subWS, _, subConnected := setupDataChannelPeers(t, roomID, []string{"chat", "control"})
	_ = pubPC

	// Register OnDataChannel BEFORE starting renegotiation handling.
	chatReceived := make(chan string, 4)
	controlReceived := make(chan string, 4)

	// subChatDCReady is closed when the subscriber's "chat" DC is open.
	subChatDCReady := make(chan struct{})
	subPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		switch dc.Label() {
		case "chat":
			dc.OnOpen(func() {
				select {
				case <-subChatDCReady:
				default:
					close(subChatDCReady)
				}
			})
			if dc.ReadyState() == webrtc.DataChannelStateOpen {
				select {
				case <-subChatDCReady:
				default:
					close(subChatDCReady)
				}
			}
			dc.OnMessage(func(msg webrtc.DataChannelMessage) {
				select {
				case chatReceived <- string(msg.Data):
				default:
				}
			})
		case "control":
			dc.OnMessage(func(msg webrtc.DataChannelMessage) {
				select {
				case controlReceived <- string(msg.Data):
				default:
				}
			})
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	handleRenegotiation(ctx, t, subWS, subPC, subSess)

	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelLabelIsolation: subscriber ICE timed out")
	}

	// Wait for the subscriber's chat DC to be ready before sending.
	select {
	case <-subChatDCReady:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelLabelIsolation: subscriber chat DC did not become ready")
	}

	// Also wait for publisher's chat DC to be open.
	chatDC := dcs["chat"]
	if err := waitDCOpen(t, chatDC, 10*time.Second, "TestDataChannelLabelIsolation"); err != nil {
		t.Fatalf("TestDataChannelLabelIsolation: publisher chat DC open timed out: %v", err)
	}

	const chatMsg = "hello chat"
	if err := chatDC.SendText(chatMsg); err != nil {
		t.Fatalf("TestDataChannelLabelIsolation: SendText: %v", err)
	}

	// Verify chat DC receives the message.
	select {
	case got := <-chatReceived:
		if got != chatMsg {
			t.Errorf("TestDataChannelLabelIsolation: chat got %q, want %q", got, chatMsg)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelLabelIsolation: timed out waiting for chat message")
	}

	// Verify control DC does NOT receive the message.
	select {
	case got := <-controlReceived:
		t.Errorf("TestDataChannelLabelIsolation: control unexpectedly received %q", got)
	case <-time.After(500 * time.Millisecond):
		// Expected: no message on control channel.
	}
}

// TestDataChannelSenderExclusion verifies that the publisher's own subscriber
// PC does not receive messages the publisher sends on its DataChannel.
func TestDataChannelSenderExclusion(t *testing.T) {
	const roomID = "dc-exclusion-room"

	_, dcs, subPC, subSess, subWS, _, subConnected := setupDataChannelPeers(t, roomID, []string{"chat"})

	// Register OnDataChannel BEFORE starting renegotiation handling.
	subDCReady := make(chan struct{})
	subReceived := make(chan string, 4)
	subPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnOpen(func() {
			select {
			case <-subDCReady:
			default:
				close(subDCReady)
			}
		})
		if dc.ReadyState() == webrtc.DataChannelStateOpen {
			select {
			case <-subDCReady:
			default:
				close(subDCReady)
			}
		}
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			select {
			case subReceived <- string(msg.Data):
			default:
			}
		})
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	handleRenegotiation(ctx, t, subWS, subPC, subSess)

	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelSenderExclusion: subscriber ICE timed out")
	}

	// Wait for subscriber's DC to be ready.
	select {
	case <-subDCReady:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelSenderExclusion: subscriber DC did not become ready")
	}

	// Wait for the publisher DC to open.
	chatDC := dcs["chat"]
	if err := waitDCOpen(t, chatDC, 10*time.Second, "TestDataChannelSenderExclusion"); err != nil {
		t.Fatalf("TestDataChannelSenderExclusion: publisher DC open timed out: %v", err)
	}

	// Send from publisher (Peer A).
	if err := chatDC.SendText("from peer A"); err != nil {
		t.Fatalf("TestDataChannelSenderExclusion: SendText: %v", err)
	}

	// Peer B should receive the message.
	select {
	case got := <-subReceived:
		if got != "from peer A" {
			t.Errorf("TestDataChannelSenderExclusion: got %q, want %q", got, "from peer A")
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("TestDataChannelSenderExclusion: timed out waiting for subscriber to receive message")
	}

	// Verify no extra duplicate message arrives (sender exclusion: Peer A's own
	// subscriber DC should not receive the message Peer A sent).
	select {
	case extra := <-subReceived:
		t.Errorf("TestDataChannelSenderExclusion: unexpected extra message received: %q", extra)
	case <-time.After(300 * time.Millisecond):
		// Expected: no extra message.
	}
}
