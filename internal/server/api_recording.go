//go:build recording

package server

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

// registerRecordingRoutes registers the recording REST endpoints with optional auth middleware.
func (s *Server) registerRecordingRoutes(mux *http.ServeMux) {
	wrap := func(h http.HandlerFunc) http.Handler {
		if s.verifier != nil {
			return s.requireAuth(h)
		}
		return h
	}
	mux.Handle("POST /api/rooms/{id}/recording/start", wrap(s.handleStartRecording))
	mux.Handle("POST /api/rooms/{id}/recording/stop", wrap(s.handleStopRecording))
	mux.Handle("GET /api/rooms/{id}/recording/status", wrap(s.handleRecordingStatus))
}

// handleStartRecording handles POST /api/rooms/{id}/recording/start.
func (s *Server) handleStartRecording(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	room, ok := s.roomManager.FindRoom(id)
	if !ok {
		jsonError(w, "room not found", http.StatusNotFound)
		return
	}

	if s.roomManager.CountRecording() >= s.cfg.Recording.MaxConcurrent {
		jsonError(w, "max concurrent recordings reached", http.StatusTooManyRequests)
		return
	}

	if err := room.StartRecording(s.cfg.Recording); err != nil {
		if strings.Contains(err.Error(), "already in progress") {
			slog.Error("start recording conflict", "roomID", id, "error", err)
			jsonError(w, "recording already in progress", http.StatusConflict)
		} else {
			slog.Error("start recording failed", "roomID", id, "error", err)
			jsonError(w, "internal server error", http.StatusInternalServerError)
		}
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "recording"}) //nolint:errcheck
}

// handleStopRecording handles POST /api/rooms/{id}/recording/stop.
func (s *Server) handleStopRecording(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	room, ok := s.roomManager.FindRoom(id)
	if !ok {
		jsonError(w, "room not found", http.StatusNotFound)
		return
	}

	if err := room.StopRecording(); err != nil {
		slog.Error("stop recording failed", "roomID", id, "error", err)
		jsonError(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "stopped"}) //nolint:errcheck
}

// handleRecordingStatus handles GET /api/rooms/{id}/recording/status.
func (s *Server) handleRecordingStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	room, ok := s.roomManager.FindRoom(id)
	if !ok {
		jsonError(w, "room not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"recording": room.IsRecording()}) //nolint:errcheck
}
