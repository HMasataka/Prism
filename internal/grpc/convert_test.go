package grpc

import (
	"encoding/json"
	"testing"

	signalingv1 "github.com/HMasataka/Prism/api/proto/signaling/v1"
	"github.com/HMasataka/Prism/internal/signaling"
)

func TestConvertToProtoResponse_Offer(t *testing.T) {
	payload, _ := json.Marshal(signaling.SDPPayload{SDP: "v=0", Type: "offer", Target: "publisher"})
	msg := signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: payload}

	resp, err := convertToProtoResponse(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sdp, ok := resp.Message.(*signalingv1.SignalingResponse_Sdp)
	if !ok {
		t.Fatalf("expected SDP message, got %T", resp.Message)
	}
	if sdp.Sdp.GetSdp() != "v=0" {
		t.Errorf("SDP mismatch: got %q", sdp.Sdp.GetSdp())
	}
	if sdp.Sdp.GetType() != "offer" {
		t.Errorf("type mismatch: got %q", sdp.Sdp.GetType())
	}
	if sdp.Sdp.GetTarget() != "publisher" {
		t.Errorf("target mismatch: got %q", sdp.Sdp.GetTarget())
	}
}

func TestConvertToProtoResponse_Answer(t *testing.T) {
	payload, _ := json.Marshal(signaling.SDPPayload{SDP: "v=0", Type: "answer", Target: "subscriber"})
	msg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: payload}

	resp, err := convertToProtoResponse(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	sdp, ok := resp.Message.(*signalingv1.SignalingResponse_Sdp)
	if !ok {
		t.Fatalf("expected SDP message, got %T", resp.Message)
	}
	if sdp.Sdp.GetType() != "answer" {
		t.Errorf("type mismatch: got %q", sdp.Sdp.GetType())
	}
}

func TestConvertToProtoResponse_Candidate(t *testing.T) {
	sdpMid := "audio"
	sdpMLineIndex := uint16(0)
	payload, _ := json.Marshal(signaling.CandidatePayload{
		Candidate:     "candidate:123",
		SDPMid:        sdpMid,
		SDPMLineIndex: sdpMLineIndex,
		Target:        "publisher",
	})
	msg := signaling.SignalingMessage{Type: signaling.TypeCandidate, Payload: payload}

	resp, err := convertToProtoResponse(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	cand, ok := resp.Message.(*signalingv1.SignalingResponse_Candidate)
	if !ok {
		t.Fatalf("expected Candidate message, got %T", resp.Message)
	}
	if cand.Candidate.GetCandidate() != "candidate:123" {
		t.Errorf("candidate mismatch: got %q", cand.Candidate.GetCandidate())
	}
	if cand.Candidate.GetSdpMid() != sdpMid {
		t.Errorf("sdpMid mismatch: got %q", cand.Candidate.GetSdpMid())
	}
	if cand.Candidate.GetSdpMlineIndex() != uint32(sdpMLineIndex) {
		t.Errorf("sdpMlineIndex mismatch: got %d", cand.Candidate.GetSdpMlineIndex())
	}
	if cand.Candidate.GetTarget() != "publisher" {
		t.Errorf("target mismatch: got %q", cand.Candidate.GetTarget())
	}
}

func TestConvertToProtoResponse_Error(t *testing.T) {
	payload, _ := json.Marshal(signaling.ErrorPayload{Code: "not_joined", Message: "must join first"})
	msg := signaling.SignalingMessage{Type: signaling.TypeError, Payload: payload}

	resp, err := convertToProtoResponse(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	errMsg, ok := resp.Message.(*signalingv1.SignalingResponse_Error)
	if !ok {
		t.Fatalf("expected Error message, got %T", resp.Message)
	}
	if errMsg.Error.GetCode() != "not_joined" {
		t.Errorf("code mismatch: got %q", errMsg.Error.GetCode())
	}
	if errMsg.Error.GetMessage() != "must join first" {
		t.Errorf("message mismatch: got %q", errMsg.Error.GetMessage())
	}
}

func TestConvertToProtoResponse_PeerJoined(t *testing.T) {
	payload, _ := json.Marshal(signaling.PeerEventPayload{PeerID: "peer-abc"})
	msg := signaling.SignalingMessage{Type: signaling.TypePeerJoined, Payload: payload}

	resp, err := convertToProtoResponse(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	peer, ok := resp.Message.(*signalingv1.SignalingResponse_Peer)
	if !ok {
		t.Fatalf("expected Peer message, got %T", resp.Message)
	}
	if peer.Peer.GetPeerId() != "peer-abc" {
		t.Errorf("peerID mismatch: got %q", peer.Peer.GetPeerId())
	}
	if peer.Peer.GetEventType() != signaling.TypePeerJoined {
		t.Errorf("eventType mismatch: got %q", peer.Peer.GetEventType())
	}
}

func TestConvertToProtoResponse_PeerLeft(t *testing.T) {
	payload, _ := json.Marshal(signaling.PeerEventPayload{PeerID: "peer-xyz"})
	msg := signaling.SignalingMessage{Type: signaling.TypePeerLeft, Payload: payload}

	resp, err := convertToProtoResponse(msg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	peer, ok := resp.Message.(*signalingv1.SignalingResponse_Peer)
	if !ok {
		t.Fatalf("expected Peer message, got %T", resp.Message)
	}
	if peer.Peer.GetPeerId() != "peer-xyz" {
		t.Errorf("peerID mismatch: got %q", peer.Peer.GetPeerId())
	}
	if peer.Peer.GetEventType() != signaling.TypePeerLeft {
		t.Errorf("eventType mismatch: got %q", peer.Peer.GetEventType())
	}
}

func TestConvertToProtoResponse_UnsupportedType(t *testing.T) {
	msg := signaling.SignalingMessage{Type: "unknown_type", Payload: []byte(`{}`)}
	_, err := convertToProtoResponse(msg)
	if err == nil {
		t.Fatal("expected error for unsupported type, got nil")
	}
}

func TestConvertToProtoResponse_InvalidPayload(t *testing.T) {
	msg := signaling.SignalingMessage{Type: signaling.TypeOffer, Payload: []byte(`not-json`)}
	_, err := convertToProtoResponse(msg)
	if err == nil {
		t.Fatal("expected error for invalid payload, got nil")
	}
}
