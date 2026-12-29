package config

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// clearEnv clears every PLACESONAR_* variable via t.Setenv (restored at the end of
// the test), to start from a deterministic baseline.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"PLACESONAR_LISTEN_ADDR",
		"PLACESONAR_HMAC_SECRET",
		"PLACESONAR_HMAC_SECRET_PREV",
		"PLACESONAR_PHOTON_URL",
		"PLACESONAR_PHOTON_TIMEOUT_MS",
		"PLACESONAR_PHOTON_LIMIT",
		"PLACESONAR_REDIS_ADDR",
		"PLACESONAR_REDIS_DB",
		"PLACESONAR_CACHE_TTL_POSITIVE",
		"PLACESONAR_CACHE_TTL_NEGATIVE",
		"PLACESONAR_DEFAULT_LIMIT",
		"PLACESONAR_PHOTON_LAYERS",
		"PLACESONAR_PHOTON_EXCLUDE_OSM_TAGS",
		"PLACESONAR_PHOTON_CONCURRENCY",
		"PLACESONAR_BAN_URL",
		"PLACESONAR_BAN_TIMEOUT_MS",
		"PLACESONAR_CORS",
		"PLACESONAR_RATE_SHOP",
		"PLACESONAR_RATE_IP",
	} {
		t.Setenv(k, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	// Only the required secret is set: everything else must take its defaults.
	t.Setenv("PLACESONAR_HMAC_SECRET", "s3cr3t")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	want := Config{
		ListenAddr:           ":8080",
		HMACSecret:           "s3cr3t",
		HMACSecretPrev:       "",
		PhotonURL:            "http://127.0.0.1:2322",
		PhotonTimeout:        1500 * time.Millisecond,
		PhotonLimit:          20,
		PhotonLayers:         []string{"street", "house", "locality", "city"},
		PhotonExcludeOSMTags: []string{"amenity", "shop", "tourism", "man_made", "railway"},
		RedisAddr:            "127.0.0.1:6379",
		RedisDB:              0,
		CacheTTLPositive:     120 * time.Hour,
		CacheTTLNegative:     60 * time.Second,
		DefaultLimit:         8,
		CORS:                 true,
		RateShop:             20,
		RateIP:               10,
		PhotonConcurrency:    16,
		BANTimeout:           500 * time.Millisecond,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("incorrect default config:\n got  %+v\n want %+v", cfg, want)
	}
}

func TestLoadMissingHMACSecret(t *testing.T) {
	clearEnv(t)
	// No secret -> error.
	cfg, err := Load()
	if !errors.Is(err, ErrMissingHMACSecret) {
		t.Fatalf("expected ErrMissingHMACSecret, got err=%v cfg=%+v", err, cfg)
	}
	if !reflect.DeepEqual(cfg, Config{}) {
		t.Fatalf("Config must be zero on error, got %+v", cfg)
	}
}

func TestLoadParsing(t *testing.T) {
	clearEnv(t)
	t.Setenv("PLACESONAR_HMAC_SECRET", "primary")
	t.Setenv("PLACESONAR_HMAC_SECRET_PREV", "previous")
	t.Setenv("PLACESONAR_LISTEN_ADDR", "127.0.0.1:9090")
	t.Setenv("PLACESONAR_PHOTON_URL", "http://photon:2322")
	t.Setenv("PLACESONAR_PHOTON_TIMEOUT_MS", "800")
	t.Setenv("PLACESONAR_PHOTON_LIMIT", "20")
	t.Setenv("PLACESONAR_REDIS_ADDR", "redis:6379")
	t.Setenv("PLACESONAR_REDIS_DB", "3")
	t.Setenv("PLACESONAR_CACHE_TTL_POSITIVE", "48h")
	t.Setenv("PLACESONAR_CACHE_TTL_NEGATIVE", "30s")
	t.Setenv("PLACESONAR_DEFAULT_LIMIT", "5")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() unexpected error: %v", err)
	}

	if cfg.ListenAddr != "127.0.0.1:9090" {
		t.Errorf("ListenAddr = %q", cfg.ListenAddr)
	}
	if cfg.HMACSecretPrev != "previous" {
		t.Errorf("HMACSecretPrev = %q", cfg.HMACSecretPrev)
	}
	if cfg.PhotonTimeout != 800*time.Millisecond {
		t.Errorf("PhotonTimeout = %v, want 800ms", cfg.PhotonTimeout)
	}
	if cfg.RedisDB != 3 {
		t.Errorf("RedisDB = %d, want 3", cfg.RedisDB)
	}
	if cfg.CacheTTLPositive != 48*time.Hour {
		t.Errorf("CacheTTLPositive = %v, want 48h", cfg.CacheTTLPositive)
	}
	if cfg.CacheTTLNegative != 30*time.Second {
		t.Errorf("CacheTTLNegative = %v, want 30s", cfg.CacheTTLNegative)
	}
	if cfg.DefaultLimit != 5 {
		t.Errorf("DefaultLimit = %d, want 5", cfg.DefaultLimit)
	}
}

