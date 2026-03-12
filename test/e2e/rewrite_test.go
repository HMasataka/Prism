package e2e

import (
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TestSSRCRewrite verifies that:
//  1. The SSRC seen by the subscriber differs from the publisher's SSRC.
//  2. The SequenceNumbers of received packets are strictly consecutive
//     (prev + 1 == curr for each adjacent pair).
//
// Test matrix #2: SSRC rewrite + SeqNum continuity.
// Test matrix #10: SeqNum wrap-around is covered at the unit level in
// rewriter_test.go (TestRewriter_SeqNumWraparound); this test confirms
// end-to-end continuity, which is sufficient at the E2E layer.
func TestSSRCRewrite(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "rewrite-room"
	const numPackets = 10
	const pubSSRC = uint32(0xcafebabe)
	const receiveTimeout = 8 * time.Second

	// 2. Publisher: connect, join, exchange SDP. ICE runs in the background.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, pubTrack, pubConnected := createPublisherPC(t, pubWS)

	// 3. Subscriber: connect and join before ICE completes so the SFU includes
	//    this peer when OnTrack fires.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for the publisher ICE to connect before sending media.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSSRCRewrite: publisher ICE connection timed out")
	}

	// 5. Send warm-up packets so the SFU's OnTrack fires and it sends a
	//    subscriber offer to Peer B.
	warmup := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: 999,
			Timestamp:      47040,
			SSRC:           pubSSRC,
		},
		Payload: []byte{0xff, 0x00},
	}
	for i := 0; i < 5; i++ {
		raw, err := warmup.Marshal()
		if err != nil {
			t.Fatalf("TestSSRCRewrite: marshal warmup packet: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestSSRCRewrite: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 6. createSubscriberPC blocks until the SFU sends the subscriber offer,
	//    then completes the answer exchange.
	subPC, subConnected := createSubscriberPC(t, subWS)

	// 7. Register OnTrack BEFORE waiting for ICE so no packets are missed.
	type receivedPkt struct {
		ssrc   uint32
		seqNum uint16
	}
	received := make(chan receivedPkt, numPackets*2)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			var pkt rtp.Packet
			if err := pkt.Unmarshal(buf[:n]); err != nil {
				continue
			}
			select {
			case received <- receivedPkt{ssrc: pkt.Header.SSRC, seqNum: pkt.Header.SequenceNumber}:
			default:
			}
		}
	})

	// 8. Wait for the subscriber ICE to connect.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestSSRCRewrite: subscriber ICE connection timed out")
	}

	// 9. Send 10 numbered test RTP packets from the publisher.
	pkt := &rtp.Packet{
		Header: rtp.Header{
			Version:     2,
			PayloadType: 111,
			Timestamp:   96000,
			SSRC:        pubSSRC,
		},
		Payload: []byte{0x01, 0x02, 0x03, 0x04},
	}
	for i := 0; i < numPackets; i++ {
		pkt.Header.SequenceNumber = uint16(2000 + i)
		pkt.Header.Timestamp = uint32(96000 + i*960)
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatalf("TestSSRCRewrite: marshal RTP packet %d: %v", i, err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestSSRCRewrite: write packet %d: %v", i, err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 10. Collect received packets up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var pkts []receivedPkt
	for len(pkts) < numPackets {
		select {
		case p := <-received:
			pkts = append(pkts, p)
		case <-deadline.C:
			t.Logf("TestSSRCRewrite: timeout after receiving %d/%d packets", len(pkts), numPackets)
			goto verify
		}
	}

verify:
	if len(pkts) != numPackets {
		t.Errorf("TestSSRCRewrite: expected %d packets, got %d", numPackets, len(pkts))
		return
	}

	// 11. Verify SSRC rewrite: subscriber SSRC must differ from publisher SSRC.
	for i, p := range pkts {
		if p.ssrc == pubSSRC {
			t.Errorf("TestSSRCRewrite: packet %d: subscriber SSRC %d equals publisher SSRC %d (no rewrite)", i, p.ssrc, pubSSRC)
		}
	}

	// 12. Verify SeqNum continuity: each adjacent pair must satisfy prev+1 == curr.
	for i := 1; i < len(pkts); i++ {
		prev := pkts[i-1].seqNum
		curr := pkts[i].seqNum
		if curr != prev+1 {
			t.Errorf("TestSSRCRewrite: SeqNum gap between packet %d (%d) and packet %d (%d): expected difference 1",
				i-1, prev, i, curr)
		}
	}
}
