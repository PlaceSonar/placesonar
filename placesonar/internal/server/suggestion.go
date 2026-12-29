package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/singleflight"

	"placesonar/internal/ban"
	"placesonar/internal/cache"
	"placesonar/internal/photon"
	"placesonar/internal/scoring"
	"placesonar/internal/textnorm"
)

// maxQueryLen bounds the length of q: beyond that, 400.
const maxQueryLen = 120

// cacheOpTimeout bounds each Redis operation (Get/Set/SetEmpty) on the handler
// side. The service tolerates the loss of the cache: a slow or
// unreachable Redis must never hang the request, we degrade to Photon.
const cacheOpTimeout = 250 * time.Millisecond

// flightResult carries the product of a MISS resolved under singleflight: the
// full scored+sorted list (≤20), the raw Photon GeoJSON (for debug mode) and
// the Photon call latency. empty signals a Photon response with no result
// (negative cache already set). Shared as-is between concurrent callers.
type flightResult struct {
	ranked   []scoring.Suggestion
	raw      *photon.Response
	banRaw   []photon.Feature
	empty    bool
	photonMS int64
	banMS    int64
}

// handleSuggestion handles GET /suggestion (validation, cache, singleflight,
// Photon, scoring).
func (s *Server) handleSuggestion(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	q := strings.TrimSpace(r.URL.Query().Get("q"))

	// 1. Validate q: 400 if empty after trim, 400 if too long.
	if q == "" {
		writeError(w, http.StatusBadRequest, "missing query parameter q")
		return
	}
	if utf8.RuneCountInString(q) > maxQueryLen {
		writeError(w, http.StatusBadRequest, "query parameter q too long")
		return
	}

	// 2. Normalize lang (fr/en/de otherwise empty: Photon in auto mode).
	lang := normalizeLang(r.URL.Query().Get("lang"))

	// 3. Normalize countrycode (lowercase), forwarded as-is to Photon.
	cc := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("countrycode")))

	// 4. Parse limit (default cfg.DefaultLimit, clamp 1..20). Kept for the
	//    OUTPUT only: it enters neither the Photon call nor the key.
	limit := parseLimit(r.URL.Query().Get("limit"), s.cfg.DefaultLimit)

	debug := r.URL.Query().Get("debug") == "1"

	// 5. Cache key (q + lang + cc, WITHOUT limit).
	key := cache.Key(scoring.Version, q, lang, cc)

	ctx := r.Context()

	// 5a. Cache read (bounded: a slow Redis does not block the request).
	res := s.cacheGet(ctx, key)
	if res.Hit {
		if res.Empty {
			// Negative HIT: immediate 204.
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Positive HIT: deserialize the full sorted list then truncate.
		var sorted []scoring.Suggestion
		if err := json.Unmarshal(res.Value, &sorted); err == nil {
			limited := scoring.Limit(sorted, limit)
			s.writeOK(w, q, lang, cc, limited, true, debug, key, flightResult{}, start)
			return
		}
		// Corrupted cache: we degrade to Photon (we fall through to the MISS).
	}

	// 5b. MISS: singleflight on the cache key (anti cache-stampede). The search is
	// shared, so it must not depend on the client that started it: detached from
	// the request, it ends for the others (and for the cache) when that client
	// leaves, which happens at every keystroke.
	detached := context.WithoutCancel(ctx)
	flight := s.sf.DoChan(key, func() (any, error) {
		return contain(func() (flightResult, error) { return s.lookup(detached, key, q, lang, cc) })
	})
	var shared singleflight.Result
	select {
	case shared = <-flight:
	case <-ctx.Done():
		return // nobody left to answer
	}

	// 6. Photon error → 502, 504 if DeadlineExceeded, 503 if there is no free slot.
	if err := shared.Err; err != nil {
		if errors.Is(err, errBusy) {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusServiceUnavailable, "too many searches in progress")
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			writeError(w, http.StatusGatewayTimeout, "photon timeout")
			return
		}
		writeError(w, http.StatusBadGateway, "photon unavailable")
		return
	}

	fr := shared.Val.(flightResult)
	if fr.empty {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	limited := scoring.Limit(fr.ranked, limit)
	s.writeOK(w, q, lang, cc, limited, false, debug, key, fr, start)
}

// contain turns a panic into an error: a search runs in the goroutine of the
// singleflight, where net/http does not catch it, so it would stop the service.
func contain(search func() (flightResult, error)) (res flightResult, err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("placesonar: panic during a search: %v\n%s", p, debug.Stack())
			err = errors.New("internal error")
		}
	}()
	return search()
}

