package av1

import (
	"errors"
	"testing"
)

func TestDecodeLEB128(t *testing.T) {
	tests := []struct {
		name          string
		data          []byte
		wantValue     uint64
		wantBytesRead int
		wantErr       error
	}{
		{
			name:          "single byte zero",
			data:          []byte{0x00},
			wantValue:     0,
			wantBytesRead: 1,
		},
		{
			name:          "single byte value 1",
			data:          []byte{0x01},
			wantValue:     1,
			wantBytesRead: 1,
		},
		{
			name:          "single byte max (127)",
			data:          []byte{0x7F},
			wantValue:     127,
			wantBytesRead: 1,
		},
		{
			name:          "two byte value 128",
			data:          []byte{0x80, 0x01},
			wantValue:     128,
			wantBytesRead: 2,
		},
		{
			name:          "two byte value 300",
			data:          []byte{0xAC, 0x02},
			wantValue:     300,
			wantBytesRead: 2,
		},
		{
			name:          "three byte value",
			data:          []byte{0xE5, 0x8E, 0x26},
			wantValue:     624485,
			wantBytesRead: 3,
		},
		{
			name: "exactly 8 bytes",
			// 56 bits all set (7 bits * 8 bytes) = 0x00FFFFFFFFFFFFFF
			data:          []byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x7F},
			wantValue:     0x00FFFFFFFFFFFFFF,
			wantBytesRead: 8,
		},
		{
			name:    "empty input",
			data:    []byte{},
			wantErr: errInvalidLEB128,
		},
		{
			name:    "nil input",
			data:    nil,
			wantErr: errInvalidLEB128,
		},
		{
			name:    "9 bytes exceeds limit",
			data:    []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01},
			wantErr: errInvalidLEB128,
		},
		{
			name:    "continuation bit never cleared",
			data:    []byte{0x80, 0x80, 0x80},
			wantErr: errInvalidLEB128,
		},
		{
			name:          "extra bytes after value are ignored",
			data:          []byte{0x05, 0xFF, 0xFF},
			wantValue:     5,
			wantBytesRead: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, bytesRead, err := decodeLEB128(tt.data)

			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("decodeLEB128() error = %v, wantErr %v", err, tt.wantErr)
				}
				return
			}

			if err != nil {
				t.Errorf("decodeLEB128() unexpected error: %v", err)
				return
			}
			if got != tt.wantValue {
				t.Errorf("decodeLEB128() value = %d, want %d", got, tt.wantValue)
			}
			if bytesRead != tt.wantBytesRead {
				t.Errorf("decodeLEB128() bytesRead = %d, want %d", bytesRead, tt.wantBytesRead)
			}
		})
	}
}
