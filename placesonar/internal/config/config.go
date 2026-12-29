package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds the service configuration, loaded from the PLACESONAR_*
// environment variables (see SPEC §4).
type Config struct {
	ListenAddr     string
	HMACSecret     string
	HMACSecretPrev string
	PhotonURL      string
	PhotonTimeout  time.Duration
	PhotonLimit    int
	// PhotonConcurrency caps the searches in progress, each one being one or two
	// Photon requests. 0 → no cap.
	PhotonConcurrency int
	// PhotonLayers are the deliverable layers injected into every Photon
	// request (the "layer" parameter). Empty → no layer parameter is sent.
	PhotonLayers []string
	// PhotonExcludeOSMTags are the osm KEYS to exclude (the Photon client
	// prefixes "!" itself). Empty → no osm_tag parameter is sent.
	PhotonExcludeOSMTags []string
	// BANURL is the address of Addok, the optional second source for France.
	// Empty → disabled. BANTimeout is the time it is given to answer.
	BANURL     string
	BANTimeout time.Duration
	RedisAddr  string
	RedisDB    int
	// Cache lifetime of the results, and of the absence of result. 0 → not cached.
	CacheTTLPositive time.Duration
	CacheTTLNegative time.Duration
	DefaultLimit     int
	// CORS lets the pages of other origins call /suggestion.
	CORS bool
	// RateShop and RateIP are the requests per second allowed per shop and per
	// client IP with a browser token. 0 → no limit.
	RateShop int
	RateIP   int
}

// Default values (SPEC §4). Centralized to remain the single source of truth.
const (
	defaultListenAddr       = ":8080"
	defaultPhotonURL        = "http://127.0.0.1:2322"
	defaultPhotonTimeoutMS  = 1500
	defaultPhotonLimit      = 20
	defaultBANTimeoutMS     = 500
	defaultPhotonConcurrent = 16
	defaultRedisAddr        = "127.0.0.1:6379"
	defaultRedisDB          = 0
	defaultCacheTTLPositive = "120h"
	defaultCacheTTLNegative = "60s"
	defaultLimit            = 8
	defaultCORS             = true
	defaultRateShop         = 20
	defaultRateIP           = 10

	// Default Photon filters (equivalent to the behaviour formerly hard-coded
	// in the client). Kept non-empty so that a deployment whose .env omits these
	// variables still gets the deliverable-layer filter and the POI exclusions.
	defaultPhotonLayers         = "street,house,locality,city"
	defaultPhotonExcludeOSMTags = "amenity,shop,tourism,man_made,railway"

	// Clamp bounds for the limits (SPEC §2: limit is bounded 1 -> 20; Photon is
	// always queried with limit=20).
	minLimit = 1
	maxLimit = 20
)

// ErrMissingHMACSecret is returned by Load when PLACESONAR_HMAC_SECRET is empty:
// the primary HMAC secret is required (SPEC §4).
var ErrMissingHMACSecret = errors.New("config: PLACESONAR_HMAC_SECRET is required")