// errorLogEvery spaces out the logs of Photon errors: during an outage, every
// keystroke of every customer fails.
const errorLogEvery = 10 * time.Second

// errorLog logs the first error at once, then one per errorLogEvery with the
// number of those left out.
type errorLog struct {
	mu      sync.Mutex
	last    time.Time
	skipped int
}

func (l *errorLog) report(err error, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.last.IsZero() && now.Sub(l.last) < errorLogEvery {
		l.skipped++
		return
	}
	if l.skipped > 0 {
		log.Printf("placesonar: search failed: %v (and %d more errors since the last message)", err, l.skipped)
	} else {
		log.Printf("placesonar: search failed: %v", err)
	}
	l.last, l.skipped = now, 0
}

// lookup searches Photon, ranks the results and caches them.
func (s *Server) lookup(ctx context.Context, key, q, lang, cc string) (flightResult, error) {
	if !s.acquireSlot() {
		return flightResult{}, errBusy
	}
	defer s.releaseSlot()

	// The Photon timeout is carried by the CONTEXT so that a
	// too-slow Photon surfaces as context.DeadlineExceeded → 504. The http.Client
	// Timeout remains a second-level safeguard.
	pctx, cancel := context.WithTimeout(ctx, s.cfg.PhotonTimeout)
	defer cancel()

	// CONCURRENT Photon searches, added up then deduplicated before scoring: see
	// splitQueries.
	address, complement := textnorm.SplitComplement(q)
	queries := splitQueries(q)
	resps := make([]*photon.Response, len(queries))
	errs := make([]error, len(queries))
	start := time.Now()
	var wg sync.WaitGroup
	var res flightResult
	var banErr error
	if s.ban != nil && cc == ban.CountryCode {
		wg.Go(func() {
			res.banRaw, banErr = s.searchBAN(ctx, address, q, lang)
			res.banMS = time.Since(start).Milliseconds()
		})
	}
	var photonDone sync.WaitGroup
	for i := range queries {
		photonDone.Go(func() { resps[i], errs[i] = s.photon.Search(pctx, queries[i], lang, cc) })
	}
	photonDone.Wait()
	res.photonMS = time.Since(start).Milliseconds()
	wg.Wait()
	if banErr != nil && !errors.Is(banErr, ban.ErrSkipped) {
		s.banErrors.report(banErr, time.Now())
	}

	for _, err := range errs {
		if err != nil {
			s.photonErrors.report(err, time.Now())
		}
	}

	// The primary search is required, unless the BAN found something; the others are
	// best-effort: we combine what we got.
	if errs[0] != nil && len(res.banRaw) == 0 {
		return flightResult{}, errs[0]
	}
	complete := true
	var features []photon.Feature
	for i := range queries {
		if errs[i] != nil {
			complete = false
			continue
		}
		features = append(features, resps[i].Features...)
	}
	features = dedupeFeatures(features)
	res.raw = &photon.Response{Features: features}
	res.ranked = scoring.Rank(slices.Concat(features, res.banRaw),
		scoring.Context{Query: address, Complement: complement, Typed: q, CountryCode: cc})
	res.empty = len(res.ranked) == 0

	// Cache the FULL scored+sorted list (≤20), or the absence of result for a
	// short time. limit only truncates on output. An incomplete result is served
	// but not kept: the next request may get the complete one. Without the BAN, it
	// is kept for a short time, or a long outage would leave Photon without cache.
	switch {
	case !complete:
	case banErr != nil && !res.empty:
		if buf, err := json.Marshal(res.ranked); err == nil {
			s.cacheWrite(ctx, func(cctx context.Context) { s.cache.SetBriefly(cctx, key, buf) })
		}
	case res.empty:
		s.cacheSetEmpty(ctx, key)
	default:
		if buf, err := json.Marshal(res.ranked); err == nil {
			s.cacheSet(ctx, key, buf)
		}
	}
	return res, nil
}

