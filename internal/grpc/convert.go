package grpc

import (
	"encoding/json"
	"fmt"

	signalingv1 "github.com/HMasataka/Prism/api/proto/signaling/v1"
	"github.com/HMasataka/Prism/internal/signaling"
)

// convertToProtoResponse converts a signaling.SignalingMessage to a
// *signalingv1.SignalingResponse for sending over a gRPC stream.
// Supported types: offer, answer, candidate, error, peer_joined, peer_left.
func convertToProtoResponse(msg signaling.SignalingMessage) (*signalingv1.SignalingResponse, error) {
	switch msg.Type {
	case signaling.TypeOffer, signaling.TypeAnswer:
		var p signaling.SDPPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, fmt.Errorf("convertToProtoResponse: unmarshal SDP payload: %w", err)
		}
		return &signalingv1.SignalingResponse{
			Message: &signalingv1.SignalingResponse_Sdp{
				Sdp: &signalingv1.SDPMessage{
					Sdp:    p.SDP,
					Type:   p.Type,
					Target: p.Target,
				},
			},
		}, nil

	case signaling.TypeCandidate:
		var p signaling.CandidatePayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, fmt.Errorf("convertToProtoResponse: unmarshal candidate payload: %w", err)
		}
		return &signalingv1.SignalingResponse{
			Message: &signalingv1.SignalingResponse_Candidate{
				Candidate: &signalingv1.CandidateMessage{
					Candidate:     p.Candidate,
					SdpMid:        p.SDPMid,
					SdpMlineIndex: uint32(p.SDPMLineIndex),
					Target:        p.Target,
				},
			},
		}, nil

	case signaling.TypeError:
		var p signaling.ErrorPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, fmt.Errorf("convertToProtoResponse: unmarshal error payload: %w", err)
		}
		return &signalingv1.SignalingResponse{
			Message: &signalingv1.SignalingResponse_Error{
				Error: &signalingv1.ErrorMessage{
					Code:    p.Code,
					Message: p.Message,
				},
			},
		}, nil

	case signaling.TypePeerJoined, signaling.TypePeerLeft:
		var p signaling.PeerEventPayload
		if err := json.Unmarshal(msg.Payload, &p); err != nil {
			return nil, fmt.Errorf("convertToProtoResponse: unmarshal peer event payload: %w", err)
		}
		return &signalingv1.SignalingResponse{
			Message: &signalingv1.SignalingResponse_Peer{
				Peer: &signalingv1.PeerEvent{
					PeerId:    p.PeerID,
					EventType: msg.Type,
				},
			},
		}, nil

	default:
		return nil, fmt.Errorf("convertToProtoResponse: unsupported message type %q", msg.Type)
	}
}
