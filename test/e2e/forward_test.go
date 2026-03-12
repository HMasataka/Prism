package e2e

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TestBasicForward verifies that RTP packets sent by a publisher are forwarded
// to a subscriber with matching payloads.
//
// Ordering rationale:
//   - Publisher joins and exchanges SDP (offer/answer) with the SFU first.
//   - Subscriber joins and exchanges SDP next (before ICE is connected).
//   - Both ICE negotiations proceed concurrently.
//   - When the publisher's ICE connects, the SFU's OnTrack fires on the first
//     RTP packet received, which triggers the SFU to send a subscriber offer
//     to Peer B (who is already in the room).
func TestBasicForward(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "test-room"
	const numPackets = 10
	const receiveTimeout = 8 * time.Second

	// 2. Publisher (Peer A): connect, join, do SDP exchange. ICE runs in background.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, pubTrack, pubConnected := createPublisherPC(t, pubWS)

	// 3. Subscriber (Peer B): connect and join. Both peers are now in the room
	//    so the SFU will include Peer B when OnTrack fires.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for the publisher's ICE to connect so we can send media.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestBasicForward: publisher ICE connection timed out")
	}

	// 5. Send warm-up RTP packets so the SFU's OnTrack fires and it sends the
	//    subscriber offer to Peer B.
	warmup := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: 999,
			Timestamp:      47040,
			SSRC:           0xdeadbeef,
		},
		Payload: []byte{0xff, 0x00},
	}
	for i := 0; i < 5; i++ {
		raw, err := warmup.Marshal()
		if err != nil {
			t.Fatalf("TestBasicForward: marshal warmup packet: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestBasicForward: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 6. createSubscriberPC blocks until the SFU sends the subscriber offer
	//    (triggered by OnTrack above), completes the answer.
	subPC, subConnected := createSubscriberPC(t, subWS)

	// 7. Register OnTrack on the subscriber PC BEFORE waiting for ICE so we
	//    don't miss packets that arrive immediately after connection.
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

	// 8. Wait for the subscriber's ICE to connect.
	select {
	case <-subConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestBasicForward: subscriber ICE connection timed out")
	}

	// 9. Send 10 numbered test RTP packets from the publisher.
	sentPayloads := make([][]byte, numPackets)
	for i := 0; i < numPackets; i++ {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    111,
				SequenceNumber: uint16(2000 + i),
				Timestamp:      uint32(96000 + i*960),
				SSRC:           0xdeadbeef,
			},
			Payload: []byte{byte(i), 0x01, 0x02, 0x03, 0x04},
		}
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatalf("TestBasicForward: marshal RTP packet %d: %v", i, err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestBasicForward: write packet %d: %v", i, err)
		}
		sentPayloads[i] = pkt.Payload
		time.Sleep(20 * time.Millisecond)
	}

	// 10. Collect received packets; wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var receivedPayloads [][]byte
	for len(receivedPayloads) < numPackets {
		select {
		case raw := <-received:
			var pkt rtp.Packet
			if err := pkt.Unmarshal(raw); err != nil {
				t.Logf("TestBasicForward: unmarshal received packet: %v", err)
				continue
			}
			receivedPayloads = append(receivedPayloads, pkt.Payload)
		case <-deadline.C:
			t.Logf("TestBasicForward: timeout after receiving %d/%d packets", len(receivedPayloads), numPackets)
			goto verify
		}
	}

verify:
	// 11. Verify payload match.
	if len(receivedPayloads) != numPackets {
		t.Errorf("TestBasicForward: expected %d packets, got %d", numPackets, len(receivedPayloads))
		return
	}
	for i, got := range receivedPayloads {
		want := sentPayloads[i]
		if !bytes.Equal(got, want) {
			t.Errorf("TestBasicForward: packet %d payload mismatch: got %v, want %v", i, got, want)
		}
	}
}
