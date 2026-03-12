package av1

import (
	"errors"
	"testing"
)

// buildAggHdr constructs the 1-byte Aggregation Header.
// z: continuation, y: last OBU continues, w: OBU count (0-3), n: new coded video sequence.
func buildAggHdr(z, y, w, n uint8) byte {
	return (z&1)<<7 | (y&1)<<6 | (w&3)<<4 | (n&1)<<3
}

// buildOBUHdr constructs the 1-byte OBU header.
// obuType: 4-bit OBU type, extFlag: extension present, hasSizeField: size field present.
func buildOBUHdr(obuType uint8, extFlag, hasSizeField bool) byte {
	var b byte
	b = (obuType & 0x0F) << 3
	if extFlag {
		b |= 0x04
	}
	if hasSizeField {
		b |= 0x02
	}
	return b
}

// buildExtHdr constructs the 1-byte OBU extension header.
func buildExtHdr(temporalID, spatialID uint8) byte {
	return (temporalID&0x07)<<5 | (spatialID&0x03)<<3
}

// leb128Encode encodes v as a minimal LEB128 byte sequence.
func leb128Encode(v uint64) []byte {
	if v == 0 {
		return []byte{0x00}
	}
	var out []byte
	for v > 0 {
		b := byte(v & 0x7F)
		v >>= 7
		if v > 0 {
			b |= 0x80
		}
		out = append(out, b)
	}
	return out
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    Descriptor
		wantErr error
	}{
		// ----------------------------------------------------------------
		// Error cases
		// ----------------------------------------------------------------
		{
			name:    "empty payload",
			payload: []byte{},
			wantErr: ErrShortPayload,
		},
		{
			name:    "only aggregation header, no OBU data",
			payload: []byte{buildAggHdr(0, 0, 1, 0)},
			wantErr: ErrShortPayload,
		},
		{
			name: "truncated OBU: declared size exceeds payload",
			// W=1, single OBU with size=10 but only 3 payload bytes after size.
			payload: func() []byte {
				// W=0 (single, no size in agg header), obu_has_size_field=1, size=10
				hdr := buildOBUHdr(obuTypeFrame, false, true)
				size := leb128Encode(10) // claims 10 bytes
				body := []byte{0x01, 0x02, 0x03}
				p := []byte{buildAggHdr(0, 0, 0, 0), hdr}
				p = append(p, size...)
				p = append(p, body...)
				return p
			}(),
			wantErr: ErrTruncatedOBU,
		},
		{
			name: "invalid leb128 in W>0 size field",
			// W=2, first OBU size encoded with continuation bit never cleared.
			payload: func() []byte {
				hdr := buildAggHdr(0, 0, 2, 0)
				obuHdr := buildOBUHdr(obuTypeFrame, false, false)
				// bad leb128: continuation bit always set
				badLEB := []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80}
				p := []byte{hdr, obuHdr}
				p = append(p, badLEB...)
				return p
			}(),
			wantErr: ErrTruncatedOBU,
		},
		// ----------------------------------------------------------------
		// Z=1: continuation
		// ----------------------------------------------------------------
		{
			name:    "Z=1 continuation packet",
			payload: []byte{buildAggHdr(1, 0, 0, 0), 0x00},
			want:    Descriptor{IsContinuation: true},
		},
		// ----------------------------------------------------------------
		// Single OBU, no extension header (W=0, obu_has_size_field=1)
		// ----------------------------------------------------------------
		{
			name: "single OBU_TEMPORAL_DELIMITER, W=0",
			payload: func() []byte {
				hdr := buildOBUHdr(obuTypeTemporalDelimiter, false, true)
				size := leb128Encode(0)
				return append([]byte{buildAggHdr(0, 0, 0, 0), hdr}, size...)
			}(),
			want: Descriptor{
				// No layer info from temporal delimiter alone.
				HasLayerInfo: false,
				IsKeyframe:   false,
			},
		},
		{
			name: "single OBU_SEQUENCE_HEADER triggers keyframe",
			payload: func() []byte {
				body := []byte{0xAA, 0xBB} // arbitrary sequence header body
				hdr := buildOBUHdr(obuTypeSequenceHeader, false, true)
				size := leb128Encode(uint64(len(body)))
				p := []byte{buildAggHdr(0, 0, 0, 0), hdr}
				p = append(p, size...)
				p = append(p, body...)
				return p
			}(),
			want: Descriptor{
				IsKeyframe:   true,
				HasLayerInfo: false,
			},
		},
		// ----------------------------------------------------------------
		// Single OBU with extension header
		// ----------------------------------------------------------------
		{
			name: "single OBU with extension header, W=0",
			payload: func() []byte {
				ext := buildExtHdr(2, 1) // temporal=2, spatial=1
				body := []byte{0xCC}
				hdr := buildOBUHdr(obuTypeFrame, true, true)
				// obu_size counts bytes after the full OBU header (hdr + ext).
				size := leb128Encode(uint64(len(body)))
				p := []byte{buildAggHdr(0, 0, 0, 0), hdr, ext}
				p = append(p, size...)
				p = append(p, body...)
				return p
			}(),
			want: Descriptor{
				TemporalID:   2,
				SpatialID:    1,
				HasLayerInfo: true,
			},
		},
		// ----------------------------------------------------------------
		// Multiple OBUs: sequence_header + frame (W=2)
		// ----------------------------------------------------------------
		{
			name: "W=2: sequence_header then frame with extension",
			payload: func() []byte {
				// OBU 1: sequence_header, no extension, no size field
				seqHdr := buildOBUHdr(obuTypeSequenceHeader, false, false)
				seqBody := []byte{0x01, 0x02}

				// OBU 2 (last): frame with extension
				ext := buildExtHdr(1, 0)
				frameHdr := buildOBUHdr(obuTypeFrame, true, false)
				frameBody := []byte{0x03, 0x04}

				aggHdr := buildAggHdr(0, 0, 2, 0)
				// W=2: first OBU has leb128 size, last OBU consumes remainder.
				obu1Size := leb128Encode(uint64(1 + len(seqBody))) // header + body

				p := []byte{aggHdr}
				p = append(p, obu1Size...)
				p = append(p, seqHdr)
				p = append(p, seqBody...)
				p = append(p, frameHdr, ext)
				p = append(p, frameBody...)
				return p
			}(),
			want: Descriptor{
				TemporalID:   1,
				SpatialID:    0,
				IsKeyframe:   true,
				HasLayerInfo: true,
			},
		},
		// ----------------------------------------------------------------
		// W=0 with multiple OBUs each having obu_has_size_field=1
		// ----------------------------------------------------------------
		{
			name: "W=0: two OBUs, sequence_header + frame with extension",
			payload: func() []byte {
				// OBU 1: sequence_header with size field
				seqBody := []byte{0xAA}
				seqHdr := buildOBUHdr(obuTypeSequenceHeader, false, true)
				seqSize := leb128Encode(uint64(len(seqBody)))

				// OBU 2: frame with extension and size field
				ext := buildExtHdr(0, 2)
				frameBody := []byte{0xBB}
				frameHdr := buildOBUHdr(obuTypeFrame, true, true)
				// obu_size counts bytes after the full OBU header (hdr + ext).
				frameSize := leb128Encode(uint64(len(frameBody)))

				aggHdr := buildAggHdr(0, 0, 0, 0)
				p := []byte{aggHdr, seqHdr}
				p = append(p, seqSize...)
				p = append(p, seqBody...)
				p = append(p, frameHdr, ext)
				p = append(p, frameSize...)
				p = append(p, frameBody...)
				return p
			}(),
			want: Descriptor{
				TemporalID:   0,
				SpatialID:    2,
				IsKeyframe:   true,
				HasLayerInfo: true,
			},
		},
		// ----------------------------------------------------------------
		// OBU_TEMPORAL_DELIMITER only: HasLayerInfo must be false
		// ----------------------------------------------------------------
		{
			name: "OBU_TEMPORAL_DELIMITER only packet, HasLayerInfo false",
			payload: func() []byte {
				hdr := buildOBUHdr(obuTypeTemporalDelimiter, false, true)
				size := leb128Encode(0)
				return append([]byte{buildAggHdr(0, 0, 0, 0), hdr}, size...)
			}(),
			want: Descriptor{HasLayerInfo: false, IsKeyframe: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse(tt.payload)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("Parse() error = %v, wantErr %v", err, tt.wantErr)
				}
				return
			}

			if err != nil {
				t.Errorf("Parse() unexpected error: %v", err)
				return
			}

			if got != tt.want {
				t.Errorf("Parse() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
