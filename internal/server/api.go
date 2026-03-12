package server

import (
	"encoding/json"
	"net/http"

	"github.com/HMasataka/Prism/internal/room"
)

// handleListRooms handles GET /api/rooms — returns JSON array of all rooms.
func (s *Server) handleListRooms(w http.ResponseWriter, r *http.Request) {
	infos := s.roomManager.ListRooms()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(infos)
}

// jsonError writes a JSON error response.
func jsonError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// handleGetRoom handles GET /api/rooms/{id} — returns a single room or 404.
func (s *Server) handleGetRoom(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	info, ok := s.roomManager.GetRoom(id)
	if !ok {
		jsonError(w, "room not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

// handleCreateRoom handles POST /api/rooms — creates a room and returns 201.
func (s *Server) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		req.ID = generateID()
	}
	rm, err := s.roomManager.GetOrCreate(req.ID)
	if err != nil {
		jsonError(w, "failed to create room", http.StatusInternalServerError)
		return
	}
	info := room.RoomInfo{ID: rm.ID, PeerCount: rm.PeerCount()}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(info)
}

// handleDeleteRoom handles DELETE /api/rooms/{id} — deletes a room or returns 404.
func (s *Server) handleDeleteRoom(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.roomManager.DeleteRoom(id) {
		jsonError(w, "room not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "deleted"})
}
