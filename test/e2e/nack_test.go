package e2e

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TestNACKDoesNotDisrupt verifies that normal RTP forwarding continues correctly
// even when the SFU's NACK buffer and retransmission path are active. This test
// uses the same flow as TestBasicForward but with 20 consecutive packets to
// confirm that buffering for potential NACK retransmission does not affect
// throughput or corrupt payloads.
//
// Approach A: rather than simulating packet loss, we verify the SFU does not
// crash or degrade forwarding when NACK infrastructure is in the path.
func TestNACKDoesNotDisrupt(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "nack-test-room"
	const numPackets = 20
	const receiveTimeout = 10 * time.Second

	// 2. Publisher (Peer A): connect, join, do SDP exchange.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, pubTrack, pubConnected := createPublisherPC(t, pubWS)

	// 3. Subscriber (Peer B): connect and join before ICE connects.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for the publisher's ICE to connect.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestNACKDoesNotDisrupt: publisher ICE connection timed out")
	}

	// 5. Send warm-up packets so SFU's OnTrack fires and subscriber offer is sent.
	warmup := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: 999,
			Timestamp:      47040,
			SSRC:           0xcafebabe,
		},
		Payload: []byte{0xff, 0x00},
	}
	for i := 0; i < 5; i++ {
		raw, err := warmup.Marshal()
		if err != nil {
			t.Fatalf("TestNACKDoesNotDisrupt: marshal warmup: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestNACKDoesNotDisrupt: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 6. Complete subscriber SDP exchange.
	subPC, subConnected := createSubscriberPC(t, subWS)

	// 7. Register OnTrack before waiting for ICE.
	received := make(chan []byte, numPackets*2)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			select {
			case received <- pkt:
			default:
			}
		}
	})

	// 8. Wait for subscriber ICE.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestNACKDoesNotDisrupt: subscriber ICE connection timed out")
	}

	// 9. Send 20 test packets in sequence. Consecutive sequence numbers exercise
	//    the NACK buffer's bookkeeping without triggering actual retransmissions.
	sentPayloads := make([][]byte, numPackets)
	for i := 0; i < numPackets; i++ {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    111,
				SequenceNumber: uint16(3000 + i),
				Timestamp:      uint32(144000 + i*960),
				SSRC:           0xcafebabe,
			},
			Payload: []byte{byte(i), 0x0a, 0x0c, 0x00},
		}
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatalf("TestNACKDoesNotDisrupt: marshal packet %d: %v", i, err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestNACKDoesNotDisrupt: write packet %d: %v", i, err)
		}
		sentPayloads[i] = pkt.Payload
		time.Sleep(20 * time.Millisecond)
	}

	// 10. Collect received packets.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var receivedPayloads [][]byte
	for len(receivedPayloads) < numPackets {
		select {
		case raw := <-received:
			var pkt rtp.Packet
			if err := pkt.Unmarshal(raw); err != nil {
				t.Logf("TestNACKDoesNotDisrupt: unmarshal: %v", err)
				continue
			}
			receivedPayloads = append(receivedPayloads, pkt.Payload)
		case <-deadline.C:
			t.Logf("TestNACKDoesNotDisrupt: timeout after receiving %d/%d packets", len(receivedPayloads), numPackets)
			goto verify
		}
	}

verify:
	if len(receivedPayloads) != numPackets {
		t.Errorf("TestNACKDoesNotDisrupt: expected %d packets, got %d", numPackets, len(receivedPayloads))
		return
	}
	for i, got := range receivedPayloads {
		want := sentPayloads[i]
		if !bytes.Equal(got, want) {
			t.Errorf("TestNACKDoesNotDisrupt: packet %d payload mismatch: got %v, want %v", i, got, want)
		}
	}
}
