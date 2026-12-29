package scoring

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
)

// Version is the short hash of the scoring scale (weights + cacheSalt). At
// package load it equals the hash of DefaultWeights() with an empty cacheSalt,
// so that tests that do not call Configure still get a non-empty, stable
// Version. Configure recomputes it at startup from the effective weights and
// the cacheSalt (e.g. the Photon filters). It versions the cache key: any
// change to the scoring scale OR to the filters automatically invalidates the
// stale cache.
var Version = computeVersion(DefaultWeights(), "")

// algoVersion versions the scoring/output LOGIC (address deduplication, double
// search, etc.), independently of the weights and the filters. Increment it on
// every logic change that alters the result for the same scoring scale, so the
// cache is invalidated automatically.
const algoVersion = 9

// computeVersion derives a short hexadecimal hash from a STABLE representation
// of all the scoring-scale weights and the cacheSalt. The representation is
// ordered (scalar fields in a fixed order, maps sorted by key) so that the hash
// is deterministic from one run to the next, yet changes as soon as a weight,
// the list cap OR the cacheSalt changes.
func computeVersion(w Weights, cacheSalt string) string {
	var b strings.Builder

	// Scalar fields (fixed, explicit order).
	writeConst := func(name string, v int) {
		fmt.Fprintf(&b, "%s=%d;", name, v)
	}

	// Block 1 — completeness.
	writeConst("HouseNumber", w.HouseNumber)
	writeConst("Street", w.Street)
	writeConst("Postcode", w.Postcode)
	writeConst("City", w.City)
	writeConst("CountryCode", w.CountryCode)
	writeConst("Coords", w.Coords)

	// Block 3 — country.
	writeConst("CountryMatch", w.CountryMatch)
	writeConst("CountryMismatch", w.CountryMismatch)
	writeConst("CountryMissingKnown", w.CountryMissingKnown)
	writeConst("CountryPresentFree", w.CountryPresentFree)
	writeConst("CountryMissingFree", w.CountryMissingFree)

	// Block 4 — text.
	writeConst("TextHouseNumberMatch", w.TextHouseNumberMatch)
	writeConst("TextStreetPrefix", w.TextStreetPrefix)
	writeConst("TextStreetTyped", w.TextStreetTyped)
	writeConst("TextAllWords", w.TextAllWords)
	writeConst("TextAllWordsPrefix", w.TextAllWordsPrefix)
	writeConst("TextCityInQuery", w.TextCityInQuery)
	writeConst("TextHouseNumberMismatch", w.TextHouseNumberMismatch)
	writeConst("TextHouseNumberUntyped", w.TextHouseNumberUntyped)
	writeConst("TextStreetDifferent", w.TextStreetDifferent)
	writeConst("TextPostcodeMatch", w.TextPostcodeMatch)
	writeConst("TextUnmatchedWord", w.TextUnmatchedWord)
	writeConst("TextPlaceExact", w.TextPlaceExact)
	writeConst("TextPlacePrefix", w.TextPlacePrefix)
	writeConst("TextLocalityExact", w.TextLocalityExact)
	writeConst("TextComplementMatch", w.TextComplementMatch)

	// Block 5 — secondary OSM.
	writeConst("OSMBuilding", w.OSMBuilding)
	writeConst("OSMHighway", w.OSMHighway)
	writeConst("OSMPlace", w.OSMPlace)
	writeConst("OSMValueResidential", w.OSMValueResidential)

	writeConst("SourceBAN", w.SourceBAN)

	// Block 7 — business rules.
	writeConst("NotDeliverable", w.NotDeliverable)
	writeConst("StreetNoCity", w.StreetNoCity)
	writeConst("HouseNoNumber", w.HouseNoNumber)

	// List cap (changes the output semantics of the scoring scale).
	writeConst("maxResults", maxResults)
	// Version of the output LOGIC (address deduplication, etc.), independent of
	// the weights: invalidates the cache when the logic changes.
	writeConst("algoVersion", algoVersion)

	// Weight tables (block 2 and block 6), sorted by key.
	b.WriteString("TypeScores{")
	writeIntMap(&b, w.TypeScores)
	b.WriteString("};NoiseKeys{")
	writeIntMap(&b, w.NoiseKeys)
	b.WriteString("};")

	// Auxiliary boolean tables of the scoring scale (blocks 5 and 7),
	// non-configurable.
	b.WriteString("residentialValues{")
	writeBoolMap(&b, residentialValues)
	b.WriteString("};placeTypes{")
	writeBoolMap(&b, placeTypes)
	b.WriteString("};localityTypes{")
	writeBoolMap(&b, localityTypes)
	b.WriteString("};stopWords{")
	writeBoolMap(&b, stopWords)
	b.WriteString("};")

	// cacheSalt: Photon filters (layers + excluded osm_tag). Any change
	// invalidates the cache.
	b.WriteString("cacheSalt=")
	b.WriteString(cacheSalt)
	b.WriteString(";")

	h := fnv.New64a()
	_, _ = h.Write([]byte(b.String()))
	// 16 hex chars (64 bits): short and more than enough to invalidate the cache.
	return fmt.Sprintf("%016x", h.Sum64())
}

// writeIntMap serializes a map[string]int sorted by key: "k=v;...".
func writeIntMap(b *strings.Builder, m map[string]int) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "%s=%d,", k, m[k])
	}
}

// writeBoolMap serializes the true keys of a map[string]bool, sorted.
func writeBoolMap(b *strings.Builder, m map[string]bool) {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte(',')
	}
}
