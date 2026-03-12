package grpc

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	signalingv1 "github.com/HMasataka/Prism/api/proto/signaling/v1"
	"github.com/HMasataka/Prism/internal/bwe"
	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/internal/track"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/pion/webrtc/v4"
)

// generateID generates a UUID v4 using crypto/rand.
func generateID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Signaling implements the bidirectional streaming RPC for WebRTC signaling.
func (s *GRPCServer) Signaling(stream signalingv1.SignalingService_SignalingServer) error {
	ctx := stream.Context()

	safeSend := newSafeSend(stream)
	sendMsg := newSendMsg(safeSend)

	sendError := func(code, message string) {
		payload, _ := json.Marshal(signaling.ErrorPayload{Code: code, Message: message})
		msg := signaling.SignalingMessage{Type: signaling.TypeError, Payload: payload}
		if err := sendMsg(msg); err != nil {
			slog.Warn("grpc: failed to send error message", "code", code, "error", err)
		}
	}

	var (
		peer        *room.Peer
		currentRoom *room.Room
		joined      bool
	)

	defer func() {
		if peer != nil && currentRoom != nil {
			currentRoom.RemovePeer(peer.ID)
			slog.Info("grpc stream ended, peer removed", "peerID", peer.ID)
		} else if peer != nil {
			peer.Close()
			slog.Info("grpc stream ended, peer closed", "peerID", peer.ID)
		}
	}()

	for {
		req, err := stream.Recv()
		if err != nil {
			slog.Debug("grpc stream recv ended", "error", err)
			return err
		}

		switch msg := req.Message.(type) {
		case *signalingv1.SignalingRequest_Join:
			if joined {
				slog.Warn("grpc: duplicate join ignored", "peerID", peer.ID)
				sendError("already_joined", "already joined a room")
				continue
			}

			joinReq := msg.Join
			roomID := joinReq.GetRoomId()

			canPublish := true
			if s.cfg.Auth.Enabled {
				claims, ok := ClaimsFromContext(ctx)
				if !ok {
					// Interceptor should have already rejected the stream; this is a safety net.
					return status.Error(codes.PermissionDenied, "missing authentication claims")
				}
				if claims.RoomID != roomID {
					slog.Warn("grpc: room_id mismatch", "claimsRoomID", claims.RoomID, "requestRoomID", roomID)
					return status.Error(codes.PermissionDenied, "token room_id does not match")
				}
				canPublish = claims.CanPublish
			}

			rm, err := s.roomManager.GetOrCreate(roomID)
			if err != nil {
				slog.Error("grpc: failed to get or create room", "roomID", roomID, "error", err)
				sendError("internal_error", "failed to get or create room")
				return status.Error(codes.Internal, "failed to get or create room")
			}
			currentRoom = rm

			peerID := generateID()
			peer = room.NewPeer(ctx, peerID)
			peer.CanPublish = canPublish
			peer.SendMessage = sendMsg

			pubPC, err := rm.CreatePublisherPC(peerID)
			if err != nil {
				slog.Error("grpc: failed to create publisher PC", "peerID", peerID, "error", err)
				sendError("internal_error", "failed to create publisher PC")
				return status.Error(codes.Internal, "failed to create publisher PC")
			}
			peer.PublisherPC = pubPC

			subPC, err := rm.CreateSubscriberPC(peerID)
			if err != nil {
				slog.Error("grpc: failed to create subscriber PC", "peerID", peerID, "error", err)
				sendError("internal_error", "failed to create subscriber PC")
				return status.Error(codes.Internal, "failed to create subscriber PC")
			}
			peer.SubscriberPC = subPC

			if err := rm.AddPeer(peer); err != nil {
				slog.Error("grpc: failed to add peer to room", "peerID", peerID, "error", err)
				sendError("internal_error", "failed to add peer")
				return status.Error(codes.Internal, "failed to add peer")
			}

			rm.SetupOnTrack(peer)
			rm.SetupOnDataChannel(peer)

			if err := rm.SubscribeExistingTracks(peer); err != nil {
				slog.Warn("grpc: SubscribeExistingTracks failed", "peerID", peerID, "error", err)
			}

			// Set OnICECandidate for Publisher PC.
			peer.PublisherPC.OnICECandidate(func(c *webrtc.ICECandidate) {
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
					Target:        "publisher",
				})
				m := signaling.SignalingMessage{Type: signaling.TypeCandidate, Payload: payload}
				if err := peer.SendMessage(m); err != nil {
					slog.Warn("grpc: failed to send publisher ICE candidate", "peerID", peerID, "error", err)
				}
			})

			// Set OnICECandidate for Subscriber PC.
			peer.SubscriberPC.OnICECandidate(func(c *webrtc.ICECandidate) {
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
					Target:        "subscriber",
				})
				m := signaling.SignalingMessage{Type: signaling.TypeCandidate, Payload: payload}
				if err := peer.SendMessage(m); err != nil {
					slog.Warn("grpc: failed to send subscriber ICE candidate", "peerID", peerID, "error", err)
				}
			})

			// disconnectTimer manages the cancellable disconnect timeout for a PC.
			disconnectTimer := func(pcLabel string) func(webrtc.PeerConnectionState) {
				var mu sync.Mutex
				var timer *time.Timer
				return func(state webrtc.PeerConnectionState) {
					slog.Info(pcLabel+" connection state changed", "peerID", peerID, "state", state)
					switch state {
					case webrtc.PeerConnectionStateDisconnected:
						mu.Lock()
						if timer == nil {
							timeout := s.cfg.Room.DisconnectTimeout
							timer = time.AfterFunc(timeout, func() {
								slog.Info(pcLabel+" disconnect timeout, cleaning up", "peerID", peerID)
								currentRoom.RemovePeer(peerID)
							})
						}
						mu.Unlock()
					case webrtc.PeerConnectionStateConnected:
						mu.Lock()
						if timer != nil {
							timer.Stop()
							timer = nil
						}
						mu.Unlock()
					case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
						mu.Lock()
						if timer != nil {
							timer.Stop()
							timer = nil
						}
						mu.Unlock()
						currentRoom.RemovePeer(peerID)
					}
				}
			}
			peer.PublisherPC.OnConnectionStateChange(disconnectTimer("publisher PC"))
			peer.SubscriberPC.OnConnectionStateChange(disconnectTimer("subscriber PC"))

			joined = true
			slog.Info("grpc: peer joined", "peerID", peerID, "roomID", roomID)

		case *signalingv1.SignalingRequest_Sdp:
			if !joined {
				sendError("not_joined", "must join a room before sending sdp")
				continue
			}

			sdpMsg := msg.Sdp
			sdpType := sdpMsg.GetType()
			target := sdpMsg.GetTarget()
			sdp := sdpMsg.GetSdp()

			var pc *webrtc.PeerConnection
			switch target {
			case "publisher":
				if sdpType == "offer" && !peer.CanPublish {
					slog.Warn("grpc: publish denied", "peerID", peer.ID)
					sendError("publish_denied", "peer is not allowed to publish")
					continue
				}
				pc = peer.PublisherPC
			case "subscriber":
				pc = peer.SubscriberPC
			default:
				sendError("invalid_target", "target must be publisher or subscriber")
				continue
			}

			switch sdpType {
			case "offer":
				if err := pc.SetRemoteDescription(webrtc.SessionDescription{
					Type: webrtc.SDPTypeOffer,
					SDP:  sdp,
				}); err != nil {
					slog.Error("grpc: failed to set remote description", "peerID", peer.ID, "target", target, "error", err)
					sendError("internal_error", "failed to set remote description")
					continue
				}

				answer, err := pc.CreateAnswer(nil)
				if err != nil {
					slog.Error("grpc: failed to create answer", "peerID", peer.ID, "target", target, "error", err)
					sendError("internal_error", "failed to create answer")
					continue
				}

				if err := pc.SetLocalDescription(answer); err != nil {
					slog.Error("grpc: failed to set local description", "peerID", peer.ID, "target", target, "error", err)
					sendError("internal_error", "failed to set local description")
					continue
				}

				answerPayload, _ := json.Marshal(signaling.SDPPayload{
					SDP:    answer.SDP,
					Type:   "answer",
					Target: target,
				})
				answerMsg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: answerPayload}
				if err := sendMsg(answerMsg); err != nil {
					slog.Error("grpc: failed to send answer", "peerID", peer.ID, "target", target, "error", err)
					return err
				}
				slog.Info("grpc: offer handled", "peerID", peer.ID, "target", target)

			case "answer":
				if err := pc.SetRemoteDescription(webrtc.SessionDescription{
					Type: webrtc.SDPTypeAnswer,
					SDP:  sdp,
				}); err != nil {
					slog.Error("grpc: failed to set remote description for answer", "peerID", peer.ID, "target", target, "error", err)
					sendError("internal_error", "failed to set remote description")
					continue
				}
				slog.Info("grpc: answer handled", "peerID", peer.ID, "target", target)

			default:
				sendError("invalid_sdp_type", fmt.Sprintf("unknown SDP type: %s", sdpType))
				continue
			}

		case *signalingv1.SignalingRequest_Candidate:
			if !joined {
				sendError("not_joined", "must join a room before sending candidate")
				continue
			}

			candidateMsg := msg.Candidate
			target := candidateMsg.GetTarget()

			var pc *webrtc.PeerConnection
			switch target {
			case "publisher":
				pc = peer.PublisherPC
			case "subscriber":
				pc = peer.SubscriberPC
			default:
				sendError("invalid_target", "target must be publisher or subscriber")
				continue
			}

			sdpMid := candidateMsg.GetSdpMid()
			sdpMLineIndex := uint16(candidateMsg.GetSdpMlineIndex())
			if err := pc.AddICECandidate(webrtc.ICECandidateInit{
				Candidate:     candidateMsg.GetCandidate(),
				SDPMid:        &sdpMid,
				SDPMLineIndex: &sdpMLineIndex,
			}); err != nil {
				slog.Error("grpc: failed to add ICE candidate", "peerID", peer.ID, "target", target, "error", err)
				sendError("internal_error", "failed to add ICE candidate")
				continue
			}
			slog.Debug("grpc: ICE candidate added", "peerID", peer.ID, "target", target)

		case *signalingv1.SignalingRequest_Layer:
			if !joined {
				sendError("not_joined", "must join a room before sending layer")
				continue
			}

			layerMsg := msg.Layer
			layer, err := track.ParseLayer(layerMsg.GetLayer())
			if err != nil {
				sendError("invalid_layer", err.Error())
				continue
			}
			if currentRoom != nil {
				if layer == track.LayerAuto {
					if err := currentRoom.SetLayerMode(layerMsg.GetTrackId(), bwe.ModeAuto); err != nil {
						slog.Warn("grpc: SetLayerMode auto failed", "trackID", layerMsg.GetTrackId(), "error", err)
					}
				} else {
					if err := currentRoom.SetLayerMode(layerMsg.GetTrackId(), bwe.ModeManual); err != nil {
						slog.Warn("grpc: SetLayerMode manual failed", "trackID", layerMsg.GetTrackId(), "error", err)
					}
					if err := currentRoom.SwitchLayer(layerMsg.GetTrackId(), layer); err != nil {
						slog.Warn("grpc: SwitchLayer failed", "trackID", layerMsg.GetTrackId(), "layer", layerMsg.GetLayer(), "error", err)
					}
				}
			}

		case *signalingv1.SignalingRequest_SvcLayer:
			if !joined {
				sendError("not_joined", "must join a room before sending svc_layer")
				continue
			}

			svcMsg := msg.SvcLayer
			maxSpatial := svcMsg.GetMaxSpatialLayer()
			maxTemporal := svcMsg.GetMaxTemporalLayer()
			if maxSpatial < 0 || maxSpatial > 3 {
				slog.Error("grpc: svc_layer: maxSpatialLayer out of range", "maxSpatialLayer", maxSpatial)
				sendError("invalid_layer", "maxSpatialLayer must be 0-3")
				continue
			}
			if maxTemporal < 0 || maxTemporal > 7 {
				slog.Error("grpc: svc_layer: maxTemporalLayer out of range", "maxTemporalLayer", maxTemporal)
				sendError("invalid_layer", "maxTemporalLayer must be 0-7")
				continue
			}
			if currentRoom != nil {
				if err := currentRoom.SetSVCTarget(svcMsg.GetTrackId(), uint8(maxSpatial), uint8(maxTemporal)); err != nil {
					slog.Warn("grpc: SetSVCTarget failed", "trackID", svcMsg.GetTrackId(), "error", err)
				}
			}

		default:
			slog.Warn("grpc: unknown message type in request")
			sendError("unknown_type", "unknown message type")
		}
	}
}
