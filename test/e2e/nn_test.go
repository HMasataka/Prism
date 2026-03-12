package e2e

import (
	"bytes"
	"sort"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// TestThreePeerForward verifies that RTP packets sent by a publisher (A) are
// forwarded to both subscribers (B and C) with matching payloads in an N:N room.
//
// Ordering rationale:
//   - Publisher A joins and exchanges SDP first.
//   - Subscribers B and C join next (before ICE is connected).
//   - Warm-up packets trigger the SFU's OnTrack, which sends subscriber offers to B and C.
//   - Both B and C complete the answer exchange and connect.
//   - 10 test packets are sent and payload equality is verified for both B and C.
func TestThreePeerForward(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "nn-three-peer-room"
	const numPackets = 10
	const receiveTimeout = 8 * time.Second

	// 2. Publisher (Peer A): connect, join, do SDP exchange.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, pubTrack, pubConnected := createPublisherPC(t, pubWS)

	// 3. Subscriber B: connect and join.
	subWS_B := wsConnect(t, srvURL)
	joinRoom(t, subWS_B, roomID)

	// 4. Subscriber C: connect and join.
	subWS_C := wsConnect(t, srvURL)
	joinRoom(t, subWS_C, roomID)

	// 5. Wait for the publisher's ICE to connect.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestThreePeerForward: publisher ICE connection timed out")
	}

	// 6. Send warm-up RTP packets so the SFU's OnTrack fires and sends subscriber
	//    offers to both B and C.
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
			t.Fatalf("TestThreePeerForward: marshal warmup packet: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestThreePeerForward: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 7. createSubscriberPC for B and C — each blocks until the SFU sends the
	//    subscriber offer (triggered by OnTrack above).
	subPC_B, subConnected_B := createSubscriberPC(t, subWS_B)
	subPC_C, subConnected_C := createSubscriberPC(t, subWS_C)

	// 8. Register OnTrack on B BEFORE waiting for ICE.
	receivedB := make(chan []byte, numPackets*2)
	subPC_B.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			select {
			case receivedB <- pkt:
			default:
			}
		}
	})

	// 9. Register OnTrack on C BEFORE waiting for ICE.
	receivedC := make(chan []byte, numPackets*2)
	subPC_C.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			select {
			case receivedC <- pkt:
			default:
			}
		}
	})

	// 10. Wait for B and C ICE to connect.
	select {
	case <-subConnected_B:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestThreePeerForward: subscriber B ICE connection timed out")
	}
	select {
	case <-subConnected_C:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestThreePeerForward: subscriber C ICE connection timed out")
	}

	// 11. Send 10 numbered test RTP packets from the publisher.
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
			t.Fatalf("TestThreePeerForward: marshal RTP packet %d: %v", i, err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestThreePeerForward: write packet %d: %v", i, err)
		}
		sentPayloads[i] = pkt.Payload
		time.Sleep(20 * time.Millisecond)
	}

	// 12. Collect received packets from B; wait up to receiveTimeout.
	deadlineB := time.NewTimer(receiveTimeout)
	defer deadlineB.Stop()

	var receivedPayloads_B [][]byte
	for len(receivedPayloads_B) < numPackets {
		select {
		case raw := <-receivedB:
			var pkt rtp.Packet
			if err := pkt.Unmarshal(raw); err != nil {
				t.Logf("TestThreePeerForward: B unmarshal received packet: %v", err)
				continue
			}
			receivedPayloads_B = append(receivedPayloads_B, pkt.Payload)
		case <-deadlineB.C:
			t.Logf("TestThreePeerForward: B timeout after receiving %d/%d packets", len(receivedPayloads_B), numPackets)
			goto verifyB
		}
	}
