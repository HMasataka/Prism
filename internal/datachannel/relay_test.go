package datachannel

import (
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

// dcPair holds both ends of a connected DataChannel pair.
// Calling Send/SendText on local delivers to remote.OnMessage, and vice-versa.
type dcPair struct {
	local  *webrtc.DataChannel // the DC we call Send on (registered in Relay)
	remote *webrtc.DataChannel // the DC whose OnMessage fires when local.Send is called
}

// newConnectedDCPair creates a pair of connected PeerConnections and returns
// the two DataChannels for the given label. Both DCs are open when this
// function returns.
func newConnectedDCPair(t *testing.T, label string) dcPair {
	t.Helper()

	api := webrtc.NewAPI()
	cfg := webrtc.Configuration{}

	pcA, err := api.NewPeerConnection(cfg)
	if err != nil {
		t.Fatalf("NewPeerConnection A: %v", err)
	}
	t.Cleanup(func() { _ = pcA.Close() })

	pcB, err := api.NewPeerConnection(cfg)
	if err != nil {
		t.Fatalf("NewPeerConnection B: %v", err)
	}
	t.Cleanup(func() { _ = pcB.Close() })

	// pcA creates the DataChannel (drives SCTP negotiation).
	dcA, err := pcA.CreateDataChannel(label, nil)
	if err != nil {
		t.Fatalf("CreateDataChannel: %v", err)
	}

	var dcB *webrtc.DataChannel
	var once sync.Once
	dcBReady := make(chan struct{})
	pcB.OnDataChannel(func(dc *webrtc.DataChannel) {
		once.Do(func() {
			dcB = dc
			close(dcBReady)
		})
	})

	// Offer/answer with ICE gathering.
	offer, err := pcA.CreateOffer(nil)
	if err != nil {
		t.Fatalf("CreateOffer: %v", err)
	}
	if err = pcA.SetLocalDescription(offer); err != nil {
		t.Fatalf("SetLocalDescription (A): %v", err)
	}
	<-webrtc.GatheringCompletePromise(pcA)

	if err = pcB.SetRemoteDescription(*pcA.LocalDescription()); err != nil {
		t.Fatalf("SetRemoteDescription (B): %v", err)
	}
	answer, err := pcB.CreateAnswer(nil)
	if err != nil {
		t.Fatalf("CreateAnswer: %v", err)
	}
	if err = pcB.SetLocalDescription(answer); err != nil {
		t.Fatalf("SetLocalDescription (B): %v", err)
	}
	<-webrtc.GatheringCompletePromise(pcB)

	if err = pcA.SetRemoteDescription(*pcB.LocalDescription()); err != nil {
		t.Fatalf("SetRemoteDescription (A): %v", err)
	}

	// Wait for dcB to appear.
	select {
	case <-dcBReady:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for OnDataChannel on pcB")
	}

	// Wait for both DCs to open.
	openDone := make(chan struct{}, 2)
	dcA.OnOpen(func() { openDone <- struct{}{} })
	dcB.OnOpen(func() { openDone <- struct{}{} })

	for i := 0; i < 2; i++ {
		select {
		case <-openDone:
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for DataChannel Open")
		}
	}

	// dcA.Send → arrives at dcB.OnMessage
	return dcPair{local: dcA, remote: dcB}
}

// TestBroadcastExcludesSender verifies that the sender does not receive its
// own broadcast message.
func TestBroadcastExcludesSender(t *testing.T) {
	relay := NewRelay(nil)

	pair := newConnectedDCPair(t, "chat")

	// Register the local DC under "sender". Relay will call Send on it,
	// which delivers to pair.remote. But the sender itself is excluded, so
	// nothing should be sent at all.
	relay.RegisterSubscriberChannel("sender", "chat", pair.local)

	received := make(chan string, 1)
	pair.remote.OnMessage(func(msg webrtc.DataChannelMessage) {
		received <- string(msg.Data)
	})

	// Broadcast as "sender" — the only registered peer is "sender" itself,
	// so it must be excluded and nothing is delivered.
	relay.Broadcast("sender", "chat", webrtc.DataChannelMessage{
		IsString: true,
		Data:     []byte("should not arrive"),
	})

	select {
	case msg := <-received:
		t.Errorf("sender received its own message: %q", msg)
	case <-time.After(300 * time.Millisecond):
		// Correct: no message received.
	}
}

// TestBroadcastLabelIsolation verifies that a message sent on label "chat"
// does not reach a DataChannel registered under label "control".
func TestBroadcastLabelIsolation(t *testing.T) {
	relay := NewRelay(nil)

	chatPair := newConnectedDCPair(t, "chat")
	controlPair := newConnectedDCPair(t, "control")

	// Register both DCs under the same subscriber peer.
	relay.RegisterSubscriberChannel("subscriber", "chat", chatPair.local)
	relay.RegisterSubscriberChannel("subscriber", "control", controlPair.local)

	chatReceived := make(chan string, 1)
	chatPair.remote.OnMessage(func(msg webrtc.DataChannelMessage) {
		chatReceived <- string(msg.Data)
	})

	controlReceived := make(chan string, 1)
	controlPair.remote.OnMessage(func(msg webrtc.DataChannelMessage) {
		controlReceived <- string(msg.Data)
	})

	relay.Broadcast("publisher", "chat", webrtc.DataChannelMessage{
		IsString: true,
		Data:     []byte("hello chat"),
	})

	// chat DC should receive the message.
	select {
	case msg := <-chatReceived:
		if msg != "hello chat" {
			t.Errorf("unexpected chat message: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Error("timeout: chat DC did not receive message")
	}

	// control DC must NOT receive the message.
	select {
	case msg := <-controlReceived:
		t.Errorf("control DC unexpectedly received message: %q", msg)
	case <-time.After(300 * time.Millisecond):
		// Correct.
	}
}

// TestRemovePeer verifies that after RemovePeer, Broadcast does not deliver
// messages to the removed peer.
func TestRemovePeer(t *testing.T) {
	relay := NewRelay(nil)

	removedPair := newConnectedDCPair(t, "chat")
	remainingPair := newConnectedDCPair(t, "chat")

	relay.RegisterSubscriberChannel("removed-peer", "chat", removedPair.local)
	relay.RegisterSubscriberChannel("remaining-peer", "chat", remainingPair.local)

	removedReceived := make(chan string, 1)
	removedPair.remote.OnMessage(func(msg webrtc.DataChannelMessage) {
		removedReceived <- string(msg.Data)
	})

	remainingReceived := make(chan string, 1)
	remainingPair.remote.OnMessage(func(msg webrtc.DataChannelMessage) {
		remainingReceived <- string(msg.Data)
	})

	relay.RemovePeer("removed-peer")

	relay.Broadcast("sender", "chat", webrtc.DataChannelMessage{
		IsString: true,
		Data:     []byte("after remove"),
	})

	// remaining-peer must receive.
	select {
	case msg := <-remainingReceived:
		if msg != "after remove" {
			t.Errorf("unexpected message on remaining DC: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Error("timeout: remaining DC did not receive message")
	}

	// removed-peer must NOT receive.
	select {
	case msg := <-removedReceived:
		t.Errorf("removed peer unexpectedly received message: %q", msg)
	case <-time.After(300 * time.Millisecond):
		// Correct.
	}
}

// TestActiveLabels verifies AddActiveLabel and ActiveLabels.
func TestActiveLabels(t *testing.T) {
	relay := NewRelay(nil)

	if labels := relay.ActiveLabels(); len(labels) != 0 {
		t.Errorf("expected empty labels, got %v", labels)
	}

	relay.AddActiveLabel("chat")
	relay.AddActiveLabel("control")
	relay.AddActiveLabel("chat") // duplicate — no-op

	labels := relay.ActiveLabels()
	if len(labels) != 2 {
		t.Errorf("expected 2 labels, got %d: %v", len(labels), labels)
	}
	// ActiveLabels returns sorted output.
	if labels[0] != "chat" || labels[1] != "control" {
		t.Errorf("unexpected label order: %v", labels)
	}
}

// TestAllowAllFilter verifies that AllowAll always returns true.
func TestAllowAllFilter(t *testing.T) {
	cases := []string{"", "chat", "control", "a", "very-long-label-name"}
	for _, label := range cases {
		if !AllowAll(label) {
			t.Errorf("AllowAll(%q) returned false, want true", label)
		}
	}
}
