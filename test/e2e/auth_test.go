package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
	"github.com/golang-jwt/jwt/v5"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// setupAuthSFU starts an in-process SFU with JWT authentication enabled.
// It returns the server URL and a cleanup function.
func setupAuthSFU(t *testing.T, secret string) (srvURL string, cleanup func()) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Auth = config.AuthConfig{
		Enabled: true,
		Secret:  secret,
	}
	rm := room.NewRoomManager(&cfg)
	srv := server.NewServer(&cfg, rm)
	ts := httptest.NewServer(srv.Handler())
	return ts.URL, func() { ts.Close() }
}

// generateToken creates a signed JWT token for use in tests.
func generateToken(secret, roomID, participantID string, canPublish bool, exp time.Time) string {
	claims := jwt.MapClaims{
		"room_id":        roomID,
		"participant_id": participantID,
		"can_publish":    canPublish,
		"exp":            exp.Unix(),
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		panic(fmt.Sprintf("generateToken: sign failed: %v", err))
	}
	return signed
}

// joinRoomWithToken sends a TypeJoin message with roomID and token.
func joinRoomWithToken(t *testing.T, ws *websocket.Conn, roomID, token string) {
	t.Helper()
	payload, err := json.Marshal(signaling.JoinPayload{RoomID: roomID, Token: token})
	if err != nil {
		t.Fatalf("joinRoomWithToken: marshal failed: %v", err)
	}
	msg := signaling.SignalingMessage{
		Type:    signaling.TypeJoin,
		Payload: payload,
	}
	if err := sendSignaling(ws, msg); err != nil {
		t.Fatalf("joinRoomWithToken: send failed: %v", err)
	}
}

// readNextMessage reads the next signaling message with a timeout.
func readNextMessage(t *testing.T, ws *websocket.Conn, timeout time.Duration) (signaling.SignalingMessage, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var msg signaling.SignalingMessage
	err := wsjson.Read(ctx, ws, &msg)
	return msg, err
}

// wsConnectRaw dials a WebSocket without registering t.Cleanup — caller controls lifecycle.
func wsConnectRaw(t *testing.T, srvURL string) *websocket.Conn {
	t.Helper()
	wsURL := strings.Replace(srvURL, "http://", "ws://", 1) + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("wsConnectRaw: dial failed: %v", err)
	}
	return conn
}

// TestAuthValidToken verifies that a valid token allows join and packet forwarding.
func TestAuthValidToken(t *testing.T) {
	const secret = "test-secret"
	const roomID = "auth-room"

	srvURL, cleanup := setupAuthSFU(t, secret)
	defer cleanup()

	pubToken := generateToken(secret, roomID, "peer-1", true, time.Now().Add(time.Hour))
	subToken := generateToken(secret, roomID, "peer-2", false, time.Now().Add(time.Hour))

	// Publisher connects and joins with valid token.
	pubWS := wsConnect(t, srvURL)
	joinRoomWithToken(t, pubWS, roomID, pubToken)
	_, pubTrack, pubConnected := createPublisherPC(t, pubWS)

	// Subscriber connects and joins with valid token.
	subWS := wsConnect(t, srvURL)
	joinRoomWithToken(t, subWS, roomID, subToken)

	// Wait for publisher ICE to connect.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestAuthValidToken: publisher ICE connection timed out")
	}

	// Send warmup packets so SFU's OnTrack fires and sends subscriber offer.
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
			t.Fatalf("TestAuthValidToken: marshal warmup: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestAuthValidToken: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// Subscriber completes SDP exchange — ICE connected proves valid-token join worked.
	_, subConnected := createSubscriberPC(t, subWS)
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestAuthValidToken: subscriber ICE connection timed out")
	}
}

// TestAuthInvalidToken verifies that an invalid token results in authentication_failed error.
func TestAuthInvalidToken(t *testing.T) {
	const secret = "test-secret"
	const roomID = "auth-room-invalid"

	srvURL, cleanup := setupAuthSFU(t, secret)
	defer cleanup()

	ws := wsConnectRaw(t, srvURL)
	defer ws.CloseNow()

	// Token signed with the wrong secret.
	badToken := generateToken("wrong-secret", roomID, "peer-x", true, time.Now().Add(time.Hour))
	joinRoomWithToken(t, ws, roomID, badToken)

	msg, err := readNextMessage(t, ws, 5*time.Second)
	if err != nil {
		t.Fatalf("TestAuthInvalidToken: read message failed: %v", err)
	}
	if msg.Type != signaling.TypeError {
		t.Fatalf("TestAuthInvalidToken: expected error message, got type %q", msg.Type)
	}
	var ep signaling.ErrorPayload
	if err := json.Unmarshal(msg.Payload, &ep); err != nil {
		t.Fatalf("TestAuthInvalidToken: unmarshal error payload: %v", err)
	}
	if ep.Code != "authentication_failed" {
		t.Errorf("TestAuthInvalidToken: expected code %q, got %q", "authentication_failed", ep.Code)
	}
}