verifyB:

	// 13. Collect received packets from C; wait up to receiveTimeout.
	deadlineC := time.NewTimer(receiveTimeout)
	defer deadlineC.Stop()

	var receivedPayloads_C [][]byte
	for len(receivedPayloads_C) < numPackets {
		select {
		case raw := <-receivedC:
			var pkt rtp.Packet
			if err := pkt.Unmarshal(raw); err != nil {
				t.Logf("TestThreePeerForward: C unmarshal received packet: %v", err)
				continue
			}
			receivedPayloads_C = append(receivedPayloads_C, pkt.Payload)
		case <-deadlineC.C:
			t.Logf("TestThreePeerForward: C timeout after receiving %d/%d packets", len(receivedPayloads_C), numPackets)
			goto verifyC
		}
	}
verifyC:

	// 14. Verify payload match for B.
	if len(receivedPayloads_B) != numPackets {
		t.Errorf("TestThreePeerForward: B expected %d packets, got %d", numPackets, len(receivedPayloads_B))
	} else {
		for i, got := range receivedPayloads_B {
			want := sentPayloads[i]
			if !bytes.Equal(got, want) {
				t.Errorf("TestThreePeerForward: B packet %d payload mismatch: got %v, want %v", i, got, want)
			}
		}
	}

	// 15. Verify payload match for C.
	if len(receivedPayloads_C) != numPackets {
		t.Errorf("TestThreePeerForward: C expected %d packets, got %d", numPackets, len(receivedPayloads_C))
	} else {
		for i, got := range receivedPayloads_C {
			want := sentPayloads[i]
			if !bytes.Equal(got, want) {
				t.Errorf("TestThreePeerForward: C packet %d payload mismatch: got %v, want %v", i, got, want)
			}
		}
	}
}

// TestLateJoinReceivesExistingTracks verifies that a peer (C) joining after a
// 1:1 session (A -> B) is already established can still receive the publisher's
// (A's) tracks via SubscribeExistingTracks.
//
// Ordering rationale:
//   - A and B establish 1:1 communication first.
//   - After A's stream is stable, C joins the room.
//   - The SFU calls SubscribeExistingTracks for C, sending a subscriber offer.
//   - C completes the answer and receives A's additional packets.
func TestLateJoinReceivesExistingTracks(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "nn-late-join-room"
	const numPackets = 10
	const receiveTimeout = 8 * time.Second

	// 2. Publisher (Peer A): connect, join, do SDP exchange.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, pubTrack, pubConnected := createPublisherPC(t, pubWS)

	// 3. Subscriber B: connect and join.
	subWS_B := wsConnect(t, srvURL)
	joinRoom(t, subWS_B, roomID)

	// 4. Wait for the publisher's ICE to connect.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestLateJoinReceivesExistingTracks: publisher ICE connection timed out")
	}

	// 5. Send warm-up packets to trigger SFU's OnTrack, which sends subscriber
	//    offer to B.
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
			t.Fatalf("TestLateJoinReceivesExistingTracks: marshal warmup packet: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestLateJoinReceivesExistingTracks: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 6. createSubscriberPC for B — blocks until SFU sends subscriber offer.
	subPC_B, subConnected_B := createSubscriberPC(t, subWS_B)

	// 7. Register OnTrack on B.
	subPC_B.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			if _, _, err := track.Read(buf); err != nil {
				return
			}
		}
	})

	// 8. Wait for B ICE to connect.
	select {
	case <-subConnected_B:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestLateJoinReceivesExistingTracks: subscriber B ICE connection timed out")
	}

	// 9. Send a few packets to confirm A->B is stable before C joins.
	stablePacket := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			PayloadType:    111,
			SequenceNumber: 1500,
			Timestamp:      72000,
			SSRC:           0xdeadbeef,
		},
		Payload: []byte{0xAB, 0xCD},
	}
	for i := 0; i < 3; i++ {
		raw, err := stablePacket.Marshal()
		if err != nil {
			t.Fatalf("TestLateJoinReceivesExistingTracks: marshal stable packet: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestLateJoinReceivesExistingTracks: stable write %d: %v", i, err)
		}
		stablePacket.Header.SequenceNumber++
		stablePacket.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 10. Peer C joins late. The SFU will call SubscribeExistingTracks for C.
	subWS_C := wsConnect(t, srvURL)
	joinRoom(t, subWS_C, roomID)

	// 11. createSubscriberPC for C — blocks until SFU sends subscriber offer
	//     via SubscribeExistingTracks.
	subPC_C, subConnected_C := createSubscriberPC(t, subWS_C)

	// 12. Register OnTrack on C BEFORE waiting for ICE.
	receivedC := make(chan []byte, numPackets*2)
	subPC_C.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			select {
			case receivedC <- pkt:
			default:
			}
		}
	})

	// 13. Wait for C ICE to connect.
	select {
	case <-subConnected_C:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestLateJoinReceivesExistingTracks: subscriber C ICE connection timed out")
	}

	// 14. Send 10 additional test packets from A; C should receive them.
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
			Payload: []byte{byte(i), 0x05, 0x06, 0x07, 0x08},
		}
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatalf("TestLateJoinReceivesExistingTracks: marshal RTP packet %d: %v", i, err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestLateJoinReceivesExistingTracks: write packet %d: %v", i, err)
		}
		sentPayloads[i] = pkt.Payload
		time.Sleep(20 * time.Millisecond)
	}

	// 15. Collect received packets from C; deduplicate by first payload byte and
	//     wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	seenBytes := make(map[byte]bool)
	var receivedPayloads [][]byte
	for len(receivedPayloads) < numPackets {
		select {
		case raw := <-receivedC:
			var pkt rtp.Packet
			if err := pkt.Unmarshal(raw); err != nil {
				t.Logf("TestLateJoinReceivesExistingTracks: C unmarshal received packet: %v", err)
				continue
			}
			if len(pkt.Payload) == 0 {
				continue
			}
			key := pkt.Payload[0]
			if seenBytes[key] {
				continue
			}
			seenBytes[key] = true
			receivedPayloads = append(receivedPayloads, pkt.Payload)
		case <-deadline.C:
			t.Logf("TestLateJoinReceivesExistingTracks: C timeout after receiving %d/%d packets", len(receivedPayloads), numPackets)
			goto verify
		}
	}
