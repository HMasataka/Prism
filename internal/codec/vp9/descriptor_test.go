package vp9

import (
	"testing"
)

func TestParseEmptyPayload(t *testing.T) {
	_, err := Parse([]byte{})
	if err != ErrShortPayload {
		t.Fatalf("expected ErrShortPayload, got %v", err)
	}
}

func TestParseMinimal(t *testing.T) {
	// No I, no L, B=0, E=0
	d, err := Parse([]byte{0x00})
	if err != nil {
		t.Fatal(err)
	}
	if d.HasPictureID || d.HasLayerInfo || d.StartOfFrame || d.EndOfFrame || d.IsKeyframe {
		t.Fatalf("unexpected fields set: %+v", d)
	}
}

func TestParseStartEndOfFrame(t *testing.T) {
	// B=1 (bit3), E=1 (bit2), P=0 => keyframe
	d, err := Parse([]byte{0x0C}) // 0000_1100
	if err != nil {
		t.Fatal(err)
	}
	if !d.StartOfFrame {
		t.Error("StartOfFrame should be true")
	}
	if !d.EndOfFrame {
		t.Error("EndOfFrame should be true")
	}
	if !d.IsKeyframe {
		t.Error("IsKeyframe should be true (B=1, P=0)")
	}
}

func TestParseNotKeyframeWhenPSet(t *testing.T) {
	// P=1 (bit6), B=1 (bit3) => not a keyframe
	d, err := Parse([]byte{0x48}) // 0100_1000
	if err != nil {
		t.Fatal(err)
	}
	if d.IsKeyframe {
		t.Error("IsKeyframe should be false when P=1")
	}
	if !d.StartOfFrame {
		t.Error("StartOfFrame should be true")
	}
}

func TestParse7bitPictureID(t *testing.T) {
	// I=1 (bit7), picture ID byte with MSB=0 => 7-bit
	// byte0: 1000_0000 (I=1)
	// byte1: 0101_0101 (M=0, PictureID=85)
	d, err := Parse([]byte{0x80, 0x55})
	if err != nil {
		t.Fatal(err)
	}
	if !d.HasPictureID {
		t.Error("HasPictureID should be true")
	}
	if d.PictureID != 0x55 {
		t.Errorf("PictureID = %d, want 85", d.PictureID)
	}
}

func TestParse15bitPictureID(t *testing.T) {
	// I=1, picture ID bytes with MSB=1 => 15-bit
	// byte0: 1000_0000 (I=1)
	// byte1: 1000_0001 (M=1, high bits = 1)
	// byte2: 0000_0010 (low bits = 2)
	// PictureID = 0x01<<8 | 0x02 = 258
	d, err := Parse([]byte{0x80, 0x81, 0x02})
	if err != nil {
		t.Fatal(err)
	}
	if !d.HasPictureID {
		t.Error("HasPictureID should be true")
	}
	if d.PictureID != 258 {
		t.Errorf("PictureID = %d, want 258", d.PictureID)
	}
}

func TestParseTruncatedPictureID7bit(t *testing.T) {
	// I=1 but no second byte
	_, err := Parse([]byte{0x80})
	if err != ErrShortPayload {
		t.Fatalf("expected ErrShortPayload, got %v", err)
	}
}

func TestParseTruncatedPictureID15bit(t *testing.T) {
	// I=1, M=1 but only one picture ID byte
	_, err := Parse([]byte{0x80, 0x81})
	if err != ErrShortPayload {
		t.Fatalf("expected ErrShortPayload, got %v", err)
	}
}

func TestParseLayerInfo(t *testing.T) {
	// L=1 (bit5)
	// byte0: 0010_0000
	// layer byte: TID=3 (bits7-5=011), U=0 (bit4), SID=2 (bits2-1=10), D=1 (bit0)
	// TID=3: 011 => shift to top bits: 0110_0000 | SID=2: xxxx_0100 | D=1 => 0110_0101
	// TID=3 -> bits 7-5 = 011 => byte = 0110_xxxx
	// SID=2 -> bits 2-1 = 10  => byte = xxxx_0100
	// D=1   -> bit 0    = 1   => byte = xxxx_xxx1
	// combined: 0110_0101 = 0x65
	d, err := Parse([]byte{0x20, 0x65})
	if err != nil {
		t.Fatal(err)
	}
	if !d.HasLayerInfo {
		t.Error("HasLayerInfo should be true")
	}
	if d.TID != 3 {
		t.Errorf("TID = %d, want 3", d.TID)
	}
	if d.SID != 2 {
		t.Errorf("SID = %d, want 2", d.SID)
	}
	if !d.D {
		t.Error("D should be true")
	}
}

func TestParseLayerInfoWithoutD(t *testing.T) {
	// L=1, TID=1, SID=0, D=0
	// byte = 0010_0000 = 0x20 (TID=1: 001 => top 3 bits)
	// TID=1 -> 001_x_00_0 = 0010_0000 = 0x20
	d, err := Parse([]byte{0x20, 0x20})
	if err != nil {
		t.Fatal(err)
	}
	if d.TID != 1 {
		t.Errorf("TID = %d, want 1", d.TID)
	}
	if d.SID != 0 {
		t.Errorf("SID = %d, want 0", d.SID)
	}
	if d.D {
		t.Error("D should be false")
	}
}

func TestParseTruncatedLayerInfo(t *testing.T) {
	// L=1 but no layer byte
	_, err := Parse([]byte{0x20})
	if err != ErrShortPayload {
		t.Fatalf("expected ErrShortPayload, got %v", err)
	}
}

func TestParseNoLayerInfo(t *testing.T) {
	// L=0, just B=1
	d, err := Parse([]byte{0x08})
	if err != nil {
		t.Fatal(err)
	}
	if d.HasLayerInfo {
		t.Error("HasLayerInfo should be false when L=0")
	}
	if d.TID != 0 || d.SID != 0 || d.D {
		t.Errorf("layer fields should be zero: TID=%d SID=%d D=%v", d.TID, d.SID, d.D)
	}
}

func TestParseCombined(t *testing.T) {
	// I=1, L=1, B=1, E=1, P=0 => keyframe with picture ID and layer
	// byte0: I(1) P(0) L(1) F(0) B(1) E(1) V(0) Z(0) = 1010_1100 = 0xAC
	// picture ID: M=1, high=0x00, low=0x7F => PictureID=127
	// layer: TID=0, U=0, SID=1, D=0 => 0000_0010 = 0x02
	d, err := Parse([]byte{0xAC, 0x80, 0x7F, 0x02})
	if err != nil {
		t.Fatal(err)
	}
	if !d.HasPictureID {
		t.Error("HasPictureID should be true")
	}
	if d.PictureID != 127 {
		t.Errorf("PictureID = %d, want 127", d.PictureID)
	}
	if !d.HasLayerInfo {
		t.Error("HasLayerInfo should be true")
	}
	if d.TID != 0 {
		t.Errorf("TID = %d, want 0", d.TID)
	}
	if d.SID != 1 {
		t.Errorf("SID = %d, want 1", d.SID)
	}
	if !d.StartOfFrame {
		t.Error("StartOfFrame should be true")
	}
	if !d.EndOfFrame {
		t.Error("EndOfFrame should be true")
	}
	if !d.IsKeyframe {
		t.Error("IsKeyframe should be true")
	}
}