// TestAuthExpiredToken verifies that an expired token is rejected.
func TestAuthExpiredToken(t *testing.T) {
	const secret = "test-secret"
	const roomID = "auth-room-expired"

	srvURL, cleanup := setupAuthSFU(t, secret)
	defer cleanup()

	ws := wsConnectRaw(t, srvURL)
	defer ws.CloseNow()

	// Token expired 1 hour ago.
	expiredToken := generateToken(secret, roomID, "peer-y", true, time.Now().Add(-time.Hour))
	joinRoomWithToken(t, ws, roomID, expiredToken)

	msg, err := readNextMessage(t, ws, 5*time.Second)
	if err != nil {
		t.Fatalf("TestAuthExpiredToken: read message failed: %v", err)
	}
	if msg.Type != signaling.TypeError {
		t.Fatalf("TestAuthExpiredToken: expected error message, got type %q", msg.Type)
	}
	var ep signaling.ErrorPayload
	if err := json.Unmarshal(msg.Payload, &ep); err != nil {
		t.Fatalf("TestAuthExpiredToken: unmarshal error payload: %v", err)
	}
	if ep.Code != "authentication_failed" {
		t.Errorf("TestAuthExpiredToken: expected code %q, got %q", "authentication_failed", ep.Code)
	}
}

// TestAuthRoomMismatch verifies that a token for a different room_id is rejected.
func TestAuthRoomMismatch(t *testing.T) {
	const secret = "test-secret"
	const roomID = "auth-room-target"
	const tokenRoomID = "auth-room-other"

	srvURL, cleanup := setupAuthSFU(t, secret)
	defer cleanup()

	ws := wsConnectRaw(t, srvURL)
	defer ws.CloseNow()

	// Token is valid but for a different room.
	mismatchToken := generateToken(secret, tokenRoomID, "peer-z", true, time.Now().Add(time.Hour))
	joinRoomWithToken(t, ws, roomID, mismatchToken)

	msg, err := readNextMessage(t, ws, 5*time.Second)
	if err != nil {
		t.Fatalf("TestAuthRoomMismatch: read message failed: %v", err)
	}
	if msg.Type != signaling.TypeError {
		t.Fatalf("TestAuthRoomMismatch: expected error message, got type %q", msg.Type)
	}
	var ep signaling.ErrorPayload
	if err := json.Unmarshal(msg.Payload, &ep); err != nil {
		t.Fatalf("TestAuthRoomMismatch: unmarshal error payload: %v", err)
	}
	if ep.Code != "authentication_failed" {
		t.Errorf("TestAuthRoomMismatch: expected code %q, got %q", "authentication_failed", ep.Code)
	}
}

// TestAuthPublishDenied verifies that a peer with CanPublish=false receives publish_denied.
func TestAuthPublishDenied(t *testing.T) {
	const secret = "test-secret"
	const roomID = "auth-room-publish"

	srvURL, cleanup := setupAuthSFU(t, secret)
	defer cleanup()

	// Connect with CanPublish=false.
	token := generateToken(secret, roomID, "peer-readonly", false, time.Now().Add(time.Hour))
	ws := wsConnect(t, srvURL)
	joinRoomWithToken(t, ws, roomID, token)

	// Build a publisher offer.
	api, err := newOpusAPI()
	if err != nil {
		t.Fatalf("TestAuthPublishDenied: newOpusAPI: %v", err)
	}
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("TestAuthPublishDenied: NewPeerConnection: %v", err)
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
		"test-denied",
	)
	if err != nil {
		t.Fatalf("TestAuthPublishDenied: NewTrackLocalStaticRTP: %v", err)
	}
	if _, err := pc.AddTrack(track); err != nil {
		t.Fatalf("TestAuthPublishDenied: AddTrack: %v", err)
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("TestAuthPublishDenied: CreateOffer: %v", err)
	}
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("TestAuthPublishDenied: SetLocalDescription: %v", err)
	}

	offerPayload, _ := json.Marshal(signaling.SDPPayload{
		SDP:    offer.SDP,
		Type:   "offer",
		Target: "publisher",
	})
	offerMsg := signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: offerPayload}
	if err := sendSignaling(ws, offerMsg); err != nil {
		t.Fatalf("TestAuthPublishDenied: send offer: %v", err)
	}

	// Wait for publish_denied error (may receive other messages first).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		remaining := time.Until(deadline)
		msg, err := readNextMessage(t, ws, remaining)
		if err != nil {
			t.Fatalf("TestAuthPublishDenied: read message failed: %v", err)
		}
		if msg.Type != signaling.TypeError {
			continue
		}
		var ep signaling.ErrorPayload
		if err := json.Unmarshal(msg.Payload, &ep); err != nil {
			continue
		}
		if ep.Code == "publish_denied" {
			return // success
		}
	}
	t.Errorf("TestAuthPublishDenied: did not receive publish_denied error within timeout")
}

