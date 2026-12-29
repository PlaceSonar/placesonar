package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"placesonar/internal/auth"
	"placesonar/internal/cache"
	"placesonar/internal/config"
	"placesonar/internal/photon"
)

// itoa, b64url and signWith reproduce the token format of the auth package
// (base64url without padding, HMAC-SHA256 over the ENCODED SEGMENT) to forge
// test tokens without depending on an external binary.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func b64url(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func signWith(secret, p string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(p))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// deadRedisAddr is a closed localhost port: cache.Get fails there
// (ECONNREFUSED) → Hit:false → degradation to Photon, which exercises the MISS
// path without depending on a real Redis.
const deadRedisAddr = "127.0.0.1:1"

const testSecret = "test-secret"

// serverToken forges a server token (aud=server, no Origin constraint), valid
// for ~1h, signed with testSecret. Reuses the Verifier for signing to stay
// faithful to the real format.
func serverToken(t *testing.T) string {
	t.Helper()
	// payload {"aud":"server","sid":"test","exp":<now+3600>}
	exp := time.Now().Add(time.Hour).Unix()
	payload := `{"aud":"server","sid":"test","exp":` + itoa(exp) + `}`
	p := b64url(payload)
	sig := signWith(testSecret, p)
	return p + "." + sig
}

func TestSuggestion_Unauthorized(t *testing.T) {
	srv, photonSrv := newTestServer(t, geoJSONOneHouse())
	defer photonSrv.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=test", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: want 401, got %d", rec.Code)
	}
}

func TestSuggestion_BadRequest_EmptyQuery(t *testing.T) {
	srv, photonSrv := newTestServer(t, geoJSONOneHouse())
	defer photonSrv.Close()

	tok := serverToken(t)
	for _, q := range []string{"", "   ", strings.Repeat("a", 200)} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/suggestion?q="+url.QueryEscape(q), nil)
		req.Header.Set("X-PlaceSonar-Token", tok)
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("q=%q: want 400, got %d", q, rec.Code)
		}
	}
}

func TestSuggestion_OK_MissThenScored(t *testing.T) {
	srv, photonSrv := newTestServer(t, geoJSONOneHouse())
	defer photonSrv.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=12+rue+de+la+paix&lang=fr&countrycode=fr&limit=5", nil)
	req.Header.Set("X-PlaceSonar-Token", serverToken(t))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d (body=%s)", rec.Code, rec.Body.String())
	}
	var resp SuggestionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Cached {
		t.Fatalf("first call should be cached=false")
	}
	if resp.Count != 1 || len(resp.Suggestions) != 1 {
		t.Fatalf("want 1 suggestion, got count=%d len=%d", resp.Count, len(resp.Suggestions))
	}
	// Non-debug mode: no breakdown, no debug block.
	if resp.Suggestions[0].Breakdown != nil {
		t.Fatalf("non-debug: breakdown must be omitted, got %+v", resp.Suggestions[0].Breakdown)
	}
	if resp.Debug != nil {
		t.Fatalf("non-debug: debug block must be nil")
	}
	if resp.Lang != "fr" || resp.CountryCode != "fr" {
		t.Fatalf("lang/cc not echoed: %q/%q", resp.Lang, resp.CountryCode)
	}
}

func TestSuggestion_Debug_Enriched(t *testing.T) {
	srv, photonSrv := newTestServer(t, geoJSONOneHouse())
	defer photonSrv.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=12+rue+de+la+paix&debug=1", nil)
	req.Header.Set("X-PlaceSonar-Token", serverToken(t))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	var resp SuggestionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Debug == nil {
		t.Fatalf("debug=1: debug block must be present")
	}
	if resp.Debug.ScoringVersion == "" {
		t.Fatalf("debug: scoring_version empty")
	}
	if resp.Debug.PhotonRaw == nil || len(resp.Debug.PhotonRaw.Features) != 1 {
		t.Fatalf("debug: photon_raw must carry the raw GeoJSON")
	}
	if len(resp.Suggestions) == 0 || resp.Suggestions[0].Breakdown == nil {
		t.Fatalf("debug: score_breakdown must be present per suggestion")
	}
	if !strings.HasPrefix(resp.Debug.CacheKey, "psn:") {
		t.Fatalf("debug: cache_key malformed: %q", resp.Debug.CacheKey)
	}
}

func TestSuggestion_NoContent_EmptyPhoton(t *testing.T) {
	srv, photonSrv := newTestServer(t, `{"features":[]}`)
	defer photonSrv.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=zzzznoresult", nil)
	req.Header.Set("X-PlaceSonar-Token", serverToken(t))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("empty photon: want 204, got %d", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("204 must have empty body, got %q", rec.Body.String())
	}
}

