// Package server exposes the HTTP router and the /suggestion and /health
// handlers. See SPEC §11.
package server

import (
	"net/http"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/singleflight"

	"placesonar/internal/auth"
	"placesonar/internal/ban"
	"placesonar/internal/cache"
	"placesonar/internal/config"
	"placesonar/internal/photon"
	"placesonar/internal/ratelimit"
)

// Server holds the HTTP service dependencies. singleflight deduplicates
// identical concurrent Photon calls (anti cache-stampede).
type Server struct {
	cfg      config.Config
	verifier *auth.Verifier
	photon   *photon.Client
	ban      *ban.Client // nil when disabled
	cache    *cache.Cache
	sf       singleflight.Group
	writes   sync.WaitGroup // background cache writes
	perShop  *ratelimit.Limiter
	perIP    *ratelimit.Limiter

	slots      chan struct{} // concurrent searches; nil = no cap
	busyLogged atomic.Int64  // unix time of the last "no free slot" log

	photonErrors errorLog
	banErrors    errorLog
}

// maxRawQueryLen bounds the query string. A legitimate request is far below: q
// is limited to 120 characters (12 bytes each at most once URL-encoded).
const maxRawQueryLen = 4096

// New builds a Server from its dependencies.
func New(cfg config.Config, v *auth.Verifier, pc *photon.Client, c *cache.Cache) *Server {
	s := &Server{
		cfg:      cfg,
		verifier: v,
		photon:   pc,
		ban:      ban.NewClient(cfg.BANURL, cfg.BANTimeout),
		cache:    c,
		perShop:  ratelimit.New(cfg.RateShop),
		perIP:    ratelimit.New(cfg.RateIP),
	}
	if cfg.PhotonConcurrency > 0 {
		s.slots = make(chan struct{}, cfg.PhotonConcurrency)
	}
	return s
}

// Handler builds the mux: /suggestion (behind the auth middleware) and
// /health (no auth).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	// /suggestion: protected by the HMAC auth middleware (401 if invalid), then
	// by the quotas (429).
	suggestion := limitQuery(s.verifier.Middleware(s.limitRate(http.HandlerFunc(s.handleSuggestion))))
	if s.cfg.CORS {
		suggestion = cors(suggestion)
	}
	mux.Handle("/suggestion", suggestion)
	// /health: no auth (probes Redis + Photon).
	mux.HandleFunc("/health", s.handleHealth)
	return mux
}

// limitQuery rejects oversized query strings BEFORE anything parses them: the
// auth middleware reads ?t=, and parsing 1 MB of parameters allocates about 20
// times as much, without any token.
func limitQuery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.URL.RawQuery) > maxRawQueryLen {
			writeError(w, http.StatusRequestURITooLong, "query string too long")
			return
		}
		next.ServeHTTP(w, r)
	})
}
