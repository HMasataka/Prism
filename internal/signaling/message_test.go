package signaling_test

import (
	"encoding/json"
	"testing"

	"github.com/HMasataka/Prism/internal/signaling"
)

// TestSignalingMessage_MarshalUnmarshal verifies that SignalingMessage
// round-trips through JSON marshal/unmarshal correctly.
func TestSignalingMessage_MarshalUnmarshal(t *testing.T) {
	tests := []struct {
		name    string
		msgType string
		payload []byte
	}{
		{
			name:    "join type",
			msgType: signaling.TypeJoin,
			payload: []byte(`{"room_id":"room-123"}`),
		},
		{
			name:    "offer type",
			msgType: signaling.TypeOffer,
			payload: []byte(`{"sdp":"v=0","type":"offer","target":"publisher"}`),
		},
		{
			name:    "answer type",
			msgType: signaling.TypeAnswer,
			payload: []byte(`{"sdp":"v=0","type":"answer","target":"publisher"}`),
		},
		{
			name:    "candidate type",
			msgType: signaling.TypeCandidate,
			payload: []byte(`{"candidate":"candidate:...","sdp_mid":"0","sdp_mline_index":0,"target":"publisher"}`),
		},
		{
			name:    "error type",
			msgType: signaling.TypeError,
			payload: []byte(`{"code":"ERR_001","message":"something went wrong"}`),
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Given: a SignalingMessage with a known type and payload.
			original := signaling.SignalingMessage{
				Type:    tc.msgType,
				Payload: json.RawMessage(tc.payload),
			}

			// When: marshalled to JSON.
			data, err := json.Marshal(original)
			if err != nil {
				t.Fatalf("marshal failed: %v", err)
			}

			// Then: unmarshalling produces a structurally identical message.
			var got signaling.SignalingMessage
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if got.Type != original.Type {
				t.Errorf("Type: got %q, want %q", got.Type, original.Type)
			}
			if string(got.Payload) != string(original.Payload) {
				t.Errorf("Payload: got %s, want %s", got.Payload, original.Payload)
			}
		})
	}
}

// TestJoinPayload_MarshalUnmarshal verifies that JoinPayload round-trips
// through JSON correctly.
func TestJoinPayload_MarshalUnmarshal(t *testing.T) {
	// Given: a JoinPayload with a room ID.
	original := signaling.JoinPayload{RoomID: "room-abc"}

	// When: marshalled to JSON.
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	// Then: unmarshalling produces an identical payload.
	var got signaling.JoinPayload
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if got.RoomID != original.RoomID {
		t.Errorf("RoomID: got %q, want %q", got.RoomID, original.RoomID)
	}
}

// TestSDPPayload_MarshalUnmarshal verifies that SDPPayload round-trips through
// JSON correctly for both publisher and subscriber targets.
func TestSDPPayload_MarshalUnmarshal(t *testing.T) {
	tests := []struct {
		name   string
		target string
		sdpTyp string
	}{
		{"publisher offer", "publisher", "offer"},
		{"subscriber offer", "subscriber", "offer"},
		{"publisher answer", "publisher", "answer"},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Given: an SDPPayload.
			original := signaling.SDPPayload{
				SDP:    "v=0\r\n",
				Type:   tc.sdpTyp,
				Target: tc.target,
			}

			// When: marshalled to JSON.
			data, err := json.Marshal(original)
			if err != nil {
				t.Fatalf("marshal failed: %v", err)
			}

			// Then: unmarshalling produces an identical payload.
			var got signaling.SDPPayload
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("unmarshal failed: %v", err)
			}
			if got.SDP != original.SDP {
				t.Errorf("SDP: got %q, want %q", got.SDP, original.SDP)
			}
			if got.Type != original.Type {
				t.Errorf("Type: got %q, want %q", got.Type, original.Type)
			}
			if got.Target != original.Target {
				t.Errorf("Target: got %q, want %q", got.Target, original.Target)
			}
		})
	}
}

// TestCandidatePayload_MarshalUnmarshal verifies that CandidatePayload
// round-trips through JSON correctly.
func TestCandidatePayload_MarshalUnmarshal(t *testing.T) {
	// Given: a CandidatePayload.
	original := signaling.CandidatePayload{
		Candidate:     "candidate:1234567890 1 udp 2130706431 192.0.2.1 54321 typ host",
		SDPMid:        "0",
		SDPMLineIndex: 0,
		Target:        "publisher",
	}

	// When: marshalled to JSON.
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	// Then: unmarshalling produces an identical payload.
	var got signaling.CandidatePayload
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if got.Candidate != original.Candidate {
		t.Errorf("Candidate: got %q, want %q", got.Candidate, original.Candidate)
	}
	if got.SDPMid != original.SDPMid {
		t.Errorf("SDPMid: got %q, want %q", got.SDPMid, original.SDPMid)
	}
	if got.SDPMLineIndex != original.SDPMLineIndex {
		t.Errorf("SDPMLineIndex: got %d, want %d", got.SDPMLineIndex, original.SDPMLineIndex)
	}
	if got.Target != original.Target {
		t.Errorf("Target: got %q, want %q", got.Target, original.Target)
	}
}

// TestErrorPayload_MarshalUnmarshal verifies that ErrorPayload round-trips
// through JSON correctly.
func TestErrorPayload_MarshalUnmarshal(t *testing.T) {
	// Given: an ErrorPayload.
	original := signaling.ErrorPayload{
		Code:    "INTERNAL_ERROR",
		Message: "an unexpected error occurred",
	}

	// When: marshalled to JSON.
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}

	// Then: unmarshalling produces an identical payload.
	var got signaling.ErrorPayload
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if got.Code != original.Code {
		t.Errorf("Code: got %q, want %q", got.Code, original.Code)
	}
	if got.Message != original.Message {
		t.Errorf("Message: got %q, want %q", got.Message, original.Message)
	}
}
