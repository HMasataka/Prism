//go:build audiomix

package audio

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/HMasataka/Prism/pkg/config"
	"go.uber.org/goleak"
)

// TestMain configures goleak to check for goroutine leaks across all tests
// in this package.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// TestMixFramesTwoSources verifies that two PCM frames are correctly summed.
func TestMixFramesTwoSources(t *testing.T) {
	frames := map[string][]int16{
		"a": makeConstFrame(100),
		"b": makeConstFrame(200),
	}
	buf := make([]int16, frameSamples)
	result := mixFrames(frames, "nobody", buf)
	for i, v := range result {
		if v != 300 {
			t.Errorf("index %d: expected 300, got %d", i, v)
		}
	}
}

// TestMixFramesThreeSources verifies three-source mixing.
func TestMixFramesThreeSources(t *testing.T) {
	frames := map[string][]int16{
		"a": makeConstFrame(10),
		"b": makeConstFrame(20),
		"c": makeConstFrame(30),
	}
	buf := make([]int16, frameSamples)
	result := mixFrames(frames, "nobody", buf)
	for i, v := range result {
		if v != 60 {
			t.Errorf("index %d: expected 60, got %d", i, v)
		}
	}
}

// TestMixFramesSelfExclusion verifies that the subscriber's own source is
// excluded from the mix.
func TestMixFramesSelfExclusion(t *testing.T) {
	frames := map[string][]int16{
		"alice": makeConstFrame(100),
		"bob":   makeConstFrame(200),
	}
	buf := make([]int16, frameSamples)

	// Mix for alice: should only contain bob's frame (200).
	result := mixFrames(frames, "alice", buf)
	for i, v := range result {
		if v != 200 {
			t.Errorf("alice mix index %d: expected 200, got %d", i, v)
		}
	}

	// Mix for bob: should only contain alice's frame (100).
	result = mixFrames(frames, "bob", buf)
	for i, v := range result {
		if v != 100 {
			t.Errorf("bob mix index %d: expected 100, got %d", i, v)
		}
	}
}

// TestMixFramesClipPositive verifies that overflow is clipped to MaxInt16.
func TestMixFramesClipPositive(t *testing.T) {
	frames := map[string][]int16{
		"a": makeConstFrame(math.MaxInt16),
		"b": makeConstFrame(1),
	}
	buf := make([]int16, frameSamples)
	result := mixFrames(frames, "nobody", buf)
	for i, v := range result {
		if v != math.MaxInt16 {
			t.Errorf("index %d: expected MaxInt16 (%d), got %d", i, math.MaxInt16, v)
		}
	}
}

// TestMixFramesClipNegative verifies that underflow is clipped to MinInt16.
func TestMixFramesClipNegative(t *testing.T) {
	frames := map[string][]int16{
		"a": makeConstFrame(math.MinInt16),
		"b": makeConstFrame(-1),
	}
	buf := make([]int16, frameSamples)
	result := mixFrames(frames, "nobody", buf)
	for i, v := range result {
		if v != math.MinInt16 {
			t.Errorf("index %d: expected MinInt16 (%d), got %d", i, math.MinInt16, v)
		}
	}
}

// TestMixFramesSingleSourceSelfExclusion verifies that when only one source
// exists and it is excluded, the result is silence.
func TestMixFramesSingleSourceSelfExclusion(t *testing.T) {
	frames := map[string][]int16{
		"alice": makeConstFrame(500),
	}
	buf := make([]int16, frameSamples)
	result := mixFrames(frames, "alice", buf)
	for i, v := range result {
		if v != 0 {
			t.Errorf("index %d: expected silence (0), got %d", i, v)
		}
	}
}

// TestMixFramesNoSources verifies that an empty source map produces silence.
func TestMixFramesNoSources(t *testing.T) {
	frames := map[string][]int16{}
	buf := make([]int16, frameSamples)
	result := mixFrames(frames, "nobody", buf)
	for i, v := range result {
		if v != 0 {
			t.Errorf("index %d: expected silence (0), got %d", i, v)
		}
	}
}

// TestMixerNoGoroutineLeak verifies that Run followed by Close leaves no
// goroutines behind.
func TestMixerNoGoroutineLeak(t *testing.T) {
	defer goleak.VerifyNone(t)

	cfg := &config.AudioMixConfig{
		BufferDepth: 5,
		FrameSizeMs: 20,
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := NewMixer(ctx, cfg)

	done := make(chan struct{})
	go func() {
		m.Run(ctx)
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after context cancellation")
	}

	m.Close()
}

// makeConstFrame returns a PCM frame of frameSamples length filled with val.
func makeConstFrame(val int16) []int16 {
	f := make([]int16, frameSamples)
	for i := range f {
		f[i] = val
	}
	return f
}
