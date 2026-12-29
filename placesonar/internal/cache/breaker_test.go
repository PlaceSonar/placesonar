package cache

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestBreakerOpensThenRecovers(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	c := New(mr.Addr(), 0, time.Hour, time.Minute)
	c.Set(ctx, "k", []byte("v"))

	mr.SetError("LOADING")
	for range breakerThreshold {
		if c.Get(ctx, "k").Hit {
			t.Fatal("HIT while Redis fails")
		}
	}
	mr.SetError("")
	if c.available() || c.Get(ctx, "k").Hit {
		t.Fatal("Redis must be left alone during the cooldown")
	}

	c.openUntil.Store(0) // end of the cooldown
	if !c.Get(ctx, "k").Hit || c.failures.Load() != 0 {
		t.Fatal("the cache must resume once Redis is back")
	}
}

// Missing keys and clients that leave are not Redis failures.
func TestBreakerIgnoresMissesAndCancellations(t *testing.T) {
	c := New(miniredis.RunT(t).Addr(), 0, time.Hour, time.Minute)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, ctx := range map[string]context.Context{"missing key": context.Background(), "client gone": cancelled} {
		for range 2 * breakerThreshold {
			c.Get(ctx, "missing")
		}
		if !c.available() {
			t.Fatalf("%s: breaker opened without any Redis failure", name)
		}
	}
}
