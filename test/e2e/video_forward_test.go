package e2e

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TestH264VideoForward verifies that H.264 RTP packets sent by a publisher are
// forwarded to a subscriber with matching payloads.
//
// The test follows the same ordering rationale as TestBasicForward:
//   - Publisher joins and exchanges SDP first.
//   - Subscriber joins next (before ICE is connected).
//   - Warm-up packets trigger the SFU's OnTrack, which sends the subscriber offer.
//   - The subscriber handles the offer and completes ICE negotiation.
//   - 10 H.264 test packets are sent and payload equality is verified.
func TestH264VideoForward(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "video-forward-room"
	const numPackets = 10
	const receiveTimeout = 8 * time.Second

	// 2. Publisher (Peer A): connect, join, do SDP exchange with audio+video tracks.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, _, pubVideoTrack, pubConnected := createVideoPublisherPC(t, pubWS)

	// 3. Subscriber (Peer B): connect and join. Both peers are now in the room
	//    so the SFU will include Peer B when OnTrack fires.
	subWS := wsConnect(t, srvURL)
	joinRoom(t, subWS, roomID)

	// 4. Wait for the publisher's ICE to connect so we can send media.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestH264VideoForward: publisher ICE connection timed out")
	}

	// 5. Send warm-up H.264 RTP packets so the SFU's OnTrack fires and it sends
	//    the subscriber offer to Peer B.
	warmup := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    106,
			SequenceNumber: 999,
			Timestamp:      90000,
			SSRC:           0xdeadbeef,
		},
		// Stub H.264 NAL unit (single NAL, IDR-like payload)
		Payload: []byte{0x65, 0x00},
	}
	for i := 0; i < 5; i++ {
		raw, err := warmup.Marshal()
		if err != nil {
			t.Fatalf("TestH264VideoForward: marshal warmup packet: %v", err)
		}
		if _, err := pubVideoTrack.Write(raw); err != nil {
			t.Logf("TestH264VideoForward: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 3000
		time.Sleep(20 * time.Millisecond)
	}

	// 6. createSubscriberPC blocks until the SFU sends the subscriber offer
	//    (triggered by OnTrack above), completes the answer.
	subPC, subConnected := createSubscriberPC(t, subWS)

	// 7. Register OnTrack on the subscriber PC BEFORE waiting for ICE so we
	//    don't miss packets that arrive immediately after connection.
	//    Filter to video track only (PT=106 / H.264).
	received := make(chan []byte, numPackets*2)
	subPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if track.Codec().RTPCodecCapability.MimeType != webrtc.MimeTypeH264 {
			return
		}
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
		t.Fatalf("TestH264VideoForward: subscriber ICE connection timed out")
	}

	// 9. Send 10 numbered H.264 test RTP packets from the publisher.
	sentPayloads := make([][]byte, numPackets)
	for i := 0; i < numPackets; i++ {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    106,
				SequenceNumber: uint16(2000 + i),
				Timestamp:      uint32(180000 + i*3000),
				SSRC:           0xdeadbeef,
			},
			// Stub H.264 NAL unit payload with a unique byte per packet.
			Payload: []byte{0x41, byte(i), 0x9a, 0x74, 0x79},
		}
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatalf("TestH264VideoForward: marshal RTP packet %d: %v", i, err)
		}
		if _, err := pubVideoTrack.Write(raw); err != nil {
			t.Logf("TestH264VideoForward: write packet %d: %v", i, err)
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
				t.Logf("TestH264VideoForward: unmarshal received packet: %v", err)
				continue
			}
			receivedPayloads = append(receivedPayloads, pkt.Payload)
		case <-deadline.C:
			t.Logf("TestH264VideoForward: timeout after receiving %d/%d packets", len(receivedPayloads), numPackets)
			goto verify
		}
	}

verify:
	// 11. Verify payload match.
	if len(receivedPayloads) != numPackets {
		t.Errorf("TestH264VideoForward: expected %d packets, got %d", numPackets, len(receivedPayloads))
		return
	}
	for i, got := range receivedPayloads {
		want := sentPayloads[i]
		if !bytes.Equal(got, want) {
			t.Errorf("TestH264VideoForward: packet %d payload mismatch: got %v, want %v", i, got, want)
		}
	}
}
