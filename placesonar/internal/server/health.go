package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// healthTimeout bounds each /health probe (Redis, Photon). Short: /health must
// respond fast and never block (SPEC ADAPTATION 5).
const healthTimeout = 500 * time.Millisecond

// healthResponse is the JSON body of /health.
type healthResponse struct {
	Status string `json:"status"`
	Redis  string `json:"redis"`
	Photon string `json:"photon"`
	BAN    string `json:"ban,omitempty"` // absent when disabled
}

// handleHealth handles GET /health: ping Redis + GET {PHOTON_URL}/status.
// 503 if Photon is down. Redis is only a cache, the service answers without it:
// its outage is reported ("degraded") with a 200, or a load balancer would take
// a working service out.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	resp := healthResponse{Status: "ok", Redis: "ok", Photon: "ok"}
	status := http.StatusOK

	// Redis probe (short timeout).
	rctx, rcancel := context.WithTimeout(r.Context(), healthTimeout)
	if err := s.cache.Ping(rctx); err != nil {
		resp.Redis = err.Error()
		resp.Status = "degraded"
	}
	rcancel()

	// BAN probe: like Redis, the service answers without it.
	if s.ban != nil {
		resp.BAN = "ok"
		bctx, bcancel := context.WithTimeout(r.Context(), healthTimeout)
		if err := s.ban.Ping(bctx); err != nil {
			resp.BAN = err.Error()
			resp.Status = "degraded"
		}
		bcancel()
	}

	// Photon probe: GET {PhotonURL}/status (short timeout).
	if err := s.pingPhoton(r.Context()); err != nil {
		resp.Photon = err.Error()
		resp.Status = "unavailable"
		status = http.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// pingPhoton queries {PhotonURL}/status with a short timeout. Any error
// (network, status != 2xx) is returned; no panic possible even if Photon is
// down.
func (s *Server) pingPhoton(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, healthTimeout)
	defer cancel()

	url := trimTrailingSlash(s.cfg.PhotonURL) + "/status"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}

	client := &http.Client{Timeout: healthTimeout}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return &statusError{code: res.StatusCode}
	}
	return nil
}

// trimTrailingSlash removes trailing '/' from a base URL.
func trimTrailingSlash(u string) string {
	for len(u) > 0 && u[len(u)-1] == '/' {
		u = u[:len(u)-1]
	}
	return u
}

// statusError describes a non-2xx HTTP status returned by Photon's /status.
type statusError struct{ code int }

func (e *statusError) Error() string {
	return "photon status " + strconv.Itoa(e.code)
}