func TestLoadTTL(t *testing.T) {
	clearEnv(t)
	t.Setenv("PLACESONAR_HMAC_SECRET", "primary")
	t.Setenv("PLACESONAR_CACHE_TTL_POSITIVE", "0s")
	if cfg, err := Load(); err != nil || cfg.CacheTTLPositive != 0 {
		t.Errorf("0s: %v, %v", cfg.CacheTTLPositive, err)
	}
	t.Setenv("PLACESONAR_CACHE_TTL_POSITIVE", "-1s")
	if _, err := Load(); err == nil {
		t.Error("a negative TTL must be refused")
	}
}

func TestLoadClampLimits(t *testing.T) {
	clearEnv(t)
	t.Setenv("PLACESONAR_HMAC_SECRET", "primary")

	tests := []struct {
		name        string
		defLimit    string
		photonLimit string
		wantDefault int
		wantPhoton  int
	}{
		{"too low", "0", "0", 1, 1},
		{"negative", "-7", "-3", 1, 1},
		{"too high", "999", "100", 20, 20},
		{"within bounds", "12", "15", 12, 15},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PLACESONAR_DEFAULT_LIMIT", tc.defLimit)
			t.Setenv("PLACESONAR_PHOTON_LIMIT", tc.photonLimit)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load() error: %v", err)
			}
			if cfg.DefaultLimit != tc.wantDefault {
				t.Errorf("DefaultLimit = %d, want %d", cfg.DefaultLimit, tc.wantDefault)
			}
			if cfg.PhotonLimit != tc.wantPhoton {
				t.Errorf("PhotonLimit = %d, want %d", cfg.PhotonLimit, tc.wantPhoton)
			}
		})
	}
}

func TestLoadInvalidInt(t *testing.T) {
	clearEnv(t)
	t.Setenv("PLACESONAR_HMAC_SECRET", "primary")
	t.Setenv("PLACESONAR_PHOTON_TIMEOUT_MS", "abc")

	if _, err := Load(); err == nil {
		t.Fatal("expected an error for an invalid integer, got nil")
	}
}

func TestLoadInvalidDuration(t *testing.T) {
	clearEnv(t)
	t.Setenv("PLACESONAR_HMAC_SECRET", "primary")
	t.Setenv("PLACESONAR_CACHE_TTL_POSITIVE", "120") // no unit -> invalid

	if _, err := Load(); err == nil {
		t.Fatal("expected an error for an invalid duration, got nil")
	}
}

func TestLoadBrowserAccess(t *testing.T) {
	clearEnv(t)
	t.Setenv("PLACESONAR_HMAC_SECRET", "s3cr3t")
	t.Setenv("PLACESONAR_CORS", "false")
	t.Setenv("PLACESONAR_RATE_SHOP", "50")
	t.Setenv("PLACESONAR_RATE_IP", "0")
	cfg, err := Load()
	if err != nil || cfg.CORS || cfg.RateShop != 50 || cfg.RateIP != 0 {
		t.Fatalf("got %+v, err=%v", cfg, err)
	}
	for key, bad := range map[string]string{"PLACESONAR_CORS": "maybe", "PLACESONAR_RATE_SHOP": "-1", "PLACESONAR_RATE_IP": "10/s", "PLACESONAR_PHOTON_CONCURRENCY": "-2"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, bad)
			if _, err := Load(); err == nil {
				t.Fatalf("%s=%q must be rejected", key, bad)
			}
		})
	}
}
