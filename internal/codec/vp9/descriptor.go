// Package vp9 implements VP9 RTP payload descriptor parsing as specified by
// RFC 7741 Section 4.2.
package vp9

import "errors"

// ErrShortPayload is returned when the payload is too short to parse.
var ErrShortPayload = errors.New("vp9: payload too short")

// Descriptor holds the parsed fields of a VP9 RTP payload descriptor.
type Descriptor struct {
	PictureID    uint16
	HasPictureID bool
	TID          uint8 // Temporal Layer ID (0-7)
	SID          uint8 // Spatial Layer ID (0-3)
	D            bool  // inter-layer dependency
	HasLayerInfo bool  // L flag
	IsKeyframe   bool  // B=1 && P=0
	StartOfFrame bool  // B flag
	EndOfFrame   bool  // E flag
}

// Parse parses the VP9 RTP payload descriptor from the beginning of payload.
// It performs zero allocations and returns an error for malformed input.
func Parse(payload []byte) (Descriptor, error) {
	if len(payload) == 0 {
		return Descriptor{}, ErrShortPayload
	}

	var d Descriptor
	idx := 0

	// First byte: |I|P|L|F|B|E|V|Z|
	b0 := payload[idx]
	idx++

	hasI := b0&0x80 != 0 // bit 7
	hasP := b0&0x40 != 0 // bit 6
	hasL := b0&0x20 != 0 // bit 5
	// F (bit 4) and V (bit 2), Z (bit 1) are not stored in Descriptor
	startOfFrame := b0&0x08 != 0 // B flag, bit 3
	endOfFrame := b0&0x04 != 0   // E flag, bit 2

	d.StartOfFrame = startOfFrame
	d.EndOfFrame = endOfFrame
	d.IsKeyframe = startOfFrame && !hasP
	d.HasLayerInfo = hasL

	// PictureID field (I=1)
	if hasI {
		if idx >= len(payload) {
			return Descriptor{}, ErrShortPayload
		}
		pb := payload[idx]
		idx++
		if pb&0x80 != 0 {
			// 15-bit PictureID: M=1, next byte follows
			if idx >= len(payload) {
				return Descriptor{}, ErrShortPayload
			}
			d.PictureID = uint16(pb&0x7f)<<8 | uint16(payload[idx])
			idx++
		} else {
			// 7-bit PictureID
			d.PictureID = uint16(pb & 0x7f)
		}
		d.HasPictureID = true
	}

	// Layer indices (L=1): |TID|U|SID|D|
	if hasL {
		if idx >= len(payload) {
			return Descriptor{}, ErrShortPayload
		}
		lb := payload[idx]
		idx++
		d.TID = (lb >> 5) & 0x07 // bits 7-5
		d.SID = (lb >> 1) & 0x03 // bits 2-1
		d.D = lb&0x01 != 0        // bit 0
	}

	_ = idx // remaining bytes are codec payload, not parsed here
	return d, nil
}
