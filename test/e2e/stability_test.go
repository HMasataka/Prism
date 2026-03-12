package e2e

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// stabilityDuration returns the test duration from the STABILITY_DURATION
// environment variable (parsed as seconds).  When -short is given the test
// is skipped entirely.  The default is 30 seconds so the test can run in a
// normal CI pipeline without the -timeout flag.
func stabilityDuration() time.Duration {
	if d := os.Getenv("STABILITY_DURATION"); d != "" {
		if secs, err := strconv.Atoi(d); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return 30 * time.Second
}

// TestStability runs a 2-publisher + 2-subscriber scenario for a configurable
// duration and asserts that:
//   - packet loss rate stays below 5%
//   - heap memory growth stays below 20 MB over the test duration
//
// Use -run TestStability -timeout 15m together with
// STABILITY_DURATION=600 to run the full 10-minute variant.
func TestStability(t *testing.T) {
	if testing.Short() {
		t.Skip("TestStability: skipped in -short mode")
	}

	duration := stabilityDuration()
	t.Logf("TestStability: running for %v", duration)

	srvURL, cleanup := setupSFU(t)
	defer cleanup()

	const (
		pub1Room = "stability-room-1"
		pub2Room = "stability-room-1" // same room – both publishers in one room
		sendInterval = 20 * time.Millisecond
		reportInterval = 30 * time.Second
	)

	// Capture initial memory stats.
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	// ── Publisher 1 ──────────────────────────────────────────────────────────
	pub1WS := wsConnect(t, srvURL)
	joinRoom(t, pub1WS, pub1Room)
	_, pub1Track, pub1Connected := createPublisherPC(t, pub1WS)

	select {
	case <-pub1Connected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestStability: publisher-1 ICE timed out")
	}

	// ── Subscriber 1 ─────────────────────────────────────────────────────────
	sub1WS := wsConnect(t, srvURL)
	joinRoom(t, sub1WS, pub1Room)
	sub1PC, sub1Connected := createSubscriberPC(t, sub1WS)

	var sub1Received atomic.Int64
	sub1PC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			_, _, err := track.Read(buf)
			if err != nil {
				return
			}
			sub1Received.Add(1)
		}
	})

	select {
	case <-sub1Connected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestStability: subscriber-1 ICE timed out")
	}

	// ── Publisher 2 ──────────────────────────────────────────────────────────
	pub2WS := wsConnect(t, srvURL)
	joinRoom(t, pub2WS, pub2Room)
	_, pub2Track, pub2Connected := createPublisherPC(t, pub2WS)

	select {
	case <-pub2Connected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestStability: publisher-2 ICE timed out")
	}

	// ── Subscriber 2 ─────────────────────────────────────────────────────────
	sub2WS := wsConnect(t, srvURL)
	joinRoom(t, sub2WS, pub2Room)
	sub2PC, sub2Connected := createSubscriberPC(t, sub2WS)

	var sub2Received atomic.Int64
	sub2PC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		buf := make([]byte, 1500)
		for {
			_, _, err := track.Read(buf)
			if err != nil {
				return
			}
			sub2Received.Add(1)
		}
	})

	select {
	case <-sub2Connected:
	case <-time.After(10 * time.Second):
		t.Fatalf("TestStability: subscriber-2 ICE timed out")
	}

	// ── Sending goroutines ────────────────────────────────────────────────────
	stopSend := make(chan struct{})
	var totalSent1, totalSent2 atomic.Int64

	sendPackets := func(track *webrtc.TrackLocalStaticRTP, counter *atomic.Int64, ssrc uint32) {
		var seq uint16
		var ts uint32
		ticker := time.NewTicker(sendInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopSend:
				return
			case <-ticker.C:
				pkt := &rtp.Packet{
					Header: rtp.Header{
						Version:        2,
						PayloadType:    111,
						SequenceNumber: seq,
						Timestamp:      ts,
						SSRC:           ssrc,
					},
					Payload: []byte{byte(seq & 0xff), 0x01},
				}
				raw, err := pkt.Marshal()
				if err != nil {
					continue
				}
				if _, err := track.Write(raw); err == nil {
					counter.Add(1)
				}
				seq++
				ts += 960
			}
		}
	}

	go sendPackets(pub1Track, &totalSent1, 0xaabb0001)
	go sendPackets(pub2Track, &totalSent2, 0xaabb0002)

	// ── Metrics reporting loop ────────────────────────────────────────────────
	start := time.Now()
	deadline := time.After(duration)
	reportTicker := time.NewTicker(reportInterval)
	defer reportTicker.Stop()

