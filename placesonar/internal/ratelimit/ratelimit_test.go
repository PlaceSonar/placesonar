package ratelimit

import (
	"strconv"
	"sync"
	"testing"
	"time"
)

func newAt(perSecond int) (*Limiter, *time.Time) {
	l, now := New(perSecond), time.Unix(1_000_000, 0)
	l.now = func() time.Time { return now }
	return l, &now
}

// send counts the requests accepted out of n.
func send(l *Limiter, key string, n int) (accepted int) {
	for range n {
		if ok, _ := l.Allow(key); ok {
			accepted++
		}
	}
	return accepted
}

func TestRateAndBurst(t *testing.T) {
	l, now := newAt(20)
	if got := send(l, "a", 100); got != 40 {
		t.Fatalf("burst: %d accepted, want 40", got)
	}
	if got := send(l, "b", 100); got != 40 {
		t.Fatalf("another key must have its own quota: %d accepted, want 40", got)
	}
	*now = now.Add(time.Second)
	if got := send(l, "a", 100); got != 20 {
		t.Fatalf("after 1 s: %d accepted, want 20", got)
	}
	*now = now.Add(time.Hour)
	if got := send(l, "a", 100); got != 40 {
		t.Fatalf("after a long pause: %d accepted, want 40", got)
	}
}

func TestReportOncePerMinute(t *testing.T) {
	l, now := newAt(1)
	reports := func() (n int) {
		for range 50 {
			if _, report := l.Allow("a"); report {
				n++
			}
		}
		return n
	}
	if got := reports(); got != 1 {
		t.Fatalf("%d reports, want 1", got)
	}
	*now = now.Add(30 * time.Second)
	if got := reports(); got != 0 {
		t.Fatalf("%d reports 30 s later, want 0", got)
	}
	*now = now.Add(31 * time.Second)
	if got := reports(); got != 1 {
		t.Fatalf("%d reports a minute later, want 1", got)
	}
}

func TestIdleKeysAreForgotten(t *testing.T) {
	l, now := newAt(1)
	for i := range 1000 {
		l.Allow(strconv.Itoa(i))
	}
	*now = now.Add(2 * time.Minute)
	l.Allow("a")
	if len(l.buckets) != 1 {
		t.Fatalf("%d keys kept, want 1", len(l.buckets))
	}
}

func TestDisabled(t *testing.T) {
	if got := send(New(0), "a", 1000); got != 1000 {
		t.Fatalf("%d accepted, want 1000", got)
	}
}

func TestConcurrent(t *testing.T) {
	l, _ := newAt(20)
	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0
	for range 20 {
		wg.Go(func() {
			n := send(l, "a", 50)
			mu.Lock()
			total += n
			mu.Unlock()
		})
	}
	wg.Wait()
	if total != 40 {
		t.Fatalf("%d accepted, want 40", total)
	}
}
