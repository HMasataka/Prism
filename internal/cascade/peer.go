package cascade

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	cascadev1 "github.com/HMasataka/Prism/api/proto/cascade/v1"
	"github.com/HMasataka/Prism/pkg/config"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

const sendChSize = 256

// CascadePeer manages a single gRPC bidirectional stream connection to a remote
// cascade node. It serialises writes via a buffered channel and fans out received
// messages to registered callbacks.
type CascadePeer struct {
	nodeAddr   string
	nodeID     string
	cfg        *config.CascadeConfig
	conn       *grpc.ClientConn
	stream     cascadev1.CascadeService_RelayClient
	lastHBRecv atomic.Int64
	ctx        context.Context
	cancel     context.CancelFunc
	sendCh     chan *cascadev1.CascadeMessage

	// Callbacks invoked from readLoop. All are optional (nil == no-op).
	OnRTPPacket     func(*cascadev1.RTPPacket)
	OnRTCPFeedback  func(*cascadev1.RTCPFeedback)
	OnRoomSync      func(*cascadev1.RoomSync)
	OnHeartbeat     func(*cascadev1.Heartbeat)
}

// NewCascadePeer creates a CascadePeer that will connect to nodeAddr using cfg.
func NewCascadePeer(nodeAddr string, cfg *config.CascadeConfig) *CascadePeer {
	ctx, cancel := context.WithCancel(context.Background())
	return &CascadePeer{
		nodeAddr: nodeAddr,
		cfg:      cfg,
		ctx:      ctx,
		cancel:   cancel,
		sendCh:   make(chan *cascadev1.CascadeMessage, sendChSize),
	}
}

// Connect dials the remote node and opens the Relay bidirectional stream.
// creds may be nil; when cfg.SharedSecret is non-empty, pass a CascadeCredentials.
func (p *CascadePeer) Connect(ctx context.Context, creds credentials.PerRPCCredentials) error {
	dialOpts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	}
	return p.ConnectWithOptions(ctx, creds, dialOpts...)
}

// ConnectWithOptions dials the remote node using the provided dial options and
// opens the Relay bidirectional stream. The perRPC creds parameter is ignored
// when opts already contain grpc.WithPerRPCCredentials; pass nil to skip.
func (p *CascadePeer) ConnectWithOptions(ctx context.Context, creds credentials.PerRPCCredentials, opts ...grpc.DialOption) error {
	dialOpts := opts
	if creds != nil {
		dialOpts = append(dialOpts, grpc.WithPerRPCCredentials(creds))
	}

	conn, err := grpc.NewClient(p.nodeAddr, dialOpts...)
	if err != nil {
		return err
	}

	client := cascadev1.NewCascadeServiceClient(conn)
	stream, err := client.Relay(p.ctx)
	if err != nil {
		conn.Close()
		return err
	}

	p.conn = conn
	p.stream = stream

	go p.readLoop(p.ctx)
	go p.writeLoop(p.ctx)

	return nil
}

// Ctx returns the peer's context. Useful in tests to pass to StartHeartbeat.
func (p *CascadePeer) Ctx() context.Context {
	return p.ctx
}

// Send enqueues msg for transmission. If sendCh is full the packet is dropped
// and a warning is logged to avoid blocking the caller.
func (p *CascadePeer) Send(msg *cascadev1.CascadeMessage) {
	select {
	case p.sendCh <- msg:
	default:
		slog.Warn("cascade peer: sendCh full, dropping message", "nodeAddr", p.nodeAddr)
	}
}

// readLoop receives messages from the remote node and dispatches them to the
// registered callbacks.
func (p *CascadePeer) readLoop(ctx context.Context) {
	for {
		msg, err := p.stream.Recv()
		if err != nil {
			select {
			case <-ctx.Done():
			default:
				slog.Warn("cascade peer: readLoop recv error", "nodeAddr", p.nodeAddr, "error", err)
			}
			return
		}

		switch payload := msg.Payload.(type) {
		case *cascadev1.CascadeMessage_RtpPacket:
			if p.OnRTPPacket != nil {
				p.OnRTPPacket(payload.RtpPacket)
			}
		case *cascadev1.CascadeMessage_RtcpFeedback:
			if p.OnRTCPFeedback != nil {
				p.OnRTCPFeedback(payload.RtcpFeedback)
			}
		case *cascadev1.CascadeMessage_RoomSync:
			if p.OnRoomSync != nil {
				p.OnRoomSync(payload.RoomSync)
			}
		case *cascadev1.CascadeMessage_Heartbeat:
			p.lastHBRecv.Store(time.Now().UnixNano())
			if p.OnHeartbeat != nil {
				p.OnHeartbeat(payload.Heartbeat)
			}
		default:
			slog.Warn("cascade peer: unknown message payload type", "nodeAddr", p.nodeAddr)
		}
	}
}

// writeLoop drains sendCh and calls stream.Send sequentially, providing the
// serialisation guarantee required by the gRPC client stream contract.
func (p *CascadePeer) writeLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-p.sendCh:
			if !ok {
				return
			}
			if err := p.stream.Send(msg); err != nil {
				select {
				case <-ctx.Done():
				default:
					slog.Warn("cascade peer: writeLoop send error", "nodeAddr", p.nodeAddr, "error", err)
				}
				return
			}
		}
	}
}

// SetNodeID sets the node ID that will be included in outbound Heartbeat messages.
func (p *CascadePeer) SetNodeID(nodeID string) {
	p.nodeID = nodeID
}

// StartHeartbeat launches a goroutine that sends a Heartbeat message to the
// remote node at the given interval. It stops when ctx is cancelled.
func (p *CascadePeer) StartHeartbeat(ctx context.Context, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				msg := &cascadev1.CascadeMessage{
					Payload: &cascadev1.CascadeMessage_Heartbeat{
						Heartbeat: &cascadev1.Heartbeat{
							NodeId:    p.nodeID,
							Timestamp: time.Now().UnixNano(),
						},
					},
				}
				p.Send(msg)
			}
		}
	}()
}

// Close cancels the peer context and closes the underlying gRPC connection.
func (p *CascadePeer) Close() {
	p.cancel()
	if p.conn != nil {
		p.conn.Close()
	}
}