// writeOK serializes the 200 response. In non-debug mode, each suggestion's
// Breakdown is cleared (omitted via omitempty) and the Debug block is absent.
// In debug mode, the Breakdown is kept and the Debug block (cache key, raw
// GeoJSON, latencies, scoring version) is added.
func (s *Server) writeOK(w http.ResponseWriter, q, lang, cc string, suggestions []scoring.Suggestion, cached, debug bool, key string, fr flightResult, start time.Time) {
	resp := SuggestionResponse{
		Query:       q,
		Lang:        lang,
		CountryCode: cc,
		Count:       len(suggestions),
		Cached:      cached,
		Suggestions: suggestions,
	}
	if debug {
		queries := splitQueries(q)
		reqs := make([]*PhotonRequest, 0, len(queries))
		for _, qi := range queries {
			u, params := s.photon.RequestInfo(qi, lang, cc)
			reqs = append(reqs, &PhotonRequest{URL: u, Params: map[string][]string(params)})
		}
		resp.Debug = &DebugInfo{
			CacheKey:       key,
			PhotonRequests: reqs,
			PhotonRaw:      fr.raw,
			BANRaw:         fr.banRaw,
			LatencyMS: LatencyMS{
				Photon: fr.photonMS,
				BAN:    fr.banMS,
				Total:  time.Since(start).Milliseconds(),
			},
			ScoringVersion: scoring.Version,
		}
	} else {
		// Normal contract: no score_breakdown.
		resp.Suggestions = stripBreakdown(suggestions)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

// writeError writes a simple JSON error with the given HTTP code.
func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// splitQueries returns the Photon queries to run for q: the address without its
// complement ("bâtiment B"), then, when it starts with a house number (suffix
// included: "12 bis"), the street alone. With a complement, q itself comes last: some
// streets are named after a building ("Résidence du Parc Bâtiment B").
func splitQueries(q string) []string {
	address, complement := textnorm.SplitComplement(q)
	queries := []string{address}
	if rest, ok := textnorm.StripLeadingHouseNumber(address); ok {
		queries = append(queries, rest)
	}
	if complement != "" {
		queries = append(queries, q)
	}
	return queries
}

// searchBAN searches the address, and the whole query when it has a complement, for
// the same reason as splitQueries.
func (s *Server) searchBAN(ctx context.Context, address, q, lang string) ([]photon.Feature, error) {
	if address == q {
		return s.ban.Search(ctx, q, lang)
	}
	var whole []photon.Feature
	var wholeErr error
	var wg sync.WaitGroup
	wg.Go(func() { whole, wholeErr = s.ban.Search(ctx, q, lang) })
	found, err := s.ban.Search(ctx, address, lang)
	wg.Wait()
	return dedupeFeatures(append(found, whole...)), cmp.Or(err, wholeErr)
}

// dedupeFeatures removes duplicate features (same coordinates + same address
// components + same OSM tags), preserving the order of appearance.
func dedupeFeatures(in []photon.Feature) []photon.Feature {
	seen := make(map[string]struct{}, len(in))
	out := make([]photon.Feature, 0, len(in))
	for _, f := range in {
		var lat, lon float64
		if len(f.Geometry.Coordinates) == 2 {
			lon, lat = f.Geometry.Coordinates[0], f.Geometry.Coordinates[1]
		}
		p := f.Properties
		k := fmt.Sprintf("%.6f,%.6f|%s|%s|%s|%s|%s|%s|%s|%s",
			lat, lon, p.HouseNumber, p.Street, p.Postcode, p.City, p.Name, p.Type, p.OSMKey, p.OSMValue)
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, f)
	}
	return out
}

// cacheGet reads the cache with a short timeout derived from the request ctx.
// On timeout/error, Get already returns Hit:false (degradation to Photon).
func (s *Server) cacheGet(ctx context.Context, key string) cache.Result {
	cctx, cancel := context.WithTimeout(ctx, cacheOpTimeout)
	defer cancel()
	return s.cache.Get(cctx, key)
}

// cacheSet writes a positive entry (best-effort).
func (s *Server) cacheSet(ctx context.Context, key string, val []byte) {
	s.cacheWrite(ctx, func(cctx context.Context) { s.cache.Set(cctx, key, val) })
}

// cacheSetEmpty writes the negative sentinel (best-effort).
func (s *Server) cacheSetEmpty(ctx context.Context, key string) {
	s.cacheWrite(ctx, func(cctx context.Context) { s.cache.SetEmpty(cctx, key) })
}

// cacheWrite runs a cache write in the background: the client does not wait for
// Redis, and leaving before the end does not lose the entry. The short timeout
// bounds the number of pending writes.
func (s *Server) cacheWrite(ctx context.Context, write func(context.Context)) {
	s.writes.Add(1)
	go func() {
		defer s.writes.Done()
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cacheOpTimeout)
		defer cancel()
		write(cctx)
	}()
}

// normalizeLang keeps only fr/en/de (lowercase); any other value returns ""
// (Photon then decides the language on its own).
func normalizeLang(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "fr":
		return "fr"
	case "en":
		return "en"
	case "de":
		return "de"
	default:
		return ""
	}
}

// parseLimit parses the limit parameter. Missing or unparsable value → def.
// The result is clamped to [1, 20].
func parseLimit(raw string, def int) int {
	limit := def
	if raw != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			limit = n
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 20 {
		limit = 20
	}
	return limit
}