func TestSuggestion_BadGateway_PhotonDown(t *testing.T) {
	// Photon returns 500 → client.Search returns an error (status != 200).
	photonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer photonSrv.Close()

	cfg := testConfig(photonSrv.URL)
	pc := photon.NewClient(photonSrv.URL, time.Second, cfg.PhotonLimit,
		[]string{"street", "house", "locality", "city"},
		[]string{"amenity", "shop", "tourism", "man_made", "railway"})
	srv := New(cfg, auth.NewVerifier(testSecret, ""), pc, cache.New(deadRedisAddr, 0, time.Hour, time.Minute))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=test", nil)
	req.Header.Set("X-PlaceSonar-Token", serverToken(t))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("photon 500: want 502, got %d", rec.Code)
	}
}

func TestSuggestion_GatewayTimeout_PhotonSlow(t *testing.T) {
	// Photon responds after a delay; the client has a very short timeout → the
	// handler must map context.DeadlineExceeded to 504.
	photonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(geoJSONOneHouse()))
	}))
	defer photonSrv.Close()

	cfg := testConfig(photonSrv.URL)
	// The Photon timeout is short and carried by the CONTEXT (cfg.PhotonTimeout);
	// the http.Client Timeout is deliberately large to prove that it is indeed
	// the context (→ context.DeadlineExceeded) that triggers the 504.
	cfg.PhotonTimeout = 20 * time.Millisecond
	pc := photon.NewClient(photonSrv.URL, 2*time.Second, cfg.PhotonLimit,
		[]string{"street", "house", "locality", "city"},
		[]string{"amenity", "shop", "tourism", "man_made", "railway"})
	srv := New(cfg, auth.NewVerifier(testSecret, ""), pc, cache.New(deadRedisAddr, 0, time.Hour, time.Minute))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/suggestion?q=test", nil)
	req.Header.Set("X-PlaceSonar-Token", serverToken(t))
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("photon slow: want 504, got %d (body=%s)", rec.Code, rec.Body.String())
	}
}

func TestHealth_PhotonOK_RedisDown(t *testing.T) {
	// The service answers without Redis: the outage is reported with a 200.
	photonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/status" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer photonSrv.Close()

	cfg := testConfig(photonSrv.URL)
	pc := photon.NewClient(photonSrv.URL, time.Second, cfg.PhotonLimit,
		[]string{"street", "house", "locality", "city"},
		[]string{"amenity", "shop", "tourism", "man_made", "railway"})
	srv := New(cfg, auth.NewVerifier(testSecret, ""), pc, cache.New(deadRedisAddr, 0, time.Hour, time.Minute))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("redis down: want 200, got %d (body=%s)", rec.Code, rec.Body.String())
	}
	var hr healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hr); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if hr.Status != "degraded" {
		t.Fatalf("status = %q, want degraded", hr.Status)
	}
	if hr.Photon != "ok" {
		t.Fatalf("photon should be ok, got %q", hr.Photon)
	}
	if hr.Redis == "ok" {
		t.Fatalf("redis should report an error")
	}
}

func TestHealth_NoAuthRequired(t *testing.T) {
	srv, photonSrv := newTestServer(t, geoJSONOneHouse())
	photonSrv.Close() // Photon down → 503, and not 401: /health is outside auth.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"unavailable"`) {
		t.Fatalf("photon down: want 503 without auth, got %d %s", rec.Code, rec.Body.String())
	}
}

// ---- helpers ----

func newTestServer(t *testing.T, photonBody string) (*Server, *httptest.Server) {
	t.Helper()
	photonSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(photonBody))
	}))
	cfg := testConfig(photonSrv.URL)
	pc := photon.NewClient(photonSrv.URL, time.Second, cfg.PhotonLimit,
		[]string{"street", "house", "locality", "city"},
		[]string{"amenity", "shop", "tourism", "man_made", "railway"})
	c := cache.New(deadRedisAddr, 0, time.Hour, time.Minute)
	srv := New(cfg, auth.NewVerifier(testSecret, ""), pc, c)
	return srv, photonSrv
}

func testConfig(photonURL string) config.Config {
	return config.Config{
		ListenAddr:       ":8080",
		HMACSecret:       testSecret,
		PhotonURL:        photonURL,
		PhotonTimeout:    time.Second,
		PhotonLimit:      20,
		RedisAddr:        deadRedisAddr,
		CacheTTLPositive: time.Hour,
		CacheTTLNegative: time.Minute,
		DefaultLimit:     8,
	}
}

func geoJSONOneHouse() string {
	return `{"features":[{"geometry":{"coordinates":[2.3299,48.8689]},"properties":{"housenumber":"12","street":"Rue de la Paix","postcode":"75002","city":"Paris","country":"France","countrycode":"fr","osm_key":"building","type":"house"}}]}`
}
