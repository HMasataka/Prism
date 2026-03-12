package room

import (
	"context"
	"log/slog"
	"sync"

	"github.com/HMasataka/Prism/pkg/config"
)

// RoomManager manages the lifecycle of Rooms.
type RoomManager struct {
	mu    sync.RWMutex
	rooms map[string]*Room
	cfg   *config.ServerConfig
}

// NewRoomManager creates a RoomManager with the given configuration.
func NewRoomManager(cfg *config.ServerConfig) *RoomManager {
	return &RoomManager{
		rooms: make(map[string]*Room),
		cfg:   cfg,
	}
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
	rm.rooms[roomID] = r
	slog.Info("room created", "roomID", roomID)

	// Monitor Room context; remove the room when all Peers have left.
	go func() {
		<-r.ctx.Done()
		rm.removeRoom(roomID)
	}()

	return r, nil
}

// removeRoom deletes the room from the manager's map.
func (rm *RoomManager) removeRoom(roomID string) {
	rm.mu.Lock()
	defer rm.mu.Unlock()
	delete(rm.rooms, roomID)
	slog.Info("room removed", "roomID", roomID)
}
