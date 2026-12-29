package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"placesonar/internal/auth"
	"placesonar/internal/cache"
	"placesonar/internal/config"
	"placesonar/internal/photon"
)

const shopOrigin = "https://shop.example"

func browserToken(origin, sid string) string {
	p := b64url(fmt.Sprintf(`{"o":%q,"sid":%q,"exp":%d}`, origin, sid, time.Now().Add(time.Hour).Unix()))
	return p + "." + signWith(testSecret, p)
}

// browserStack is the real server with quotas; change adjusts its configuration.
func browserStack(t *testing.T, change func(*config.Config)) http.Handler {
	t.Helper()
	ps := httptest.NewServer(streets(1))
	t.Cleanup(ps.Close)
	cfg := testConfig(ps.URL)
	cfg.CORS, cfg.RateShop, cfg.RateIP = true, 20, 10
	if change != nil {
		change(&cfg)
	}
	pc := photon.NewClient(ps.URL, time.Second, 20, nil, nil)
	return New(cfg, auth.NewVerifier(testSecret, ""), pc, cache.New(deadRedisAddr, 0, time.Hour, time.Minute)).Handler()
}

func send(h http.Handler, method, target string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCORS_Preflight(t *testing.T) {
	rec := send(browserStack(t, nil), http.MethodOptions, "/suggestion?q=a", map[string]string{
		"Origin":                         shopOrigin,
		"Access-Control-Request-Method":  "GET",
		"Access-Control-Request-Headers": "x-placesonar-token",
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight: want 204, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "X-PlaceSonar-Token") {
		t.Fatalf("Access-Control-Allow-Headers = %q", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
}

// Without the header on errors, the page cannot tell an expired token from an
// outage.
func TestCORS_OnEveryResponse(t *testing.T) {
	h := browserStack(t, nil)
	ok := map[string]string{"Origin": shopOrigin, "X-PlaceSonar-Token": browserToken(shopOrigin, "1")}
	for _, tc := range []struct {
		want    int
		target  string
		headers map[string]string
	}{
		{200, "/suggestion?q=rue", ok},
		{400, "/suggestion?q=", ok},
		{401, "/suggestion?q=rue", map[string]string{"Origin": shopOrigin}},
		{414, "/suggestion?q=" + strings.Repeat("a", 5000), ok},
	} {
		rec := send(h, http.MethodGet, tc.target, tc.headers)
		if rec.Code != tc.want || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("want %d with CORS, got %d %v", tc.want, rec.Code, rec.Header())
		}
	}
	if rec := send(h, http.MethodGet, "/health", nil); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("/health must not be readable by other sites")
	}
}

func TestCORS_Disabled(t *testing.T) {
	h := browserStack(t, func(c *config.Config) { c.CORS = false })
	rec := send(h, http.MethodGet, "/suggestion?q=rue", map[string]string{"X-PlaceSonar-Token": browserToken(shopOrigin, "1"), "Origin": shopOrigin})
	if rec.Code != 200 || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("got %d %v", rec.Code, rec.Header())
	}
}

// Browsers omit Origin on a same-origin GET.
func TestBrowserToken_SameOrigin(t *testing.T) {
	h := browserStack(t, nil)
	for _, tc := range []struct {
		origin, referer string
		want            int
	}{
		{"", shopOrigin + "/cart?step=2", 200},
		{"", shopOrigin + ".evil.example/", 401},
		{"", "https://evil.example/?" + shopOrigin, 401},
		{"", "http://shop.example/", 401},
		{"", "", 401},
		{"https://evil.example", shopOrigin + "/", 401},
		{"null", shopOrigin + "/", 401},
	} {
		headers := map[string]string{"X-PlaceSonar-Token": browserToken(shopOrigin, "1"), "Referer": tc.referer}
		if tc.origin != "" {
			headers["Origin"] = tc.origin
		}
		if rec := send(h, http.MethodGet, "/suggestion?q=rue", headers); rec.Code != tc.want {
			t.Errorf("origin=%q referer=%q: want %d, got %d", tc.origin, tc.referer, tc.want, rec.Code)
		}
	}
}

// flood sends 100 requests at once and returns how many were accepted. ip gives
// the address of each request.
func flood(t *testing.T, h http.Handler, token string, ip func(i int) string) (accepted int) {
	t.Helper()
	for i := range 100 {
		rec := send(h, http.MethodGet, "/suggestion?q=rue", map[string]string{
			"Origin": shopOrigin, "X-PlaceSonar-Token": token, "X-Real-IP": ip(i),
		})
		switch rec.Code {
		case 200:
			accepted++
		case 429:
			if rec.Header().Get("Retry-After") == "" || rec.Header().Get("Access-Control-Allow-Origin") != "*" {
				t.Fatalf("429 without Retry-After or CORS: %v", rec.Header())
			}
		default:
			t.Fatalf("unexpected status %d", rec.Code)
		}
	}
	return accepted
}

// near tolerates the tokens refilled while the test runs.
func near(got, want int) bool { return got >= want && got <= want+10 }

func TestRateLimit(t *testing.T) {
	fixed := func(ip string) func(int) string { return func(int) string { return ip } }
	many := func(i int) string { return fmt.Sprintf("203.0.113.%d", i) }
	shop := browserToken(shopOrigin, "1")

	t.Run("per shop, whatever the IP", func(t *testing.T) {
		h := browserStack(t, nil)
		if got := flood(t, h, shop, many); !near(got, 40) {
			t.Errorf("%d accepted, want 40", got)
		}
		if got := flood(t, h, browserToken(shopOrigin, "2"), func(i int) string { return fmt.Sprintf("198.51.100.%d", i) }); !near(got, 40) {
			t.Errorf("another shop: %d accepted, want 40", got)
		}
	})
	t.Run("per IP, whatever the shop", func(t *testing.T) {
		h := browserStack(t, nil)
		if got := flood(t, h, shop, fixed("203.0.113.7")); !near(got, 20) {
			t.Errorf("%d accepted, want 20", got)
		}
		if got := flood(t, h, browserToken(shopOrigin, "2"), fixed("203.0.113.7")); got > 10 {
			t.Errorf("same IP on another shop: %d accepted, want about 0", got)
		}
	})
	t.Run("an IPv6 client is a /64", func(t *testing.T) {
		if got := flood(t, browserStack(t, nil), shop, func(i int) string { return fmt.Sprintf("2001:db8::%x", i) }); !near(got, 20) {
			t.Errorf("%d accepted, want 20", got)
		}
	})
	// A front that does not send X-Real-IP: only the quota of the shop applies.
	t.Run("private address", func(t *testing.T) {
		if got := flood(t, browserStack(t, nil), shop, fixed("172.18.0.1")); !near(got, 40) {
			t.Errorf("%d accepted, want 40", got)
		}
	})
	t.Run("server tokens are exempt", func(t *testing.T) {
		if got := flood(t, browserStack(t, nil), serverToken(t), fixed("203.0.113.7")); got != 100 {
			t.Errorf("%d accepted, want 100", got)
		}
	})
	t.Run("disabled", func(t *testing.T) {
		h := browserStack(t, func(c *config.Config) { c.RateShop, c.RateIP = 0, 0 })
		if got := flood(t, h, shop, fixed("203.0.113.7")); got != 100 {
			t.Errorf("%d accepted, want 100", got)
		}
	})
	t.Run("an invalid token does not use up the quota", func(t *testing.T) {
		h := browserStack(t, nil)
		for range 100 {
			send(h, http.MethodGet, "/suggestion?q=rue", map[string]string{"Origin": "https://evil.example", "X-PlaceSonar-Token": shop, "X-Real-IP": "203.0.113.7"})
		}
		if got := flood(t, h, shop, many); !near(got, 40) {
			t.Errorf("%d accepted, want 40", got)
		}
	})
}
