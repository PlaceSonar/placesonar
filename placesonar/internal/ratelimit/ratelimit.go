// Package ratelimit limits the request rate per key (shop, client IP).
//
// It lives in memory on purpose: no round trip, and it keeps protecting Photon
// when Redis is down. With several instances, each one applies the full rate.
package ratelimit

import (
	"sync"
	"time"
)

// burstFactor: an idle key may send this many seconds of its rate at once.
const burstFactor = 2

// sweepInterval is how often the idle keys are forgotten.
const sweepInterval = time.Minute

// Limiter is a set of token buckets. A nil Limiter allows everything.
type Limiter struct {
	rate  float64 // per second
	burst float64
	now   func() time.Time

	mu        sync.Mutex
	buckets   map[string]*bucket
	nextSweep time.Time
}

type bucket struct {
	tokens   float64
	updated  time.Time
	reported time.Time // last time a rejection was reported
}

// New builds a Limiter of perSecond requests per key; 0 disables it.
func New(perSecond int) *Limiter {
	if perSecond <= 0 {
		return nil
	}
	return &Limiter{
		rate:    float64(perSecond),
		burst:   float64(perSecond * burstFactor),
		now:     time.Now,
		buckets: make(map[string]*bucket),
	}
}

// Allow counts one request for key. report is true at most once a minute per
// key, on a rejection: it tells the caller to log it without flooding the logs.
func (l *Limiter) Allow(key string) (ok, report bool) {
	if l == nil {
		return true, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.sweep(now)
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, updated: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.updated).Seconds()*l.rate)
	b.updated = now
	if b.tokens >= 1 {
		b.tokens--
		return true, false
	}
	if now.Sub(b.reported) >= time.Minute {
		b.reported = now
		return false, true
	}
	return false, false
}

// sweep forgets the keys idle for sweepInterval: their bucket is full again.
func (l *Limiter) sweep(now time.Time) {
	if now.Before(l.nextSweep) {
		return
	}
	l.nextSweep = now.Add(sweepInterval)
	for k, b := range l.buckets {
		if now.Sub(b.updated) >= sweepInterval {
			delete(l.buckets, k)
		}
	}
}
