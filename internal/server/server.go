package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/HMasataka/Prism/internal/auth"
	"github.com/HMasataka/Prism/internal/bwe"
	"github.com/HMasataka/Prism/internal/room"
	"github.com/HMasataka/Prism/internal/signaling"
	"github.com/HMasataka/Prism/internal/track"
	"github.com/HMasataka/Prism/pkg/config"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/pion/turn/v4"
	"github.com/pion/webrtc/v4"
)

// Server holds the HTTP server, config, and room manager.
type Server struct {
	cfg         *config.ServerConfig
	roomManager *room.RoomManager
	httpServer  *http.Server
	verifier    auth.Verifier
}

// NewServer creates a Server with the given configuration and room manager.
func NewServer(cfg *config.ServerConfig, rm *room.RoomManager) *Server {
	s := &Server{
		cfg:         cfg,
		roomManager: rm,
	}
	if cfg.Auth.Enabled {
		s.verifier = auth.NewJWTVerifier(cfg.Auth.Secret)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", s.handleWebSocket)
	mux.Handle("/web/", http.StripPrefix("/web/", http.FileServer(http.FS(os.DirFS("web")))))
	mux.HandleFunc("POST /api/rooms", s.handleCreateRoom)
	mux.HandleFunc("GET /api/rooms", s.handleListRooms)
	mux.HandleFunc("GET /api/rooms/{id}", s.handleGetRoom)
	mux.HandleFunc("DELETE /api/rooms/{id}", s.handleDeleteRoom)
	s.registerRecordingRoutes(mux)
	s.httpServer = &http.Server{
		Addr:    cfg.Addr,
		Handler: mux,
	}
	return s
}

// Start begins listening and serving HTTP requests. It shuts down gracefully
// when ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		slog.Info("server starting", "addr", s.cfg.Addr)
		if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		slog.Info("server shutting down")
		return s.httpServer.Shutdown(shutdownCtx)
	}
}

// Handler returns the HTTP handler used by the server.
func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

// generateID generates a UUID v4 using crypto/rand.
func generateID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// buildICEServerPayload builds the list of ICE servers to distribute to a peer.
// It converts the static ICE servers from config and, if TURN REST credentials are
// configured, generates a time-limited TURN credential for the given participantID.
func (s *Server) buildICEServerPayload(participantID string) []signaling.ICEServerPayload {
	servers := make([]signaling.ICEServerPayload, 0, len(s.cfg.ICEServers)+1)
	for _, ice := range s.cfg.ICEServers {
		servers = append(servers, signaling.ICEServerPayload{
			URLs:       ice.URLs,
			Username:   ice.Username,
			Credential: ice.Credential,
		})
	}
	if s.cfg.TURN.AuthSecret != "" && s.cfg.TURN.URL != "" {
		username, password, err := turn.GenerateLongTermTURNRESTCredentials(s.cfg.TURN.AuthSecret, participantID, s.cfg.TURN.CredentialTTL)
		if err != nil {
			slog.Warn("failed to generate TURN credentials", "peerID", participantID, "error", err)
		} else {
			servers = append(servers, signaling.ICEServerPayload{
				URLs:       []string{s.cfg.TURN.URL},
				Username:   username,
				Credential: password,
			})
		}
	}
	return servers
}

