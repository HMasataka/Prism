package e2e

import (
	"testing"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m,
		// pion/ice internal goroutines
		goleak.IgnoreTopFunction("github.com/pion/ice/v4.(*Agent).taskLoop"),
		goleak.IgnoreTopFunction("github.com/pion/ice/v4.(*Agent).startOnConnectionStateChangeRoutine.func1"),
		goleak.IgnoreTopFunction("github.com/pion/ice/v4.(*Agent).startConnectivityChecks.func2"),
		goleak.IgnoreTopFunction("github.com/pion/ice/v4.(*Agent).startConnectivityChecks.func1"),
		// pion/dtls internal goroutines
		goleak.IgnoreTopFunction("github.com/pion/dtls/v3.(*Conn).readLoop"),
		goleak.IgnoreTopFunction("github.com/pion/dtls/v3.(*Conn).writeLoop"),
		goleak.IgnoreTopFunction("github.com/pion/dtls/v3.(*handshaker).resumeHandshakeFromCache"),
		// pion/sctp internal goroutines
		goleak.IgnoreTopFunction("github.com/pion/sctp.(*Association).readLoop"),
		goleak.IgnoreTopFunction("github.com/pion/sctp.(*Association).writeLoop"),
		// pion/webrtc internal goroutines
		goleak.IgnoreTopFunction("github.com/pion/webrtc/v4.(*PeerConnection).startTransports.func1"),
		goleak.IgnoreTopFunction("github.com/pion/webrtc/v4.(*PeerConnection).startRTPSenders.func1"),
		// catch-all for any remaining pion background goroutines
		goleak.IgnoreAnyFunction("github.com/pion/"),
	)
}
