package track

import (
	"testing"
)

func TestLayerTable_Add(t *testing.T) {
	lt := NewLayerTable()

	if err := lt.Add("q", 1001, LayerLow); err != nil {
		t.Fatalf("unexpected error adding LayerLow: %v", err)
	}
	if err := lt.Add("h", 1002, LayerMid); err != nil {
		t.Fatalf("unexpected error adding LayerMid: %v", err)
	}
	if err := lt.Add("f", 1003, LayerHigh); err != nil {
		t.Fatalf("unexpected error adding LayerHigh: %v", err)
	}

	// 4th layer must be rejected.
	if err := lt.Add("x", 1004, LayerLow); err == nil {
		t.Fatal("expected error for 4th layer, got nil")
	}
}

func TestLayerTable_Lookup(t *testing.T) {
	lt := NewLayerTable()
	_ = lt.Add("q", 1001, LayerLow)
	_ = lt.Add("h", 1002, LayerMid)
	_ = lt.Add("f", 1003, LayerHigh)

	// LayerForRID
	if l, ok := lt.LayerForRID("q"); !ok || l != LayerLow {
		t.Errorf("LayerForRID(\"q\") = %v, %v; want LayerLow, true", l, ok)
	}
	if l, ok := lt.LayerForRID("h"); !ok || l != LayerMid {
		t.Errorf("LayerForRID(\"h\") = %v, %v; want LayerMid, true", l, ok)
	}
	if l, ok := lt.LayerForRID("f"); !ok || l != LayerHigh {
		t.Errorf("LayerForRID(\"f\") = %v, %v; want LayerHigh, true", l, ok)
	}
	if _, ok := lt.LayerForRID("unknown"); ok {
		t.Error("LayerForRID(\"unknown\") should return false")
	}

	// LayerForSSRC
	if l, ok := lt.LayerForSSRC(1001); !ok || l != LayerLow {
		t.Errorf("LayerForSSRC(1001) = %v, %v; want LayerLow, true", l, ok)
	}
	if _, ok := lt.LayerForSSRC(9999); ok {
		t.Error("LayerForSSRC(9999) should return false")
	}

	// SSRCForLayer
	if ssrc, ok := lt.SSRCForLayer(LayerHigh); !ok || ssrc != 1003 {
		t.Errorf("SSRCForLayer(LayerHigh) = %v, %v; want 1003, true", ssrc, ok)
	}
	if _, ok := lt.SSRCForLayer(Layer(99)); ok {
		t.Error("SSRCForLayer(99) should return false")
	}
}

func TestLayerTable_SSRCDuplicateDifferentRID(t *testing.T) {
	lt := NewLayerTable()
	// Add low layer with SSRC 1001 and RID "q".
	if err := lt.Add("q", 1001, LayerLow); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Add a different RID with the same SSRC — stale entry should be replaced.
	if err := lt.Add("z", 1001, LayerMid); err != nil {
		t.Fatalf("unexpected error on SSRC collision with different RID: %v", err)
	}
	// Old RID "q" should no longer be present.
	if _, ok := lt.LayerForRID("q"); ok {
		t.Error("stale RID 'q' should have been removed after SSRC collision")
	}
	// New RID "z" should be present.
	if l, ok := lt.LayerForRID("z"); !ok || l != LayerMid {
		t.Errorf("LayerForRID('z') = %v, %v; want LayerMid, true", l, ok)
	}
}

func TestLayerTable_UpdateSSRC(t *testing.T) {
	lt := NewLayerTable()
	_ = lt.Add("q", 1001, LayerLow)

	// Update the SSRC for RID "q".
	if err := lt.UpdateSSRC("q", 2001); err != nil {
		t.Fatalf("UpdateSSRC unexpected error: %v", err)
	}

	// Old SSRC should be gone.
	if _, ok := lt.LayerForSSRC(1001); ok {
		t.Error("old SSRC 1001 should no longer be registered after UpdateSSRC")
	}

	// New SSRC should be found.
	if l, ok := lt.LayerForSSRC(2001); !ok || l != LayerLow {
		t.Errorf("LayerForSSRC(2001) = %v, %v; want LayerLow, true", l, ok)
	}

	// SSRCForLayer should return the new SSRC.
	if ssrc, ok := lt.SSRCForLayer(LayerLow); !ok || ssrc != 2001 {
		t.Errorf("SSRCForLayer(LayerLow) = %v, %v; want 2001, true", ssrc, ok)
	}
}

func TestLayerTable_UpdateSSRC_UnknownRID(t *testing.T) {
	lt := NewLayerTable()
	if err := lt.UpdateSSRC("unknown", 9999); err == nil {
		t.Error("UpdateSSRC with unknown RID should return an error")
	}
}

func TestLayerString(t *testing.T) {
	tests := []struct {
		layer Layer
		want  string
	}{
		{LayerLow, "low"},
		{LayerMid, "mid"},
		{LayerHigh, "high"},
	}
	for _, tc := range tests {
		if got := tc.layer.String(); got != tc.want {
			t.Errorf("Layer(%d).String() = %q; want %q", int(tc.layer), got, tc.want)
		}
		parsed, err := ParseLayer(tc.want)
		if err != nil {
			t.Errorf("ParseLayer(%q) returned error: %v", tc.want, err)
		}
		if parsed != tc.layer {
			t.Errorf("ParseLayer(%q) = %v; want %v", tc.want, parsed, tc.layer)
		}
	}

	// Unknown string should return error.
	if _, err := ParseLayer("ultra"); err == nil {
		t.Error("ParseLayer(\"ultra\") should return error")
	}
}

// TestParseLayerAuto verifies that "auto" parses to LayerAuto and
// LayerAuto.String() returns "auto".
func TestParseLayerAuto(t *testing.T) {
	// ParseLayer("auto") should return LayerAuto without error.
	got, err := ParseLayer("auto")
	if err != nil {
		t.Fatalf("ParseLayer(\"auto\") returned unexpected error: %v", err)
	}
	if got != LayerAuto {
		t.Errorf("ParseLayer(\"auto\") = %v; want LayerAuto (%v)", got, LayerAuto)
	}

	// LayerAuto.String() should return "auto".
	if s := LayerAuto.String(); s != "auto" {
		t.Errorf("LayerAuto.String() = %q; want %q", s, "auto")
	}
}
