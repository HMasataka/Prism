package av1

import "errors"

// ErrInvalidLEB128 is returned when a LEB128-encoded value exceeds 8 bytes or the input is empty.
var ErrInvalidLEB128 = errors.New("av1: invalid LEB128 encoding")

// decodeLEB128 decodes an unsigned LEB128-encoded integer from data.
// It returns the decoded value, the number of bytes consumed, and any error.
// Returns ErrInvalidLEB128 if the encoding exceeds 8 bytes or data is empty.
func decodeLEB128(data []byte) (value uint64, bytesRead int, err error) {
	if len(data) == 0 {
		return 0, 0, ErrInvalidLEB128
	}

	var result uint64
	for i, b := range data {
		if i >= 8 {
			return 0, 0, ErrInvalidLEB128
		}
		result |= uint64(b&0x7F) << (7 * uint(i))
		if b&0x80 == 0 {
			return result, i + 1, nil
		}
	}

	// Reached end of data with continuation bit still set.
	return 0, 0, ErrInvalidLEB128
}
