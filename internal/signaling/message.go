package signaling

import "encoding/json"

const (
	TypeJoin       = "join"
	TypeJoinResponse = "join_response"
	TypeOffer      = "offer"
	TypeAnswer     = "answer"
	TypeCandidate  = "candidate"
	TypeError      = "error"
	TypePeerJoined = "peer_joined"
	TypePeerLeft   = "peer_left"
	TypeLayer      = "layer"
	TypeSVCLayer          = "svc_layer"
	TypeRecordingStarted  = "recording_started"
	TypeRecordingStopped  = "recording_stopped"
)

// PeerEventPayload is sent when a peer joins or leaves a room.
type PeerEventPayload struct {
	PeerID string `json:"peer_id"`
}

// SignalingMessage is the top-level envelope exchanged over WebSocket.
type SignalingMessage struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// JoinPayload is sent when a client joins a room.
type JoinPayload struct {
	RoomID string `json:"room_id"`
	Token  string `json:"token,omitempty"`
}

// SDPPayload carries an SDP offer or answer.
// Target must be "publisher" or "subscriber".
type SDPPayload struct {
	SDP    string `json:"sdp"`
	Type   string `json:"type"`
	Target string `json:"target"`
}

// CandidatePayload carries an ICE candidate.
// Target must be "publisher" or "subscriber".
type CandidatePayload struct {
	Candidate     string `json:"candidate"`
	SDPMid        string `json:"sdp_mid"`
	SDPMLineIndex uint16 `json:"sdp_mline_index"`
	Target        string `json:"target"`
}

// ErrorPayload is sent when an error occurs.
type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// LayerPayload is sent by a client to switch the simulcast layer for a track.
type LayerPayload struct {
	TrackID string `json:"track_id"`
	Layer   string `json:"layer"` // "low", "mid", "high", "auto"
}

// SVCLayerPayload is sent by a client to set the SVC layer target for a SVC-capable track (VP9 or AV1).
type SVCLayerPayload struct {
	TrackID          string `json:"track_id"`
	MaxSpatialLayer  int    `json:"max_spatial_layer"`
	MaxTemporalLayer int    `json:"max_temporal_layer"`
}

// RecordingEventPayload is sent when a recording starts or stops in a room.
type RecordingEventPayload struct {
	RoomID string `json:"room_id"`
	Reason string `json:"reason,omitempty"`
}

// ICEServerPayload describes a single ICE (STUN/TURN) server configuration.
type ICEServerPayload struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// JoinResponsePayload is sent by the server in response to a join request,
// providing the assigned peer ID and ICE server configuration.
type JoinResponsePayload struct {
	PeerID     string             `json:"peer_id"`
	ICEServers []ICEServerPayload `json:"ice_servers"`
}
