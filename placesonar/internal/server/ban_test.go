package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"placesonar/internal/ban"
)

const banHouse = `{"features":[{"geometry":{"type":"Point","coordinates":[0.061,48.683]},"properties":{
	"type":"housenumber","name":"12 Le Bourg","housenumber":"12","street":"Le Bourg","postcode":"61570",
	"city":"Boissei-la-Lande","context":"61, Orne, Normandie"}},
	{"geometry":{"type":"Point","coordinates":[0.061,48.683]},"properties":{"type":"municipality","name":"Boissei-la-Lande"}}]}`

const banQuery = "q=12+le+bourg+61570&countrycode=fr"

// newBANStack adds a fake Addok to newStack and counts its calls.
func newBANStack(t *testing.T, redisAddr string, photon, addok http.HandlerFunc) (*Server, *atomic.Int32) {
	t.Helper()
	s, _ := newStack(t, redisAddr, photon)
	calls := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		addok(w, r)
	}))
	t.Cleanup(srv.Close)
	s.ban = ban.NewClient(srv.URL, 100*time.Millisecond)
	return s, calls
}

func fails(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }

func TestBAN_CompletesPhoton(t *testing.T) {
	s, calls := newBANStack(t, deadRedisAddr, answer(`{"features":[]}`), answer(banHouse))
	code, resp := call(t, s, banQuery)
	if code != http.StatusOK || len(resp.Suggestions) != 1 {
		t.Fatalf("got %d %+v", code, resp.Suggestions)
	}
	got := resp.Suggestions[0]
	if got.Label != "12 Le Bourg, 61570 Boissei-la-Lande, France" || got.Type != "house" || got.HouseNumberUnverified ||
		got.Source != "ban" || got.CountryCode != "FR" || got.State != "Normandie" {
		t.Errorf("got %+v", got)
	}

	// The BAN only covers France, and only answers for it when it is asked for.
	for _, q := range []string{"q=12+le+bourg", "q=12+le+bourg&countrycode=be"} {
		if code, _ := call(t, s, q); code != http.StatusNoContent {
			t.Errorf("%s: got %d", q, code)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d calls to the BAN, want 1", n)
	}
}

func TestBAN_CoversAPhotonOutage(t *testing.T) {
	mr := miniredis.RunT(t)
	s, _ := newBANStack(t, mr.Addr(), fails, answer(banHouse))
	if code, resp := call(t, s, banQuery); code != http.StatusOK || len(resp.Suggestions) != 1 {
		t.Fatalf("got %d %+v", code, resp.Suggestions)
	}
	time.Sleep(50 * time.Millisecond) // writes happen after the response
	if keys := mr.Keys(); len(keys) != 0 {
		t.Errorf("incomplete result cached: %q", keys)
	}

	s, _ = newBANStack(t, deadRedisAddr, fails, answer(`{"features":[]}`))
	if code, _ := call(t, s, banQuery); code != http.StatusBadGateway {
		t.Errorf("nothing found and Photon down: got %d, want 502", code)
	}
}

func TestBAN_OutageLeavesPhotonAlone(t *testing.T) {
	logs := captureLog(t)
	mr := miniredis.RunT(t)
	slow := func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}
	for name, addok := range map[string]http.HandlerFunc{"error": fails, "slow": slow, "garbage": answer("<html>")} {
		mr.FlushAll()
		s, calls := newBANStack(t, mr.Addr(), answer(geoJSONOneHouse()), addok)
		for i := range 5 {
			start := time.Now()
			code, resp := call(t, s, fmt.Sprintf("q=%d+rue+secrete&countrycode=fr", 12+i))
			if code != http.StatusOK || len(resp.Suggestions) == 0 || time.Since(start) > time.Second {
				t.Errorf("%s: got %d %+v in %v", name, code, resp.Suggestions, time.Since(start))
			}
		}
		// The breaker opens after 3 failures.
		if n := calls.Load(); n != 3 {
			t.Errorf("%s: %d calls to the BAN, want 3", name, n)
		}
		// The results are kept, but not for days.
		deadline := time.Now().Add(2 * time.Second)
		for len(mr.Keys()) < 5 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if len(mr.Keys()) != 5 {
			t.Errorf("%s: %d results cached, want 5", name, len(mr.Keys()))
		}
		for _, k := range mr.Keys() {
			if ttl := mr.TTL(k); ttl <= 0 || ttl > s.cfg.CacheTTLNegative {
				t.Errorf("%s: cached for %v", name, ttl)
			}
		}
	}
	if out := logs.String(); !strings.Contains(out, "ban: ") || strings.Contains(out, "secrete") {
		t.Errorf("logs must hold the cause and not the address: %s", out)
	}
}

func TestBAN_RefusedQueryIsNotAnOutage(t *testing.T) {
	s, calls := newBANStack(t, deadRedisAddr, answer(geoJSONOneHouse()), func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	})
	for range 5 {
		if code, _ := call(t, s, banQuery); code != http.StatusOK {
			t.Fatalf("got %d", code)
		}
	}
	if n := calls.Load(); n != 5 {
		t.Errorf("%d calls, want 5: the breaker must stay closed", n)
	}
}

func TestBAN_Health(t *testing.T) {
	health := func(s *Server) (int, string) {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		return rec.Code, rec.Body.String()
	}
	mr := miniredis.RunT(t)
	s, _ := newStack(t, mr.Addr(), answer(`{}`))
	if code, body := health(s); code != http.StatusOK || strings.Contains(body, "ban") {
		t.Errorf("disabled: %d %s", code, body)
	}
	s, _ = newBANStack(t, mr.Addr(), answer(`{}`), answer(banHouse))
	if code, body := health(s); code != http.StatusOK || !strings.Contains(body, `"ban":"ok"`) || !strings.Contains(body, `"status":"ok"`) {
		t.Errorf("up: %d %s", code, body)
	}
	s, _ = newBANStack(t, mr.Addr(), answer(`{}`), fails)
	if code, body := health(s); code != http.StatusOK || !strings.Contains(body, `"degraded"`) {
		t.Errorf("down: %d %s", code, body)
	}
}