// TestRoomManagementAPI verifies HTTP API for room create, list, get, and delete.
func TestRoomManagementAPI(t *testing.T) {
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	// Create a room via POST /api/rooms.
	createBody := `{"id":"managed-room-1"}`
	resp, err := http.Post(srvURL+"/api/rooms", "application/json", bytes.NewBufferString(createBody))
	if err != nil {
		t.Fatalf("TestRoomManagementAPI: POST /api/rooms: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("TestRoomManagementAPI: expected 201, got %d", resp.StatusCode)
	}
	var created room.RoomInfo
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatalf("TestRoomManagementAPI: decode create response: %v", err)
	}
	if created.ID != "managed-room-1" {
		t.Errorf("TestRoomManagementAPI: expected room ID %q, got %q", "managed-room-1", created.ID)
	}

	// List rooms via GET /api/rooms.
	resp2, err := http.Get(srvURL + "/api/rooms")
	if err != nil {
		t.Fatalf("TestRoomManagementAPI: GET /api/rooms: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("TestRoomManagementAPI: expected 200 for list, got %d", resp2.StatusCode)
	}
	var rooms []room.RoomInfo
	if err := json.NewDecoder(resp2.Body).Decode(&rooms); err != nil {
		t.Fatalf("TestRoomManagementAPI: decode list response: %v", err)
	}
	found := false
	for _, r := range rooms {
		if r.ID == "managed-room-1" {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("TestRoomManagementAPI: room %q not found in list", "managed-room-1")
	}

	// Get a single room via GET /api/rooms/{id}.
	resp3, err := http.Get(srvURL + "/api/rooms/managed-room-1")
	if err != nil {
		t.Fatalf("TestRoomManagementAPI: GET /api/rooms/managed-room-1: %v", err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != http.StatusOK {
		t.Fatalf("TestRoomManagementAPI: expected 200 for get, got %d", resp3.StatusCode)
	}
	var gotRoom room.RoomInfo
	if err := json.NewDecoder(resp3.Body).Decode(&gotRoom); err != nil {
		t.Fatalf("TestRoomManagementAPI: decode get response: %v", err)
	}
	if gotRoom.ID != "managed-room-1" {
		t.Errorf("TestRoomManagementAPI: expected room ID %q, got %q", "managed-room-1", gotRoom.ID)
	}

	// Delete the room via DELETE /api/rooms/{id}.
	req, _ := http.NewRequest(http.MethodDelete, srvURL+"/api/rooms/managed-room-1", nil)
	resp4, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("TestRoomManagementAPI: DELETE /api/rooms/managed-room-1: %v", err)
	}
	defer resp4.Body.Close()
	if resp4.StatusCode != http.StatusOK {
		t.Fatalf("TestRoomManagementAPI: expected 200 for delete, got %d", resp4.StatusCode)
	}

	// Confirm room is gone via GET.
	resp5, err := http.Get(srvURL + "/api/rooms/managed-room-1")
	if err != nil {
		t.Fatalf("TestRoomManagementAPI: GET after delete: %v", err)
	}
	defer resp5.Body.Close()
	if resp5.StatusCode != http.StatusNotFound {
		t.Errorf("TestRoomManagementAPI: expected 404 after delete, got %d", resp5.StatusCode)
	}
}

// TestNoAuthBackwardCompat verifies that join without a token succeeds when Auth.Enabled=false.
func TestNoAuthBackwardCompat(t *testing.T) {
	// Use the standard setupSFU which has Auth.Enabled=false.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	ws := wsConnect(t, srvURL)

	// Join without a token — should succeed.
	joinRoom(t, ws, "no-auth-room")

	// Publisher ICE connects — proves auth-less join succeeded.
	_, _, pubConnected := createPublisherPC(t, ws)
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestNoAuthBackwardCompat: ICE connection timed out — auth-less join may have failed")
	}
}
