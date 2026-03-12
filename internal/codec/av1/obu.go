// Package av1 implements AV1 RTP payload parsing as specified by RFC 9520.
package av1

import "errors"

// ErrShortPayload is returned when the payload is too short to parse.
var ErrShortPayload = errors.New("av1: payload too short")

// ErrTruncatedOBU is returned when an OBU's declared size exceeds the remaining payload.
var ErrTruncatedOBU = errors.New("av1: truncated OBU")

// OBU type constants (AV1 spec Table 6).
const (
	obuTypeSequenceHeader     = 1
	obuTypeTemporalDelimiter  = 2
	obuTypeFrameHeader        = 3
	obuTypeMetadata           = 5
	obuTypeFrame              = 6
	obuTypeRedundantFrameHeader = 7
	obuTypePadding            = 15
)

// Descriptor holds the parsed fields extracted from an AV1 RTP payload.
type Descriptor struct {
	TemporalID     uint8
	SpatialID      uint8
	IsKeyframe     bool
	HasLayerInfo   bool
	IsContinuation bool
}

// Parse parses the AV1 RTP payload descriptor (Aggregation Header) and
// the OBU headers within payload, returning a Descriptor.
// It performs zero allocations and returns a named error for malformed input.
func Parse(payload []byte) (Descriptor, error) {
	if len(payload) == 0 {
		return Descriptor{}, ErrShortPayload
	}

	// --- Aggregation Header (RFC 9520 §4.2) ---
	//  0 1 2 3 4 5 6 7
	// +-+-+-+-+-+-+-+-+
	// |Z|Y| W |N|-|-|-|
	// +-+-+-+-+-+-+-+-+
	aggHdr := payload[0]
	zFlag := (aggHdr >> 7) & 0x01 // continuation of previous packet
	yFlag := (aggHdr >> 6) & 0x01 // last OBU continues into next packet (unused in parsing)
	wField := (aggHdr >> 4) & 0x03 // number of OBUs in this packet (0 = unspecified)
	_ = yFlag

	if zFlag == 1 {
		return Descriptor{IsContinuation: true}, nil
	}

	idx := 1
	if idx >= len(payload) {
		return Descriptor{}, ErrShortPayload
	}

	var desc Descriptor
	obuIndex := 0

	for idx < len(payload) {
		obuIndex++

		// When W>0, the first W-1 OBUs have an explicit leb128 size prefix.
		// The last OBU (index W) consumes the remainder of the payload.
		// When W==0, every OBU must have obu_has_size_field=1.
		var obuPayload []byte
		var sizeFromAggHeader bool

		if wField > 0 && obuIndex < int(wField) {
			// Not the last OBU: read leb128 size from the aggregation layer.
			sz, n, err := decodeLEB128(payload[idx:])
			if err != nil {
				return Descriptor{}, ErrTruncatedOBU
			}
			idx += n
			end := idx + int(sz)
			if end > len(payload) {
				return Descriptor{}, ErrTruncatedOBU
			}
			obuPayload = payload[idx:end]
			idx = end
			sizeFromAggHeader = true
		} else {
			// Last OBU (or W==0): consumes the rest of the payload for now;
			// size will be determined from obu_has_size_field if W==0.
			obuPayload = payload[idx:]
			sizeFromAggHeader = false
		}

		// Parse OBU header.
		if len(obuPayload) == 0 {
			break
		}
		hdr := obuPayload[0]
		// forbidden_bit must be 0 (bit 7); skip silently.
		obuType := (hdr >> 3) & 0x0F
		obuExtensionFlag := (hdr >> 2) & 0x01
		obuHasSizeField := (hdr >> 1) & 0x01

		obuHdrSize := 1
		if obuExtensionFlag == 1 {
			if len(obuPayload) < 2 {
				return Descriptor{}, ErrShortPayload
			}
			extHdr := obuPayload[1]
			temporalID := (extHdr >> 5) & 0x07
			spatialID := (extHdr >> 3) & 0x03
			desc.TemporalID = temporalID
			desc.SpatialID = spatialID
			desc.HasLayerInfo = true
			obuHdrSize = 2
		}

		obuData := obuPayload[obuHdrSize:]

		// When W==0 or sizeFromAggHeader==false and obu_has_size_field==1,
		// read the OBU size to know where this OBU ends within the remainder.
		if !sizeFromAggHeader && obuHasSizeField == 1 {
			sz, n, err := decodeLEB128(obuData)
			if err != nil {
				return Descriptor{}, ErrTruncatedOBU
			}
			obuData = obuData[n:]
			if int(sz) > len(obuData) {
				return Descriptor{}, ErrTruncatedOBU
			}
			// Advance idx past this OBU: header + size bytes + obu body.
			obuBodyStart := idx + obuHdrSize + n
			idx = obuBodyStart + int(sz)
			obuData = obuData[:sz]
		} else if !sizeFromAggHeader {
			// W==0 but obu_has_size_field==0: consume remainder (valid only for
			// the last OBU in a packet).
			idx = len(payload)
		}

		// Keyframe detection: presence of OBU_SEQUENCE_HEADER.
		if obuType == obuTypeSequenceHeader {
			desc.IsKeyframe = true
		}

		// OBU_TEMPORAL_DELIMITER resets layer context but does not provide
		// layer info by itself.
		_ = obuData
	}

	return desc, nil
}
