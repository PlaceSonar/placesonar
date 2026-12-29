package server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"placesonar/internal/auth"
	"placesonar/internal/cache"
	"placesonar/internal/photon"
	"placesonar/internal/scoring"
)

// photonStub records the parameters Photon receives.
type photonStub struct {
	mu      sync.Mutex
	queries []url.Values
}

func (p *photonStub) calls() []url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]url.Values(nil), p.queries...)
}

// newStack wires the real server to a fake Photon and to the given Redis.
func newStack(t *testing.T, redisAddr string, h http.HandlerFunc) (*Server, *photonStub) {
	t.Helper()
	stub := &photonStub{}
	ps := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stub.mu.Lock()
		stub.queries = append(stub.queries, r.URL.Query())
		stub.mu.Unlock()
		h(w, r)
	}))
	t.Cleanup(ps.Close)
	cfg := testConfig(ps.URL)
	pc := photon.NewClient(ps.URL, time.Second, 20, []string{"street", "house"}, []string{"shop", "amenity"})
	return New(cfg, auth.NewVerifier(testSecret, ""), pc, cache.New(redisAddr, 0, time.Hour, time.Minute)), stub
}

// streets answers with n distinct streets.
func streets(n int) http.HandlerFunc {
	fs := make([]string, n)
	for i := range fs {
		fs[i] = fmt.Sprintf(`{"geometry":{"coordinates":[2.%02d,48]},"properties":{"name":"Rue %c","city":"Lyon","type":"street"}}`, i, 'A'+i)
	}
	return answer(`{"features":[` + strings.Join(fs, ",") + `]}`)
}

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
}

// call sends an authenticated request and waits for the background cache write.
func call(t *testing.T, s *Server, query string) (int, SuggestionResponse) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?"+query, nil)
	req.Header.Set("X-PlaceSonar-Token", serverToken(t))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	s.writes.Wait()
	var out SuggestionResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
	return rec.Code, out
}

func TestCache_HitLimitKeyAndTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	s, stub := newStack(t, mr.Addr(), streets(25))

	if _, r := call(t, s, "q=rue&countrycode=fr&limit=99"); r.Cached || r.Count != 20 {
		t.Fatalf("MISS: cached=%v count=%d, want false/20", r.Cached, r.Count)
	}
	key := mr.Keys()[0]
	if !strings.HasPrefix(key, "psn:"+scoring.Version+":") {
		t.Errorf("key %q does not carry the scoring version", key)
	}
	if ttl := mr.TTL(key); ttl != time.Hour {
		t.Errorf("positive TTL = %v, want 1h", ttl)
	}
	if _, r := call(t, s, "q=rue&countrycode=fr&limit=3"); !r.Cached || r.Count != 3 || r.Suggestions[0].Street == "" {
		t.Errorf("HIT: cached=%v count=%d first=%+v", r.Cached, r.Count, r.Suggestions)
	}
	if _, r := call(t, s, "q=rue&countrycode=de"); r.Cached {
		t.Error("another countrycode must not reuse the entry")
	}
	if n := len(stub.calls()); n != 2 {
		t.Errorf("Photon called %d times, want 2", n)
	}
}

func TestCache_Negative(t *testing.T) {
	mr := miniredis.RunT(t)
	s, stub := newStack(t, mr.Addr(), answer(`{"features":[]}`))
	for i := range 2 {
		if code, _ := call(t, s, "q=zz"); code != http.StatusNoContent {
			t.Fatalf("call %d: status %d, want 204", i, code)
		}
	}
	if ttl := mr.TTL(mr.Keys()[0]); ttl != time.Minute {
		t.Errorf("negative TTL = %v, want 1m", ttl)
	}
	if n := len(stub.calls()); n != 1 {
		t.Errorf("Photon called %d times, want 1", n)
	}
}

func TestPhoton_Parameters(t *testing.T) {
	s, stub := newStack(t, miniredis.RunT(t).Addr(), streets(1))
	call(t, s, "q=12+bis+rue+a&countrycode=FR&lang=fr&limit=2")
	got := map[string]url.Values{}
	for _, q := range stub.calls() {
		got[q.Get("q")] = q
	}
	if len(got) != 2 || got["12 bis rue a"] == nil || got["rue a"] == nil {
		t.Fatalf("queries = %v, want the full input and the street alone", got)
	}
	q := got["12 bis rue a"]
	if q.Get("countrycode") != "fr" || q.Get("lang") != "fr" || q.Get("limit") != "20" ||
		strings.Join(q["layer"], ",") != "street,house" || strings.Join(q["osm_tag"], ",") != "!shop,!amenity" {
		t.Errorf("parameters = %v", q)
	}
}

