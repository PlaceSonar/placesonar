// Package cache wraps the Redis cache (sorted list of candidates) with a
// negative sentinel and a key versioned by the scoring scheme. See SPEC §10.
package cache

import (
	"context"
	"errors"
	"log"
	"strings"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

// emptyMarker is the sentinel stored for an empty result (negative cache).
const emptyMarker = "\x00empty"

// Result is the result of a cache read.
type Result struct {
	Hit   bool
	Empty bool
	Value []byte
}

// Circuit breaker: after breakerThreshold consecutive failures, Redis is left
// alone for breakerCooldown so that an outage does not slow every request down.
const (
	breakerThreshold = 3
	breakerCooldown  = 5 * time.Second
)

// Cache wraps a Redis client and the positive/negative TTLs.
type Cache struct {
	rdb    *redis.Client
	ttl    time.Duration
	negTTL time.Duration

	failures  atomic.Int32 // consecutive failures
	openUntil atomic.Int64 // unix nanoseconds; Redis is skipped until then
}

// New builds a Cache from the Redis address, the DB index and the
// positive/negative TTLs (0 = that kind of result is not cached).
//
// The cache is optional: failing fast matters more than reaching Redis at all
// costs. Without ContextTimeoutEnabled, go-redis ignores the deadline of the
// caller on reads and writes (3 s each by default); and its default retries use
// up the whole deadline when Redis is down.
func New(addr string, db int, ttl, negTTL time.Duration) *Cache {
	rdb := redis.NewClient(&redis.Options{
		Addr:                  addr,
		DB:                    db,
		ContextTimeoutEnabled: true,
		MaxRetries:            -1,
		DialTimeout:           200 * time.Millisecond,
		DialerRetries:         1,
		DialerRetryTimeout:    time.Millisecond,
	})
	return &Cache{
		rdb:    rdb,
		ttl:    ttl,
		negTTL: negTTL,
	}
}

// Get reads an entry. Redis error → Hit:false (degrade to Photon);
// value == emptyMarker → Empty:true.
func (c *Cache) Get(ctx context.Context, key string) Result {
	if !c.available() {
		return Result{Hit: false}
	}
	val, err := c.rdb.Get(ctx, key).Bytes()
	c.record(err)
	if err != nil {
		// Missing key (redis.Nil) or Redis unavailable: we degrade to Photon
		// in both cases.
		return Result{Hit: false}
	}
	// Entries written before the TTL was set to 0 are ignored too.
	if string(val) == emptyMarker {
		return Result{Hit: c.negTTL > 0, Empty: c.negTTL > 0}
	}
	if c.ttl <= 0 {
		return Result{Hit: false}
	}
	return Result{Hit: true, Value: val}
}

// Set writes a positive entry (best-effort, positive TTL).
func (c *Cache) Set(ctx context.Context, key string, val []byte) {
	c.set(ctx, key, val, c.ttl)
}

// SetBriefly writes a positive entry with the negative TTL, for a result that may
// soon be better.
func (c *Cache) SetBriefly(ctx context.Context, key string, val []byte) {
	c.set(ctx, key, val, min(c.ttl, c.negTTL))
}

// SetEmpty writes a negative sentinel (best-effort, negative TTL).
func (c *Cache) SetEmpty(ctx context.Context, key string) {
	c.set(ctx, key, emptyMarker, c.negTTL)
}

// set writes an entry. Best-effort: a Redis error must not fail the request.
// A TTL of 0 disables the cache; for Redis, it would mean "keep forever".
func (c *Cache) set(ctx context.Context, key string, val any, ttl time.Duration) {
	if ttl <= 0 || !c.available() {
		return
	}
	c.record(c.rdb.Set(ctx, key, val, ttl).Err())
}

// available reports whether Redis may be called (circuit breaker closed).
func (c *Cache) available() bool {
	return time.Now().UnixNano() >= c.openUntil.Load()
}

// record feeds the circuit breaker with the outcome of a Redis call. A missing
// key is a success; a call cancelled by the client says nothing about Redis.
func (c *Cache) record(err error) {
	switch {
	case err == nil, errors.Is(err, redis.Nil):
		if c.failures.Swap(0) >= breakerThreshold {
			log.Printf("placesonar: redis is back, cache enabled")
		}
	case errors.Is(err, context.Canceled):
	default:
		if n := c.failures.Add(1); n >= breakerThreshold {
			c.openUntil.Store(time.Now().Add(breakerCooldown).UnixNano())
			if n == breakerThreshold {
				log.Printf("placesonar: redis unavailable, cache bypassed: %v", err)
			}
		}
	}
}

// Ping checks Redis availability (for /health).
func (c *Cache) Ping(ctx context.Context) error {
	return c.rdb.Ping(ctx).Err()
}

// Key builds the cache key WITHOUT limit. SIMPLE normalization
// (ToLower + collapse whitespace), NOT textnorm.Normalize. Format:
// "psn:<version>:<normQ>|<lang>|<cc>".
func Key(version, q, lang, countrycode string) string {
	// SIMPLE normalization: lowercase + collapsed whitespace. NOT textnorm
	// (Photon receives the raw q; two distinct raw q values must not
	// collide). No limit in the key.
	normQ := strings.ToLower(strings.Join(strings.Fields(q), " "))
	return "psn:" + version + ":" + normQ + "|" + lang + "|" + countrycode
}