// requireAuth wraps an HTTP handler with JWT token authentication using the Bearer scheme.
// If authentication fails, it returns 401 Unauthorized without calling next.
func (s *Server) requireAuth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		token := strings.TrimPrefix(authHeader, "Bearer ")
		if token == "" || token == authHeader {
			jsonError(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if _, err := s.verifier.Verify(token); err != nil {
			slog.Warn("requireAuth: token verification failed", "error", err)
			jsonError(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	})
}

// sendError sends an error SignalingMessage to the client.
func sendError(ctx context.Context, conn *websocket.Conn, code, message string) {
	payload, _ := json.Marshal(signaling.ErrorPayload{Code: code, Message: message})
	msg := signaling.SignalingMessage{Type: signaling.TypeError, Payload: payload}
	if err := wsjson.Write(ctx, conn, msg); err != nil {
		slog.Warn("failed to send error message", "code", code, "error", err)
	}
}

// handleWebSocket handles a single WebSocket connection lifecycle.
func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	wsConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: s.cfg.AllowedOrigins,
	})
	if err != nil {
		slog.Error("websocket accept failed", "error", err)
		return
	}
	slog.Info("websocket connection established", "remote", r.RemoteAddr)

	ctx := r.Context()

	var (
		peer        *room.Peer
		currentRoom *room.Room
		joined      bool
	)

	defer func() {
		if peer != nil && currentRoom != nil {
			// RemovePeer calls peer.Close() internally and cleans up routers.
			currentRoom.RemovePeer(peer.ID)
			slog.Info("websocket disconnected, peer removed", "peerID", peer.ID)
		} else if peer != nil {
			peer.Close()
			slog.Info("websocket disconnected, peer closed", "peerID", peer.ID)
		}
		wsConn.CloseNow()
	}()

	for {
		var msg signaling.SignalingMessage
		if err := wsjson.Read(ctx, wsConn, &msg); err != nil {
			// Read error typically means the connection was closed.
			slog.Debug("websocket read ended", "error", err)
			return
		}

		switch msg.Type {
		case signaling.TypeJoin:
			if joined {
				slog.Warn("duplicate join ignored", "peerID", peer.ID)
				sendError(ctx, wsConn, "already_joined", "already joined a room")
				continue
			}

			var payload signaling.JoinPayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				slog.Warn("invalid join payload", "error", err)
				sendError(ctx, wsConn, "invalid_payload", "invalid join payload")
				continue
			}

			canPublish := true
			if s.verifier != nil {
				claims, err := s.verifier.Verify(payload.Token)
				if err != nil {
					slog.Warn("authentication failed", "error", err)
					sendError(ctx, wsConn, "authentication_failed", "invalid or missing token")
					wsConn.Close(websocket.StatusPolicyViolation, "authentication failed")
					return
				}
				if claims.RoomID != payload.RoomID {
					slog.Warn("room_id mismatch", "claimsRoomID", claims.RoomID, "payloadRoomID", payload.RoomID)
					sendError(ctx, wsConn, "authentication_failed", "token room_id does not match")
					wsConn.Close(websocket.StatusPolicyViolation, "authentication failed")
					return
				}
				canPublish = claims.CanPublish
			}

			rm, err := s.roomManager.GetOrCreate(payload.RoomID)
			if err != nil {
				slog.Error("failed to get or create room", "roomID", payload.RoomID, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to get or create room")
				return
			}
			currentRoom = rm

			peerID := generateID()
			peer = room.NewPeer(ctx, peerID)
			peer.CanPublish = canPublish
			peer.SendMessage = func(m signaling.SignalingMessage) error {
				return wsjson.Write(peer.Context(), wsConn, m)
			}

			pubPC, err := rm.CreatePublisherPC(peerID)
			if err != nil {
				slog.Error("failed to create publisher PC", "peerID", peerID, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to create publisher PC")
				return
			}
			peer.PublisherPC = pubPC

			subPC, err := rm.CreateSubscriberPC(peerID)
			if err != nil {
				slog.Error("failed to create subscriber PC", "peerID", peerID, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to create subscriber PC")
				return
			}
			peer.SubscriberPC = subPC

			if err := rm.AddPeer(peer); err != nil {
				slog.Error("failed to add peer to room", "peerID", peerID, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to add peer")
				return
			}

			rm.SetupOnTrack(peer)
			rm.SetupOnDataChannel(peer)

			if err := rm.SubscribeExistingTracks(peer); err != nil {
				slog.Warn("SubscribeExistingTracks failed", "peerID", peerID, "error", err)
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
				if err := wsjson.Write(ctx, wsConn, m); err != nil {
					slog.Warn("failed to send publisher ICE candidate", "peerID", peerID, "error", err)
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
				if err := wsjson.Write(ctx, wsConn, m); err != nil {
					slog.Warn("failed to send subscriber ICE candidate", "peerID", peerID, "error", err)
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

			joinRespPayload, _ := json.Marshal(signaling.JoinResponsePayload{
				PeerID:     peerID,
				ICEServers: s.buildICEServerPayload(peerID),
			})
			joinRespMsg := signaling.SignalingMessage{Type: signaling.TypeJoinResponse, Payload: joinRespPayload}
			if err := wsjson.Write(ctx, wsConn, joinRespMsg); err != nil {
				slog.Error("failed to send join_response", "peerID", peerID, "error", err)
				return
			}

			joined = true
			slog.Info("peer joined", "peerID", peerID, "roomID", payload.RoomID)

		case signaling.TypeOffer:
			if !joined {
				sendError(ctx, wsConn, "not_joined", "must join a room before sending offer")
				continue
			}

			var payload signaling.SDPPayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				slog.Warn("invalid offer payload", "error", err)
				sendError(ctx, wsConn, "invalid_payload", "invalid offer payload")
				continue
			}

			var pc *webrtc.PeerConnection
			switch payload.Target {
			case "publisher":
				if !peer.CanPublish {
					slog.Warn("publish denied", "peerID", peer.ID)
					sendError(ctx, wsConn, "publish_denied", "peer is not allowed to publish")
					continue
				}
				pc = peer.PublisherPC
			case "subscriber":
				pc = peer.SubscriberPC
			default:
				sendError(ctx, wsConn, "invalid_target", "target must be publisher or subscriber")
				continue
			}

			// pion/webrtc v4 の SetRemoteDescription/CreateAnswer/SetLocalDescription は
			// context.Context を受け取らない同期メソッドのため、タイムアウトによる中断はできない。
			// WebSocket の ctx が親コンテキストとして接続切断時のキャンセルを担保する。
			if err := pc.SetRemoteDescription(webrtc.SessionDescription{
				Type: webrtc.SDPTypeOffer,
				SDP:  payload.SDP,
			}); err != nil {
				slog.Error("failed to set remote description", "peerID", peer.ID, "target", payload.Target, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to set remote description")
				continue
			}

			answer, err := pc.CreateAnswer(nil)
			if err != nil {
				slog.Error("failed to create answer", "peerID", peer.ID, "target", payload.Target, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to create answer")
				continue
			}

			if err := pc.SetLocalDescription(answer); err != nil {
				slog.Error("failed to set local description", "peerID", peer.ID, "target", payload.Target, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to set local description")
				continue
			}

			answerPayload, _ := json.Marshal(signaling.SDPPayload{
				SDP:    answer.SDP,
				Type:   "answer",
				Target: payload.Target,
			})
			answerMsg := signaling.SignalingMessage{Type: signaling.TypeAnswer, Payload: answerPayload}
			if err := wsjson.Write(ctx, wsConn, answerMsg); err != nil {
				slog.Error("failed to send answer", "peerID", peer.ID, "target", payload.Target, "error", err)
				return
			}
			slog.Info("offer handled", "peerID", peer.ID, "target", payload.Target)

		case signaling.TypeAnswer:
			if !joined {
				sendError(ctx, wsConn, "not_joined", "must join a room before sending answer")
				continue
			}

			var payload signaling.SDPPayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				slog.Warn("invalid answer payload", "error", err)
				sendError(ctx, wsConn, "invalid_payload", "invalid answer payload")
				continue
			}

			var pc *webrtc.PeerConnection
			switch payload.Target {
			case "publisher":
				pc = peer.PublisherPC
			case "subscriber":
				pc = peer.SubscriberPC
			default:
				sendError(ctx, wsConn, "invalid_target", "target must be publisher or subscriber")
				continue
			}

			if err := pc.SetRemoteDescription(webrtc.SessionDescription{
				Type: webrtc.SDPTypeAnswer,
				SDP:  payload.SDP,
			}); err != nil {
				slog.Error("failed to set remote description for answer", "peerID", peer.ID, "target", payload.Target, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to set remote description")
				continue
			}
			slog.Info("answer handled", "peerID", peer.ID, "target", payload.Target)

		case signaling.TypeCandidate:
			if !joined {
				sendError(ctx, wsConn, "not_joined", "must join a room before sending candidate")
				continue
			}

			var payload signaling.CandidatePayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				slog.Warn("invalid candidate payload", "error", err)
				sendError(ctx, wsConn, "invalid_payload", "invalid candidate payload")
				continue
			}

			var pc *webrtc.PeerConnection
			switch payload.Target {
			case "publisher":
				pc = peer.PublisherPC
			case "subscriber":
				pc = peer.SubscriberPC
			default:
				sendError(ctx, wsConn, "invalid_target", "target must be publisher or subscriber")
				continue
			}

			sdpMid := payload.SDPMid
			sdpMLineIndex := payload.SDPMLineIndex
			if err := pc.AddICECandidate(webrtc.ICECandidateInit{
				Candidate:     payload.Candidate,
				SDPMid:        &sdpMid,
				SDPMLineIndex: &sdpMLineIndex,
			}); err != nil {
				slog.Error("failed to add ICE candidate", "peerID", peer.ID, "target", payload.Target, "error", err)
				sendError(ctx, wsConn, "internal_error", "failed to add ICE candidate")
				continue
			}
			slog.Debug("ICE candidate added", "peerID", peer.ID, "target", payload.Target)

		case signaling.TypeLayer:
			if !joined {
				sendError(ctx, wsConn, "not_joined", "must join a room before sending layer")
				continue
			}

			var payload signaling.LayerPayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				sendError(ctx, wsConn, "invalid_payload", "invalid layer payload")
				continue
			}
			layer, err := track.ParseLayer(payload.Layer)
			if err != nil {
				sendError(ctx, wsConn, "invalid_layer", err.Error())
				continue
			}
			if currentRoom != nil {
				if layer == track.LayerAuto {
					if err := currentRoom.SetLayerMode(payload.TrackID, bwe.ModeAuto); err != nil {
						slog.Warn("SetLayerMode auto failed", "trackID", payload.TrackID, "error", err)
					}
				} else {
					if err := currentRoom.SetLayerMode(payload.TrackID, bwe.ModeManual); err != nil {
						slog.Warn("SetLayerMode manual failed", "trackID", payload.TrackID, "error", err)
					}
					if err := currentRoom.SwitchLayer(payload.TrackID, layer); err != nil {
						slog.Warn("SwitchLayer failed", "trackID", payload.TrackID, "layer", payload.Layer, "error", err)
					}
				}
			}

		case signaling.TypeSVCLayer:
			if !joined {
				sendError(ctx, wsConn, "not_joined", "must join a room before sending svc_layer")
				continue
			}

			var payload signaling.SVCLayerPayload
			if err := json.Unmarshal(msg.Payload, &payload); err != nil {
				sendError(ctx, wsConn, "invalid_payload", "invalid svc_layer payload")
				continue
			}
			if payload.MaxSpatialLayer < 0 || payload.MaxSpatialLayer > 3 {
				slog.Error("svc_layer: maxSpatialLayer out of range", "maxSpatialLayer", payload.MaxSpatialLayer)
				sendError(ctx, wsConn, "invalid_layer", "maxSpatialLayer must be 0-3")
				continue
			}
			if payload.MaxTemporalLayer < 0 || payload.MaxTemporalLayer > 7 {
				slog.Error("svc_layer: maxTemporalLayer out of range", "maxTemporalLayer", payload.MaxTemporalLayer)
				sendError(ctx, wsConn, "invalid_layer", "maxTemporalLayer must be 0-7")
				continue
			}
			if currentRoom != nil {
				if err := currentRoom.SetSVCTarget(payload.TrackID, uint8(payload.MaxSpatialLayer), uint8(payload.MaxTemporalLayer)); err != nil {
					slog.Warn("SetSVCTarget failed", "trackID", payload.TrackID, "error", err)
				}
			}

		default:
			slog.Warn("unknown message type", "type", msg.Type)
			sendError(ctx, wsConn, "unknown_type", fmt.Sprintf("unknown message type: %s", msg.Type))
		}
	}
}