func TestPhoton_SecondSearchIsBestEffort(t *testing.T) {
	s, stub := newStack(t, miniredis.RunT(t).Addr(), func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "rue a" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		streets(1)(w, r)
	})
	if code, r := call(t, s, "q=12+rue+a"); code != http.StatusOK || r.Count != 1 {
		t.Errorf("status=%d count=%d, want 200/1", code, r.Count)
	}
	if n := len(stub.calls()); n != 2 {
		t.Errorf("Photon called %d times, want 2", n)
	}
}

func TestPhoton_ErrorStatusIsNotAnEmptyResult(t *testing.T) {
	s, _ := newStack(t, miniredis.RunT(t).Addr(), func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"features":[]}`))
	})
	if code, _ := call(t, s, "q=rue"); code != http.StatusBadGateway {
		t.Errorf("status %d, want 502", code)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("/health %d, want 503", rec.Code)
	}
}

func TestSingleflight_IdenticalRequestsShareOneSearch(t *testing.T) {
	s, stub := newStack(t, miniredis.RunT(t).Addr(), func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		streets(1)(w, r)
	})
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { call(t, s, "q=rue") })
	}
	wg.Wait()
	if n := len(stub.calls()); n != 1 {
		t.Errorf("Photon called %d times, want 1", n)
	}
}

func TestQueryLength(t *testing.T) {
	s, _ := newStack(t, miniredis.RunT(t).Addr(), streets(1))
	for n, want := range map[int]int{120: http.StatusOK, 121: http.StatusBadRequest} {
		// 4-byte runes: the longest legitimate query string.
		if code, _ := call(t, s, "q="+url.QueryEscape(strings.Repeat("𝐚", n))); code != want {
			t.Errorf("%d characters: status %d, want %d", n, code, want)
		}
	}
}

// TestOversizedQueryIsNotParsed: without a token, a 1 MB query string must cost
// next to nothing (it used to allocate 18 MB).
func TestOversizedQueryIsNotParsed(t *testing.T) {
	s, _ := newStack(t, miniredis.RunT(t).Addr(), streets(1))
	h := s.Handler()
	req := httptest.NewRequest(http.MethodGet, "/suggestion", nil)
	req.URL.RawQuery = strings.Repeat("abcd&", 200_000)
	const requests = 10
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range requests {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestURITooLong {
			t.Fatalf("status %d, want 414", rec.Code)
		}
	}
	runtime.ReadMemStats(&after)
	if got := (after.TotalAlloc - before.TotalAlloc) / requests; got > 64<<10 {
		t.Errorf("%d bytes allocated per request, want less than 64 KiB", got)
	}
}

func TestServerTokenIPPin(t *testing.T) {
	s, _ := newStack(t, miniredis.RunT(t).Addr(), streets(1))
	p := b64url(`{"aud":"server","sid":"a","ip":"203.0.113.10","exp":` + itoa(time.Now().Add(time.Hour).Unix()) + `}`)
	for ip, want := range map[string]int{"203.0.113.10": http.StatusOK, "203.0.113.11": http.StatusUnauthorized} {
		req := httptest.NewRequest(http.MethodGet, "/suggestion?q=rue", nil)
		req.Header.Set("X-PlaceSonar-Token", p+"."+signWith(testSecret, p))
		req.Header.Set("X-Real-IP", ip)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("ip %s: status %d, want %d", ip, rec.Code, want)
		}
	}
}

// TestRedisOutage: a frozen or absent Redis must cost at most one cache timeout
// per request, then nothing once the circuit breaker is open.
func TestRedisOutage(t *testing.T) {
	frozen, err := net.Listen("tcp", "127.0.0.1:0") // accepts, never answers
	if err != nil {
		t.Fatal(err)
	}
	defer frozen.Close()

	for name, addr := range map[string]string{"frozen": frozen.Addr().String(), "absent": deadRedisAddr} {
		t.Run(name, func(t *testing.T) {
			s, _ := newStack(t, addr, streets(1))
			var last time.Duration
			for i := range 5 {
				start := time.Now()
				req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/suggestion?q=rue+%d", i), nil)
				req.Header.Set("X-PlaceSonar-Token", serverToken(t))
				rec := httptest.NewRecorder()
				s.Handler().ServeHTTP(rec, req)
				last = time.Since(start)
				if rec.Code != http.StatusOK {
					t.Fatalf("request %d: status %d, want 200", i, rec.Code)
				}
				if last > cacheOpTimeout+200*time.Millisecond {
					t.Errorf("request %d took %v", i, last)
				}
			}
			if last > 100*time.Millisecond {
				t.Errorf("breaker still closed: %v", last)
			}
		})
	}
}