// Load builds the configuration from the environment.
//
// It reads the PLACESONAR_* variables applying the SPEC §4 defaults, parses
// durations (time.ParseDuration) and the Photon timeout (integer
// milliseconds), clamps the limits to 1..20, and returns an error when the
// primary HMAC secret is missing.
func Load() (Config, error) {
	cfg := Config{
		ListenAddr:     getenv("PLACESONAR_LISTEN_ADDR", defaultListenAddr),
		HMACSecret:     os.Getenv("PLACESONAR_HMAC_SECRET"),
		HMACSecretPrev: os.Getenv("PLACESONAR_HMAC_SECRET_PREV"),
		PhotonURL:      getenv("PLACESONAR_PHOTON_URL", defaultPhotonURL),
		RedisAddr:      getenv("PLACESONAR_REDIS_ADDR", defaultRedisAddr),
		BANURL:         os.Getenv("PLACESONAR_BAN_URL"),
	}

	// The primary HMAC secret is mandatory (fail-closed auth).
	if cfg.HMACSecret == "" {
		return Config{}, ErrMissingHMACSecret
	}

	var err error

	// Photon timeout: integer milliseconds (SPEC §4).
	timeoutMS, err := getInt("PLACESONAR_PHOTON_TIMEOUT_MS", defaultPhotonTimeoutMS)
	if err != nil {
		return Config{}, err
	}
	if timeoutMS <= 0 {
		timeoutMS = defaultPhotonTimeoutMS
	}
	cfg.PhotonTimeout = time.Duration(timeoutMS) * time.Millisecond

	banTimeoutMS, err := getInt("PLACESONAR_BAN_TIMEOUT_MS", defaultBANTimeoutMS)
	if err != nil {
		return Config{}, err
	}
	if banTimeoutMS <= 0 {
		banTimeoutMS = defaultBANTimeoutMS
	}
	cfg.BANTimeout = time.Duration(banTimeoutMS) * time.Millisecond

	// Limit sent to Photon (fixed, default 20), clamped to 1..20.
	photonLimit, err := getInt("PLACESONAR_PHOTON_LIMIT", defaultPhotonLimit)
	if err != nil {
		return Config{}, err
	}
	cfg.PhotonLimit = clampLimit(photonLimit)

	if cfg.PhotonConcurrency, err = getCount("PLACESONAR_PHOTON_CONCURRENCY", defaultPhotonConcurrent); err != nil {
		return Config{}, err
	}

	// Redis database index.
	cfg.RedisDB, err = getInt("PLACESONAR_REDIS_DB", defaultRedisDB)
	if err != nil {
		return Config{}, err
	}
	if cfg.RedisDB < 0 {
		cfg.RedisDB = defaultRedisDB
	}

	// Positive / negative TTLs: durations parsable by time.ParseDuration.
	cfg.CacheTTLPositive, err = getDuration("PLACESONAR_CACHE_TTL_POSITIVE", defaultCacheTTLPositive)
	if err != nil {
		return Config{}, err
	}
	cfg.CacheTTLNegative, err = getDuration("PLACESONAR_CACHE_TTL_NEGATIVE", defaultCacheTTLNegative)
	if err != nil {
		return Config{}, err
	}

	// Default limit (default 8), clamped to 1..20.
	dLimit, err := getInt("PLACESONAR_DEFAULT_LIMIT", defaultLimit)
	if err != nil {
		return Config{}, err
	}
	cfg.DefaultLimit = clampLimit(dLimit)

	// Browser access: CORS and quotas.
	if cfg.CORS, err = getBool("PLACESONAR_CORS", defaultCORS); err != nil {
		return Config{}, err
	}
	if cfg.RateShop, err = getCount("PLACESONAR_RATE_SHOP", defaultRateShop); err != nil {
		return Config{}, err
	}
	if cfg.RateIP, err = getCount("PLACESONAR_RATE_IP", defaultRateIP); err != nil {
		return Config{}, err
	}

	// Photon filters (comma-separated lists). A missing variable keeps the
	// historical default.
	cfg.PhotonLayers = getList("PLACESONAR_PHOTON_LAYERS", defaultPhotonLayers)
	cfg.PhotonExcludeOSMTags = getList("PLACESONAR_PHOTON_EXCLUDE_OSM_TAGS", defaultPhotonExcludeOSMTags)

	return cfg, nil
}

// getList parses a comma-separated list into a []string, trimming whitespace
// around each item and dropping empty items. A missing variable → the default
// (def) is parsed the same way.
func getList(key, def string) []string {
	v := os.Getenv(key)
	if v == "" {
		v = def
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// getenv returns the named environment variable, or def when it is empty.
func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// getInt parses an integer environment variable, or returns def when it is
// absent. A present but unparsable value is an error (invalid config).
func getInt(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, errors.New("config: invalid integer for " + key + ": " + err.Error())
	}
	return n, nil
}

// getCount parses a limit: 0 (no limit) or more.
func getCount(key string, def int) (int, error) {
	n, err := getInt(key, def)
	if err == nil && n < 0 {
		err = errors.New("config: " + key + " must be 0 (no limit) or more")
	}
	return n, err
}

// getBool parses a boolean environment variable (true/false), or returns def
// when it is absent.
func getBool(key string, def bool) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, errors.New("config: invalid boolean for " + key + ": " + err.Error())
	}
	return b, nil
}

// getDuration parses a duration via time.ParseDuration, or returns the default
// (itself parsed) when the variable is absent. A present but unparsable value
// is an error.
func getDuration(key, def string) (time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		v = def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, errors.New("config: invalid duration for " + key + ": " + err.Error())
	}
	if d < 0 {
		return 0, errors.New("config: " + key + " must be 0 (not cached) or more")
	}
	return d, nil
}

// clampLimit bounds a limit to the [minLimit, maxLimit] range.
func clampLimit(n int) int {
	if n < minLimit {
		return minLimit
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}
