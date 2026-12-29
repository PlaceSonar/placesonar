package server

import (
	"errors"
	"log"
	"net/http"
	"net/netip"
	"time"

	"placesonar/internal/auth"
	"placesonar/internal/ratelimit"
)

// cors lets any page read the responses, errors included. "*" is safe here:
// there are no cookies, and a browser token only works from the origin it was
// signed for. A preflight request cannot carry the token, so it is answered
// before the authentication.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Expose-Headers", "Retry-After")
		if r.Method == http.MethodOptions {
			h.Set("Access-Control-Allow-Methods", "GET")
			h.Set("Access-Control-Allow-Headers", "X-PlaceSonar-Token, Content-Type")
			h.Set("Access-Control-Max-Age", "86400")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// limitRate applies the quotas to browser tokens: per client IP, then per shop.
// It runs after the authentication, so nobody can use up the quota of a shop
// without one of its tokens. Server tokens are exempt: a backend legitimately
// sends the requests of many customers from one address.
func (s *Server) limitRate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := auth.FromContext(r.Context())
		if p == nil || p.Aud == "server" {
			next.ServeHTTP(w, r)
			return
		}
		shop := p.Sid.String()
		if shop == "" {
			shop = p.O
		}
		if ip, ok := publicIP(auth.ClientIP(r)); ok && !allow(w, s.perIP, ip, "one client IP", shop) {
			return
		}
		if !allow(w, s.perShop, shop, "the shop", shop) {
			return
		}
		next.ServeHTTP(w, r)
	})
}

// allow answers 429 and returns false when key is over its quota.
func allow(w http.ResponseWriter, l *ratelimit.Limiter, key, who, shop string) bool {
	ok, report := l.Allow(key)
	if ok {
		return true
	}
	if report {
		log.Printf("placesonar: rate limit reached by %s (shop %q)", who, shop)
	}
	w.Header().Set("Retry-After", "1")
	writeError(w, http.StatusTooManyRequests, "too many requests")
	return false
}

// publicIP returns the key of a client address, and false when it is not a
// public one: a proxy that does not send X-Real-IP makes every customer look
// like the same private address, and limiting it would block them all.
// IPv6 clients own a whole /64.
func publicIP(raw string) (string, bool) {
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return "", false
	}
	ip = ip.Unmap().WithZone("")
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
		return "", false
	}
	if ip.Is6() {
		prefix, _ := ip.Prefix(64)
		return prefix.String(), true
	}
	return ip.String(), true
}

// slotWait is how long a search waits for a free slot. Short: beyond that,
// Photon is saturated, and queueing would only make every answer too late.
const slotWait = 300 * time.Millisecond

// errBusy: no slot was free within slotWait.
var errBusy = errors.New("too many searches in progress")

// acquireSlot takes one of the slots that cap the concurrent searches, all
// clients included. Photon goes on with a search its client gave up on: without
// a cap, an overload lasts well after its cause.
func (s *Server) acquireSlot() bool {
	if s.slots == nil {
		return true
	}
	select {
	case s.slots <- struct{}{}:
		return true
	default:
	}
	timer := time.NewTimer(slotWait)
	defer timer.Stop()
	select {
	case s.slots <- struct{}{}:
		return true
	case <-timer.C:
	}
	// Once a minute at most.
	now, last := time.Now().Unix(), s.busyLogged.Load()
	if now-last >= 60 && s.busyLogged.CompareAndSwap(last, now) {
		log.Printf("placesonar: %d searches already in progress, new ones are rejected (503)", cap(s.slots))
	}
	return false
}

func (s *Server) releaseSlot() {
	if s.slots != nil {
		<-s.slots
	}
}
