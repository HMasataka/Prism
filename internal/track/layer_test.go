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
