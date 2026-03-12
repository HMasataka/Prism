//go:build !recording

package server

import "net/http"

// registerRecordingRoutes is a no-op when the recording build tag is absent.
func (s *Server) registerRecordingRoutes(_ *http.ServeMux) {}
