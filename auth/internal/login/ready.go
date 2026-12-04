package login

import (
	"context"
	"io"
	"net/http"
	"time"
)

// Readiness includes the private backend so traffic is not sent to the gateway
// while its loopback-only storage sidecar is starting or restarting.
func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if s.verifier == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if s.proxy != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.LFSUpstreamURL+"/", nil)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		response, err := s.client.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.CopyN(io.Discard, response.Body, 8192)
		_ = response.Body.Close()
		if response.StatusCode != http.StatusOK {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}
