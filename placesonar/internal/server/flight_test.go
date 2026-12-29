package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"placesonar/internal/auth"
	"placesonar/internal/cache"
	"placesonar/internal/photon"
)

// get sends an authenticated request that ctx can cancel.
func get(t *testing.T, s *Server, ctx context.Context, q string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q="+url.QueryEscape(q), nil).WithContext(ctx)
	req.Header.Set("X-PlaceSonar-Token", serverToken(t))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// eventually waits for a condition reached by another goroutine.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// The first client leaves (next keystroke) while another waits for the same
// search: the other one must get its answer.
func TestSingleflight_ClientLeaving(t *testing.T) {
	release := make(chan struct{})
	s, stub := newStack(t, miniredis.RunT(t).Addr(), func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
			streets(1)(w, r)
		case <-r.Context().Done():
		}
	})
	ctx, leave := context.WithCancel(context.Background())
	first, second := make(chan struct{}), make(chan int, 1)
	go func() { defer close(first); get(t, s, ctx, "rue") }()
	eventually(t, "search started", func() bool { return len(stub.calls()) == 1 })
	go func() { second <- get(t, s, context.Background(), "rue").Code }()
	time.Sleep(50 * time.Millisecond) // the second one joins the search

	leave()
	select {
	case <-first:
	case <-time.After(500 * time.Millisecond):
		t.Error("the client that left is still being served")
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	if code := <-second; code != http.StatusOK {
		t.Errorf("the other client got %d, want 200", code)
	}
	if n := len(stub.calls()); n != 1 {
		t.Errorf("Photon called %d times, want 1", n)
	}
}

// An incomplete result is served, not kept: the next request searches again.
func TestCache_IncompleteResultIsNotKept(t *testing.T) {
	for name, primary := range map[string]http.HandlerFunc{"some results": streets(1), "no result": answer(`{"features":[]}`)} {
		t.Run(name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			s, _ := newStack(t, mr.Addr(), func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("q") == "rue a" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				primary(w, r)
			})
			if code, _ := call(t, s, "q=12+rue+a"); code >= 300 {
				t.Fatalf("status %d", code)
			}
			if keys := mr.Keys(); len(keys) != 0 {
				t.Errorf("incomplete result cached: %v", keys)
			}
		})
	}
}

// Once every slot is taken, a new search is rejected quickly, cached answers are
// still served, and everything is back as soon as a slot is free.
func TestConcurrencyCap(t *testing.T) {
	block := make(chan struct{})
	ps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "cached" {
			<-block
		}
		streets(1)(w, r)
	}))
	t.Cleanup(ps.Close)
	cfg := testConfig(ps.URL)
	cfg.PhotonConcurrency, cfg.PhotonTimeout = 2, 5*time.Second
	s := New(cfg, auth.NewVerifier(testSecret, ""), photon.NewClient(ps.URL, 5*time.Second, 20, nil, nil),
		cache.New(miniredis.RunT(t).Addr(), 0, time.Hour, time.Minute))
	ctx := context.Background()
	get(t, s, ctx, "cached")
	s.writes.Wait()

	codes := make(chan int, 2)
	for _, q := range []string{"a", "b"} {
		go func() { codes <- get(t, s, ctx, q).Code }()
	}
	eventually(t, "slots taken", func() bool { return len(s.slots) == 2 })

	start := time.Now()
	rec := get(t, s, ctx, "c")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("no free slot: got %d %v, want 503 with Retry-After", rec.Code, rec.Header())
	}
	if d := time.Since(start); d < slotWait || d > slotWait+time.Second {
		t.Errorf("rejected after %v, want about %v", d, slotWait)
	}
	if rec := get(t, s, ctx, "cached"); rec.Code != http.StatusOK {
		t.Errorf("cached answer: got %d, want 200", rec.Code)
	}

	// A search waiting for a slot gets the first one released.
	waiting := make(chan int, 1)
	go func() { waiting <- get(t, s, ctx, "d").Code }()
	time.Sleep(50 * time.Millisecond)
	close(block)
	for _, code := range []int{<-codes, <-codes, <-waiting} {
		if code != http.StatusOK {
			t.Errorf("got %d, want 200", code)
		}
	}
	eventually(t, "slots released", func() bool { return len(s.slots) == 0 })
}

// A search runs outside the goroutine of the request: a panic there would stop
// the whole service.
func TestContain(t *testing.T) {
	if _, err := contain(func() (flightResult, error) { panic("boom") }); err == nil {
		t.Error("a panic must become an error")
	}
	if res, err := contain(func() (flightResult, error) { return flightResult{photonMS: 7}, nil }); err != nil || res.photonMS != 7 {
		t.Errorf("got %+v, %v", res, err)
	}
}
