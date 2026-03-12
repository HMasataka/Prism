package room

import (
	"testing"

	"github.com/HMasataka/Prism/pkg/config"
)

// defaultTestConfig returns a minimal ServerConfig for use in tests.
func defaultTestConfig(t *testing.T) *config.ServerConfig {
	t.Helper()
	cfg := config.DefaultConfig()
	return &cfg
}

// TestRoomManager_GetOrCreate_SameRoomIDReturnsSameRoom verifies that calling
// GetOrCreate twice with the same roomID returns the identical Room pointer.
func TestRoomManager_GetOrCreate_SameRoomIDReturnsSameRoom(t *testing.T) {
	// Given: a RoomManager.
	rm := NewRoomManager(defaultTestConfig(t))

	// When: GetOrCreate is called twice with the same roomID.
	room1, err := rm.GetOrCreate("room-a")
	if err != nil {
		t.Fatalf("first GetOrCreate failed: %v", err)
	}
	room2, err := rm.GetOrCreate("room-a")
	if err != nil {
		t.Fatalf("second GetOrCreate failed: %v", err)
	}

	// Then: both calls return the same Room pointer.
	if room1 != room2 {
		t.Errorf("expected same Room pointer for identical roomID, got different pointers")
	}
}

// TestRoomManager_GetOrCreate_DifferentRoomIDsReturnDifferentRooms verifies
// that GetOrCreate with distinct roomIDs produces distinct Room instances.
func TestRoomManager_GetOrCreate_DifferentRoomIDsReturnDifferentRooms(t *testing.T) {
	// Given: a RoomManager.
	rm := NewRoomManager(defaultTestConfig(t))

	// When: GetOrCreate is called with two different roomIDs.
	roomA, err := rm.GetOrCreate("room-a")
	if err != nil {
		t.Fatalf("GetOrCreate(room-a) failed: %v", err)
	}
	roomB, err := rm.GetOrCreate("room-b")
	if err != nil {
		t.Fatalf("GetOrCreate(room-b) failed: %v", err)
	}

	// Then: the two rooms are distinct instances.
	if roomA == roomB {
		t.Errorf("expected different Room pointers for different roomIDs, got the same pointer")
	}
}

// TestRoomManager_GetOrCreate_RoomHasCorrectID verifies that the returned Room
// carries the roomID it was created with.
func TestRoomManager_GetOrCreate_RoomHasCorrectID(t *testing.T) {
	tests := []struct {
		name   string
		roomID string
	}{
		{"simple id", "room-1"},
		{"uuid-style id", "550e8400-e29b-41d4-a716-446655440000"},
		{"empty-like id", ""},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// Given: a RoomManager.
			rm := NewRoomManager(defaultTestConfig(t))

			// When: GetOrCreate is called.
			room, err := rm.GetOrCreate(tc.roomID)
			if err != nil {
				t.Fatalf("GetOrCreate failed: %v", err)
			}

			// Then: the Room's ID matches the requested roomID.
			if room.ID != tc.roomID {
				t.Errorf("Room.ID: got %q, want %q", room.ID, tc.roomID)
			}
		})
	}
}
