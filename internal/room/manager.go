package room

import (
	"context"
	"log/slog"
	"sync"

	"github.com/HMasataka/Prism/pkg/config"
)

// RoomInfo holds summary information about a Room.
type RoomInfo struct {
	ID        string `json:"id"`
	PeerCount int    `json:"peer_count"`
}

// RoomManager manages the lifecycle of Rooms.
type RoomManager struct {
	mu               sync.RWMutex
	rooms            map[string]*Room
	cfg              *config.ServerConfig
	cascadeNotifier  CascadeNotifier
}

// NewRoomManager creates a RoomManager with the given configuration.
func NewRoomManager(cfg *config.ServerConfig) *RoomManager {
	return &RoomManager{
		rooms: make(map[string]*Room),
		cfg:   cfg,
	}
}

// SetCascadeNotifier sets the CascadeNotifier that is propagated to every newly
// created Room. Rooms that already exist are not affected.
func (rm *RoomManager) SetCascadeNotifier(n CascadeNotifier) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	rm.cascadeNotifier = n
}

// GetOrCreate returns an existing Room or creates a new one for the given roomID.
// Each Room has an independent lifecycle rooted at context.Background().
func (rm *RoomManager) GetOrCreate(roomID string) (*Room, error) {
	rm.mu.RLock()
	if r, ok := rm.rooms[roomID]; ok {
		rm.mu.RUnlock()
		return r, nil
	}
	rm.mu.RUnlock()

	rm.mu.Lock()
	defer rm.mu.Unlock()
	// Double-check after acquiring write lock.
	if r, ok := rm.rooms[roomID]; ok {
		return r, nil
	}

	r, err := NewRoom(roomID, rm.cfg, context.Background())
	if err != nil {
		return nil, err
	}
	if rm.cascadeNotifier != nil {
		r.SetCascadeNotifier(rm.cascadeNotifier)
	}
	rm.rooms[roomID] = r
	slog.Info("room created", "roomID", roomID)

	// Monitor Room context; remove the room when all Peers have left.
	go func() {
		<-r.ctx.Done()
		rm.removeRoom(roomID)
	}()

	return r, nil
}

// removeRoom deletes the room from the manager's map if it still exists.
func (rm *RoomManager) removeRoom(roomID string) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	if _, ok := rm.rooms[roomID]; !ok {
		return
	}
	delete(rm.rooms, roomID)
	slog.Info("room removed", "roomID", roomID)
}

// ListRooms returns summary information for all active rooms.
func (rm *RoomManager) ListRooms() []RoomInfo {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	infos := make([]RoomInfo, 0, len(rm.rooms))
	for id, r := range rm.rooms {
		infos = append(infos, RoomInfo{ID: id, PeerCount: r.PeerCount()})
	}
	return infos
}

// GetRoom returns summary information for a single room by ID.
// Returns false if the room does not exist.
func (rm *RoomManager) GetRoom(roomID string) (*RoomInfo, bool) {
	rm.mu.RLock()
	r, ok := rm.rooms[roomID]
	rm.mu.RUnlock()
	if !ok {
		return nil, false
	}
	info := &RoomInfo{ID: roomID, PeerCount: r.PeerCount()}
	return info, true
}

// FindRoom returns the Room for the given roomID.
// Returns false if the room does not exist.
func (rm *RoomManager) FindRoom(roomID string) (*Room, bool) {
	rm.mu.RLock()
	r, ok := rm.rooms[roomID]
	rm.mu.RUnlock()
	return r, ok
}

// CountRecording returns the number of rooms that are currently recording.
func (rm *RoomManager) CountRecording() int {
	rm.mu.RLock()
	defer rm.mu.RUnlock()
	count := 0
	for _, r := range rm.rooms {
		if r.IsRecording() {
			count++
		}
	}
	return count
}

// DeleteRoom removes all peers from the room and deletes it from the manager.
// Returns false if the room does not exist.
func (rm *RoomManager) DeleteRoom(roomID string) bool {
	rm.mu.RLock()
	r, ok := rm.rooms[roomID]
	rm.mu.RUnlock()
	if !ok {
		return false
	}

	// Collect peer IDs before removing to avoid holding locks during RemovePeer.
	r.mu.RLock()
	peerIDs := make([]string, 0, len(r.peers))
	for id := range r.peers {
		peerIDs = append(peerIDs, id)
	}
	r.mu.RUnlock()

	for _, peerID := range peerIDs {
		r.RemovePeer(peerID)
	}

	// Cancel the room context to unblock the monitor goroutine in GetOrCreate,
	// in case there were no peers (room created but never joined).
	r.cancel()

	rm.mu.Lock()
	delete(rm.rooms, roomID)
	rm.mu.Unlock()
	slog.Info("room deleted via API", "roomID", roomID)
	return true
}
