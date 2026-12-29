package server

import (
	"placesonar/internal/photon"
	"placesonar/internal/scoring"
)

// SuggestionResponse is the JSON body returned by /suggestion (HTTP 200).
// Debug is only filled/serialized in ?debug=1 mode (see SPEC ADAPTATION 4).
type SuggestionResponse struct {
	Query       string               `json:"query"`
	Lang        string               `json:"lang"`
	CountryCode string               `json:"countrycode"`
	Count       int                  `json:"count"`
	Cached      bool                 `json:"cached"`
	Suggestions []scoring.Suggestion `json:"suggestions"`
	Debug       *DebugInfo           `json:"debug,omitempty"`
}

// DebugInfo enriches the response in debug mode.
type DebugInfo struct {
	CacheKey       string           `json:"cache_key"`
	PhotonRequests []*PhotonRequest `json:"photon_requests"`
	PhotonRaw      *photon.Response `json:"photon_raw"`
	BANRaw         []photon.Feature `json:"ban_raw,omitempty"`
	LatencyMS      LatencyMS        `json:"latency_ms"`
	ScoringVersion string           `json:"scoring_version"`
}

// PhotonRequest exposes the request actually sent to Photon (URL + filters),
// including the deliverable layers (layer=…) injected by the service and the
// fixed limit.
type PhotonRequest struct {
	URL    string              `json:"url"`
	Params map[string][]string `json:"params"`
}

// LatencyMS carries the latencies measured in milliseconds.
type LatencyMS struct {
	Photon int64 `json:"photon"`
	BAN    int64 `json:"ban,omitempty"`
	Total  int64 `json:"total"`
}

// stripBreakdown returns a copy of the list where each suggestion's Breakdown
// is cleared. Scoring ALWAYS computes the breakdown (SPEC ADAPTATION 4); in
// non-debug mode the `score_breakdown,omitempty` tag omits it once set to nil.
// The copy avoids mutating the shared list (potentially coming from the cache
// via singleflight).
func stripBreakdown(in []scoring.Suggestion) []scoring.Suggestion {
	out := make([]scoring.Suggestion, len(in))
	copy(out, in)
	for i := range out {
		// Fields reserved for debug mode (omitted via omitempty outside debug).
		out[i].Breakdown = nil
		out[i].OSMKey = ""
		out[i].OSMValue = ""
	}
	return out
}