loop:
	for {
		select {
		case <-deadline:
			break loop
		case <-reportTicker.C:
			elapsed := time.Since(start).Round(time.Second)
			s1 := totalSent1.Load()
			s2 := totalSent2.Load()
			r1 := sub1Received.Load()
			r2 := sub2Received.Load()
			var loss1, loss2 float64
			if s1 > 0 && s1 >= r1 {
				loss1 = float64(s1-r1) / float64(s1) * 100
			}
			if s2 > 0 && s2 >= r2 {
				loss2 = float64(s2-r2) / float64(s2) * 100
			}

			var memNow runtime.MemStats
			runtime.ReadMemStats(&memNow)
			heapGrowthMB := float64(memNow.HeapAlloc-memBefore.HeapAlloc) / (1024 * 1024)

			t.Logf("TestStability [%v]: pub1 sent=%d recv=%d loss=%.2f%% | pub2 sent=%d recv=%d loss=%.2f%% | heap_growth=%.1fMB",
				elapsed, s1, r1, loss1, s2, r2, loss2, heapGrowthMB)
		}
	}

	close(stopSend)
	// Allow in-flight packets to settle.
	time.Sleep(200 * time.Millisecond)

	// ── Final assertions ──────────────────────────────────────────────────────
	totalElapsed := time.Since(start)
	s1 := totalSent1.Load()
	s2 := totalSent2.Load()
	r1 := sub1Received.Load()
	r2 := sub2Received.Load()

	t.Logf("TestStability: finished after %v", totalElapsed.Round(time.Second))
	t.Logf("TestStability: pub1 sent=%d received=%d", s1, r1)
	t.Logf("TestStability: pub2 sent=%d received=%d", s2, r2)

	const maxLossRate = 5.0
	if s1 > 0 {
		loss1 := float64(s1-r1) / float64(s1) * 100
		t.Logf("TestStability: pub1 loss rate = %.2f%%", loss1)
		if loss1 > maxLossRate {
			t.Errorf("TestStability: pub1 loss rate %.2f%% exceeds %.2f%%", loss1, maxLossRate)
		}
	}
	if s2 > 0 {
		loss2 := float64(s2-r2) / float64(s2) * 100
		t.Logf("TestStability: pub2 loss rate = %.2f%%", loss2)
		if loss2 > maxLossRate {
			t.Errorf("TestStability: pub2 loss rate %.2f%% exceeds %.2f%%", loss2, maxLossRate)
		}
	}

	// Memory leak check.
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	heapGrowthMB := float64(memAfter.HeapAlloc-memBefore.HeapAlloc) / (1024 * 1024)
	t.Logf("TestStability: heap growth = %.2f MB", heapGrowthMB)
	const maxHeapGrowthMB = 20.0
	if heapGrowthMB > maxHeapGrowthMB {
		t.Errorf("TestStability: heap grew %.2f MB, exceeds limit of %.2f MB (possible memory leak)",
			heapGrowthMB, maxHeapGrowthMB)
	}

	t.Logf("TestStability: PASS — run with STABILITY_DURATION=600 -timeout 15m for 10-minute variant")
	_ = fmt.Sprintf // suppress unused import in case of future removal
}