verify:

	// 16. Verify payload match for C (sort by first byte in case of reordering).
	if len(receivedPayloads) != numPackets {
		t.Errorf("TestLateJoinReceivesExistingTracks: C expected %d packets, got %d", numPackets, len(receivedPayloads))
		return
	}
	sort.Slice(receivedPayloads, func(i, j int) bool {
		if len(receivedPayloads[i]) == 0 {
			return true
		}
		if len(receivedPayloads[j]) == 0 {
			return false
		}
		return receivedPayloads[i][0] < receivedPayloads[j][0]
	})
	for i, got := range receivedPayloads {
		want := sentPayloads[i]
		if !bytes.Equal(got, want) {
			t.Errorf("TestLateJoinReceivesExistingTracks: C packet %d payload mismatch: got %v, want %v", i, got, want)
		}
	}
}

// TestPeerDeparture verifies that when subscriber B departs from a 3-peer room,
// the A -> C packet forwarding continues uninterrupted.
//
// Ordering rationale:
//   - A (publisher), B (subscriber), C (subscriber) all connect (same as TestThreePeerForward).
//   - B's WebSocket is closed, triggering RemovePeer on the SFU.
//   - A sends additional packets and C receives them to confirm forwarding is intact.
func TestPeerDeparture(t *testing.T) {
	// 1. Start the in-process SFU.
	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const roomID = "nn-peer-departure-room"
	const numPackets = 10
	const receiveTimeout = 8 * time.Second

	// 2. Publisher (Peer A): connect, join, do SDP exchange.
	pubWS := wsConnect(t, srvURL)
	joinRoom(t, pubWS, roomID)
	_, pubTrack, pubConnected := createPublisherPC(t, pubWS)

	// 3. Subscriber B: connect and join.
	subWS_B := wsConnect(t, srvURL)
	joinRoom(t, subWS_B, roomID)

	// 4. Subscriber C: connect and join.
	subWS_C := wsConnect(t, srvURL)
	joinRoom(t, subWS_C, roomID)

	// 5. Wait for the publisher's ICE to connect.
	select {
	case <-pubConnected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestPeerDeparture: publisher ICE connection timed out")
	}

	// 6. Send warm-up RTP packets so the SFU's OnTrack fires and sends subscriber
	//    offers to both B and C.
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
			t.Fatalf("TestPeerDeparture: marshal warmup packet: %v", err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestPeerDeparture: warmup write %d: %v", i, err)
		}
		warmup.Header.SequenceNumber++
		warmup.Header.Timestamp += 960
		time.Sleep(20 * time.Millisecond)
	}

	// 7. createSubscriberPC for B and C.
	subPC_B, subConnected_B := createSubscriberPC(t, subWS_B)
	subPC_C, subConnected_C := createSubscriberPC(t, subWS_C)

	// 8. Register OnTrack on B (drain only; we don't assert B's packets).
	subPC_B.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			if _, _, err := track.Read(buf); err != nil {
				return
			}
		}
	})

	// 9. Register OnTrack on C BEFORE waiting for ICE.
	receivedC := make(chan []byte, numPackets*2)
	subPC_C.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			n, _, err := track.Read(buf)
			if err != nil {
				return
			}
			pkt := make([]byte, n)
			copy(pkt, buf[:n])
			select {
			case receivedC <- pkt:
			default:
			}
		}
	})

	// 10. Wait for both B and C ICE to connect.
	select {
	case <-subConnected_B:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestPeerDeparture: subscriber B ICE connection timed out")
	}
	select {
	case <-subConnected_C:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestPeerDeparture: subscriber C ICE connection timed out")
	}

	// 11. Close B's WebSocket to simulate departure. The SFU detects the
	//     disconnection and calls RemovePeer for B.
	subWS_B.CloseNow()

	// 12. Allow the SFU time to process B's departure.
	time.Sleep(100 * time.Millisecond)

	// 13. Send 10 numbered test RTP packets from A; C should continue to receive.
	sentPayloads := make([][]byte, numPackets)
	for i := 0; i < numPackets; i++ {
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    111,
				SequenceNumber: uint16(3000 + i),
				Timestamp:      uint32(144000 + i*960),
				SSRC:           0xdeadbeef,
			},
			Payload: []byte{byte(i), 0x0A, 0x0B, 0x0C, 0x0D},
		}
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatalf("TestPeerDeparture: marshal RTP packet %d: %v", i, err)
		}
		if _, err := pubTrack.Write(raw); err != nil {
			t.Logf("TestPeerDeparture: write packet %d: %v", i, err)
		}
		sentPayloads[i] = pkt.Payload
		time.Sleep(20 * time.Millisecond)
	}

	// 14. Collect received packets from C; wait up to receiveTimeout.
	deadline := time.NewTimer(receiveTimeout)
	defer deadline.Stop()

	var receivedPayloads [][]byte
	for len(receivedPayloads) < numPackets {
		select {
		case raw := <-receivedC:
			var pkt rtp.Packet
			if err := pkt.Unmarshal(raw); err != nil {
				t.Logf("TestPeerDeparture: C unmarshal received packet: %v", err)
				continue
			}
			receivedPayloads = append(receivedPayloads, pkt.Payload)
		case <-deadline.C:
			t.Logf("TestPeerDeparture: C timeout after receiving %d/%d packets", len(receivedPayloads), numPackets)
			goto verify
		}
	}
verify:

	// 15. Verify payload match for C.
	if len(receivedPayloads) != numPackets {
		t.Errorf("TestPeerDeparture: C expected %d packets, got %d", numPackets, len(receivedPayloads))
		return
	}
	for i, got := range receivedPayloads {
		want := sentPayloads[i]
		if !bytes.Equal(got, want) {
			t.Errorf("TestPeerDeparture: C packet %d payload mismatch: got %v, want %v", i, got, want)
		}
	}
}
