// Package scoring scores, formats and orders Photon results into deliverable
// suggestions. It never excludes by threshold: scoring only sorts.
package scoring

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"placesonar/internal/photon"
	"placesonar/internal/textnorm"
)

// RuleHit describes the contribution of a single scoring rule to a
// suggestion's score. Always computed; serialized only in debug mode.
type RuleHit struct {
	Rule   string `json:"rule"`
	Points int    `json:"points"`
	Detail string `json:"detail,omitempty"`
}

// Suggestion is a formatted, scored address returned to the client.
type Suggestion struct {
	Label       string `json:"label"`
	HouseNumber string `json:"housenumber"`
	// HouseNumberUnverified: the number is the one typed, OSM only knows the
	// street. The coordinates are those of the street.
	HouseNumberUnverified bool    `json:"housenumber_unverified,omitempty"`
	Street                string  `json:"street"`
	Postcode              string  `json:"postcode"`
	City                  string  `json:"city"`
	District              *string `json:"district"`
	State                 string  `json:"state"`
	Country               string  `json:"country"`
	CountryCode           string  `json:"countrycode"`
	Lat                   float64 `json:"lat"`
	Lon                   float64 `json:"lon"`
	Type                  string  `json:"type"`
	OSMKey                string  `json:"osm_key,omitempty"`
	OSMValue              string  `json:"osm_value,omitempty"`
	// Source is "ban" for an address of the Base Adresse Nationale, else absent.
	Source    string    `json:"source,omitempty"`
	Score     int       `json:"score"`
	Breakdown []RuleHit `json:"score_breakdown,omitempty"`

	// typedNumber: the house number is exactly the one the user typed.
	typedNumber bool
	// unknownNumber is the number typed for this street, which OSM does not know.
	unknownNumber string
	// county, and namesake: another suggestion has the same label.
	county   string
	namesake bool
}

// Context carries the request context used for scoring (raw query and
// expected country).
type Context struct {
	Query       string // without the complement of the address ("bâtiment B")
	Complement  string // often empty
	Typed       string // the whole query, only read with a Complement
	CountryCode string
}

// maxResults caps the sorted, cached list (the top 20 candidates).
const maxResults = 20

// ----------------------------------------------------------------------------
// Scoring scale. All weights live in the Weights struct and are
// configurable at startup (DefaultWeights / WeightsFromEnv / Configure).
// version.go derives scoring.Version from them, so any weight change — or any
// cacheSalt change (Photon filters) — automatically invalidates the cache.
// ----------------------------------------------------------------------------

// Weights groups ALL the scoring-scale weights. The classification sets
// (residentialValues, placeTypes, localityTypes) remain non-configurable
// package variables.
type Weights struct {
	// Block 1 — address completeness.
	HouseNumber int
	Street      int
	Postcode    int
	City        int
	CountryCode int
	Coords      int

	// Block 2 — Photon layer type. Any type missing from the table is treated
	// as "other".
	TypeScores map[string]int

	// Block 3 — country score (asymmetric depending on whether countrycode is
	// provided).
	CountryMatch        int // countrycode provided + exact match
	CountryMismatch     int // countrycode provided + different country
	CountryMissingKnown int // countrycode provided + result has no countrycode
	CountryPresentFree  int // countrycode not provided + result has a countrycode
	CountryMissingFree  int // countrycode not provided + result has no countrycode

	// Block 4 — text score (normalized query vs. normalized fields).
	TextHouseNumberMatch    int
	TextStreetPrefix        int
	TextStreetTyped         int // with a house number, the street is the typed one
	TextAllWords            int
	TextAllWordsPrefix      int
	TextCityInQuery         int
	TextHouseNumberMismatch int
	TextHouseNumberUntyped  int // the result has a number the user did not type
	TextStreetDifferent     int
	TextPostcodeMatch       int // half of it while the postcode is being typed
	TextUnmatchedWord       int // per typed word found nowhere (at most maxUnmatched)
	TextPlaceExact          int // the query is the name of the city
	TextPlacePrefix         int // the query is the beginning of the name of the city
	TextComplementMatch     int // the name of the street holds the complement
	TextLocalityExact       int // the query starts with the whole name of the hamlet

	// Block 5 — secondary OSM signals.
	OSMBuilding         int
	OSMHighway          int
	OSMPlace            int
	OSMValueResidential int
	SourceBAN           int // address of the BAN, which has no OSM signal

	// Block 6 — OSM noise penalties (osm_key).
	NoiseKeys map[string]int

	// Block 7 — checkout business rules.
	NotDeliverable int // neither street nor house number, and not a city/locality/district
	StreetNoCity   int // street type without a city
	HouseNoNumber  int // house type without a number (bus stop, named building…)
}

// maxUnmatched caps the words penalized by TextUnmatchedWord, so that a long
// complement ("building B, 3rd floor") does not crush every result.
const maxUnmatched = 2

// DefaultWeights returns the default scoring-scale weights. It is the source of
// truth for the default values.
func DefaultWeights() Weights {
	return Weights{
		HouseNumber: 250,
		Street:      200,
		Postcode:    120,
		City:        120,
		CountryCode: 60,
		Coords:      80,

		TypeScores: map[string]int{
			"house":    250,
			"street":   170,
			"locality": 70,
			"city":     60,
			"district": 30,
			"county":   -120,
			"state":    -150,
			"country":  -200,
			"other":    -100,
		},

		CountryMatch:        200,
		CountryMismatch:     -500,
		CountryMissingKnown: -50,
		CountryPresentFree:  40,
		CountryMissingFree:  -20,

		TextHouseNumberMatch:    150,
		TextStreetPrefix:        250,
		TextStreetTyped:         600,
		TextAllWords:            300,
		TextAllWordsPrefix:      200,
		TextCityInQuery:         40,
		TextHouseNumberMismatch: -300,
		TextHouseNumberUntyped:  -150,
		TextStreetDifferent:     -80,
		TextPostcodeMatch:       150,
		TextUnmatchedWord:       -400,
		TextPlaceExact:          700,
		TextPlacePrefix:         500,
		TextLocalityExact:       150,
		TextComplementMatch:     1300,

		OSMBuilding:         80,
		OSMHighway:          60,
		OSMPlace:            20,
		OSMValueResidential: 30,
		SourceBAN:           80,

		NoiseKeys: map[string]int{
			"tourism":  -150,
			"historic": -150,
			"railway":  -150,
			"natural":  -150,
			"waterway": -150,
			"leisure":  -120,
			"amenity":  -80,
			"man_made": -80,
			"shop":     -60,
			"office":   -60,
			"craft":    -60,
		},

		NotDeliverable: -250,
		StreetNoCity:   -80,
		HouseNoNumber:  -250,
	}
}

// WeightsFromEnv starts from DefaultWeights() and overrides each weight whose
// matching PLACESONAR_W_* environment variable is set (negative values are
// accepted). The error lists every value that is not an integer: ignoring them
// would silently rank with another scale than the configured one.
func WeightsFromEnv() (Weights, error) {
	w := DefaultWeights()

	var errs []error
	read := func(key string, set func(int)) {
		v := strings.TrimSpace(os.Getenv(key))
		if v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("invalid integer for %s: %q", key, v))
			return
		}
		set(n)
	}
	envInt := func(key string, target *int) {
		read(key, func(n int) { *target = n })
	}

	// Block 1 — completeness.
	envInt("PLACESONAR_W_COMPLETENESS_HOUSENUMBER", &w.HouseNumber)
	envInt("PLACESONAR_W_COMPLETENESS_STREET", &w.Street)
	envInt("PLACESONAR_W_COMPLETENESS_POSTCODE", &w.Postcode)
	envInt("PLACESONAR_W_COMPLETENESS_CITY", &w.City)
	envInt("PLACESONAR_W_COMPLETENESS_COUNTRYCODE", &w.CountryCode)
	envInt("PLACESONAR_W_COMPLETENESS_COORDS", &w.Coords)

	// Block 2 — type.
	envIntMap := func(key, mapKey string) {
		read(key, func(n int) { w.TypeScores[mapKey] = n })
	}
	envIntMap("PLACESONAR_W_TYPE_HOUSE", "house")
	envIntMap("PLACESONAR_W_TYPE_STREET", "street")
	envIntMap("PLACESONAR_W_TYPE_LOCALITY", "locality")
	envIntMap("PLACESONAR_W_TYPE_CITY", "city")
	envIntMap("PLACESONAR_W_TYPE_DISTRICT", "district")
	envIntMap("PLACESONAR_W_TYPE_COUNTY", "county")
	envIntMap("PLACESONAR_W_TYPE_STATE", "state")
	envIntMap("PLACESONAR_W_TYPE_COUNTRY", "country")
	envIntMap("PLACESONAR_W_TYPE_OTHER", "other")

	// Block 3 — country.
	envInt("PLACESONAR_W_COUNTRY_MATCH", &w.CountryMatch)
	envInt("PLACESONAR_W_COUNTRY_MISMATCH", &w.CountryMismatch)
	envInt("PLACESONAR_W_COUNTRY_MISSING_KNOWN", &w.CountryMissingKnown)
	envInt("PLACESONAR_W_COUNTRY_PRESENT_FREE", &w.CountryPresentFree)
	envInt("PLACESONAR_W_COUNTRY_MISSING_FREE", &w.CountryMissingFree)

	// Block 4 — text.
	envInt("PLACESONAR_W_TEXT_HOUSENUMBER_MATCH", &w.TextHouseNumberMatch)
	envInt("PLACESONAR_W_TEXT_STREET_PREFIX", &w.TextStreetPrefix)
	envInt("PLACESONAR_W_TEXT_STREET_TYPED", &w.TextStreetTyped)
	envInt("PLACESONAR_W_TEXT_ALL_WORDS", &w.TextAllWords)
	envInt("PLACESONAR_W_TEXT_ALL_WORDS_PREFIX", &w.TextAllWordsPrefix)
	envInt("PLACESONAR_W_TEXT_CITY_IN_QUERY", &w.TextCityInQuery)
	envInt("PLACESONAR_W_TEXT_HOUSENUMBER_MISMATCH", &w.TextHouseNumberMismatch)
	envInt("PLACESONAR_W_TEXT_HOUSENUMBER_UNTYPED", &w.TextHouseNumberUntyped)
	envInt("PLACESONAR_W_TEXT_STREET_DIFFERENT", &w.TextStreetDifferent)
	envInt("PLACESONAR_W_TEXT_POSTCODE_MATCH", &w.TextPostcodeMatch)
	envInt("PLACESONAR_W_TEXT_UNMATCHED_WORD", &w.TextUnmatchedWord)
	envInt("PLACESONAR_W_TEXT_PLACE_EXACT", &w.TextPlaceExact)
	envInt("PLACESONAR_W_TEXT_PLACE_PREFIX", &w.TextPlacePrefix)
	envInt("PLACESONAR_W_TEXT_LOCALITY_EXACT", &w.TextLocalityExact)
	envInt("PLACESONAR_W_TEXT_COMPLEMENT_MATCH", &w.TextComplementMatch)

	// Block 5 — secondary OSM.
	envInt("PLACESONAR_W_OSM_BUILDING", &w.OSMBuilding)
	envInt("PLACESONAR_W_OSM_HIGHWAY", &w.OSMHighway)
	envInt("PLACESONAR_W_OSM_PLACE", &w.OSMPlace)
	envInt("PLACESONAR_W_OSM_VALUE_RESIDENTIAL", &w.OSMValueResidential)
	envInt("PLACESONAR_W_SOURCE_BAN", &w.SourceBAN)

	// Block 6 — noise.
	envNoise := func(key, mapKey string) {
		read(key, func(n int) { w.NoiseKeys[mapKey] = n })
	}
	envNoise("PLACESONAR_W_NOISE_TOURISM", "tourism")
	envNoise("PLACESONAR_W_NOISE_HISTORIC", "historic")
	envNoise("PLACESONAR_W_NOISE_RAILWAY", "railway")
	envNoise("PLACESONAR_W_NOISE_NATURAL", "natural")
	envNoise("PLACESONAR_W_NOISE_WATERWAY", "waterway")
	envNoise("PLACESONAR_W_NOISE_LEISURE", "leisure")
	envNoise("PLACESONAR_W_NOISE_AMENITY", "amenity")
	envNoise("PLACESONAR_W_NOISE_MAN_MADE", "man_made")
	envNoise("PLACESONAR_W_NOISE_SHOP", "shop")
	envNoise("PLACESONAR_W_NOISE_OFFICE", "office")
	envNoise("PLACESONAR_W_NOISE_CRAFT", "craft")

	// Block 7 — business rules.
	envInt("PLACESONAR_W_RULE_NOT_DELIVERABLE", &w.NotDeliverable)
	envInt("PLACESONAR_W_RULE_STREET_NO_CITY", &w.StreetNoCity)
	envInt("PLACESONAR_W_RULE_HOUSE_NO_NUMBER", &w.HouseNoNumber)

	return w, errors.Join(errs...)
}

// weights is the active scoring scale. Initialized to the defaults at package
// load; replaced exactly once at startup by Configure (before serving any
// request), so the scoring functions read it without a lock.
var weights = DefaultWeights()

// Configure replaces the active scoring scale and recomputes scoring.Version to
// reflect the new weights along with cacheSalt (e.g. the Photon filters). Call
// it EXACTLY ONCE at startup, before serving any request.
func Configure(w Weights, cacheSalt string) {
	weights = w
	Version = computeVersion(weights, cacheSalt)
}

// residentialValues are the osm_value values that reinforce deliverability
// (block 5).
var residentialValues = map[string]bool{
	"residential":   true,
	"living_street": true,
	"house":         true,
}

// placeTypes are the types for which osm_key=place is a positive signal.
var placeTypes = map[string]bool{
	"city":     true,
	"locality": true,
	"district": true,
}

// localityTypes are the "deliverable administrative" types exempted from the
// non-deliverability penalty (block 7).
var localityTypes = map[string]bool{
	"city":     true,
	"locality": true,
	"district": true,
}

// Rank scores each Feature, sorts the list by descending score (stable: Photon
// order preserved on ties), DEDUPLICATES redundant addresses, then caps at 20
// and fills the Breakdown. Scoring ONLY orders and never filters by threshold;
// only address deduplication removes results.
func Rank(features []photon.Feature, ctx Context) []Suggestion {
	normQuery, normTyped := normalizeQuery(ctx.Query), normalizeQuery(ctx.Typed)
	if city := cityAfterComplement(features, ctx.Complement, normTyped); city != "" {
		normQuery += " " + city
	}
	wantCC := strings.ToLower(strings.TrimSpace(ctx.CountryCode))

	out := make([]Suggestion, 0, len(features))
	for i := range features {
		s := score(features[i], normQuery, wantCC)
		if holdsComplement(features[i].Properties, ctx.Complement, normTyped) {
			s = score(features[i], normTyped, wantCC)
			s.Score += weights.TextComplementMatch
			s.Breakdown = append(s.Breakdown, RuleHit{Rule: "text.complement_match", Points: weights.TextComplementMatch, Detail: ctx.Complement})
		}
		out = append(out, s)
	}

	// Descending sort by Score; stable to preserve Photon order on equal
	// scores.
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})

	// Address deduplication (after sorting: for an identical address, keep the
	// best-scored one — the first encountered).
	out = dedupeAddresses(out)
	keepTypedNumber(out, ctx.Query)

	if len(out) > maxResults {
		out = out[:maxResults]
	}
	return out
}

// cityAfterComplement returns the city that an open-ended complement has taken along:
// "12 rue X chez Dupont Paris". It is the city of a result, after a name: "résidence
// les Lilas" is not in Les Lilas.
func cityAfterComplement(features []photon.Feature, complement, normTyped string) string {
	complement = textnorm.Normalize(complement)
	if !strings.HasSuffix(normTyped, complement) {
		return ""
	}
	found := ""
	for _, f := range features {
		city := textnorm.Normalize(f.Properties.City)
		before, ok := strings.CutSuffix(complement, " "+city)
		if name := strings.Fields(before); ok && len(city) > len(found) && len(name) > 1 && !textnorm.IsLinkWord(name[len(name)-1]) {
			found = city
		}
	}
	return found
}

// holdsComplement reports whether p holds all that was typed, and the complement in
// its name: "Résidence du Parc Bâtiment B" is a street of the BAN. Without a comma,
// the complement may have taken the city along.
func holdsComplement(p photon.Properties, complement, normTyped string) bool {
	complement = textnorm.Normalize(complement)
	unit, _, _ := strings.Cut(complement, " ")
	name := textnorm.Normalize(p.Street + " " + p.Name)
	return allWordsPresent(name, unit) &&
		allWordsPrefix(name+" "+textnorm.Normalize(p.Postcode+" "+p.City), complement) &&
		len(matchQuery(fillFromName(p), normTyped).unmatched) == 0
}

// dedupeAddresses removes suggestions with a redundant address while preserving
// order. The address key is the normalized LABEL (street/place + postcode +
// city + country), which handles formatLabel's street→name fallback. Two rules:
//   - uniqueness: a label already kept is skipped;
//   - "the typed number covers the street": a street without a number is skipped
//     when the list holds that street with the number the user TYPED (double
//     search: "27 Rue X, Ville" covers "Rue X, Ville"). Any other number leaves
//     the street in place: when OSM does not know the typed number, the street is
//     the only right answer.
//
// Both rules spare the namesakes: France has several Saint-Denis, and Photon
// gives no postcode for many cities. Their labels then tell the region.
func dedupeAddresses(in []Suggestion) []Suggestion {
	// Pre-pass: labels (leading number stripped) of the suggestions carrying the
	// typed number. Makes the rule robust to the order of the suggestions.
	covered := make(map[string][]*Suggestion)
	for i := range in {
		if in[i].typedNumber {
			key := normLabel(strings.TrimPrefix(in[i].Label, in[i].HouseNumber+" "))
			covered[key] = append(covered[key], &in[i])
		}
	}

	kept := make(map[string][]*Suggestion, len(in))
	list := make([]*Suggestion, 0, len(in))
	for i := range in {
		s := &in[i]
		key := normLabel(s.Label)
		if !namesakeOfAll(s, kept[key]) {
			continue // rule 1: address already present
		}
		if s.HouseNumber == "" && !namesakeOfAll(s, covered[key]) {
			continue // rule 2: the typed number is already in the list
		}
		kept[key] = append(kept[key], s)
		list = append(list, s)
	}

	out := make([]Suggestion, 0, len(list))
	for _, s := range list {
		s.namesake = len(kept[normLabel(s.Label)]) > 1
		out = append(out, *s)
	}
	for i := range out {
		if out[i].namesake {
			out[i].Label = strings.TrimSuffix(out[i].Label, ", "+out[i].Country)
			out[i].Label = joinComma(out[i].Label, out[i].region(), out[i].Country)
		}
	}
	return out
}

// namesakeDistance is the distance, in km, from which two places with the same
// label but not the same region are different places. Below, it is one place
// described twice (the point and the outline of a city).
const namesakeDistance = 10

// namesakeOfAll reports whether s is a different place from each of others, which
// have the same label. Always true when others is empty.
func namesakeOfAll(s *Suggestion, others []*Suggestion) bool {
	for _, o := range others {
		a, b := s.region(), o.region()
		if a == "" || b == "" || strings.EqualFold(a, b) || distanceKM(s, o) < namesakeDistance {
			return false
		}
	}
	return true
}

// region is the smallest known area around the city.
func (s *Suggestion) region() string {
	if s.county != "" {
		return s.county
	}
	return s.State
}

// distanceKM approximates the distance between a and b, 0 when one of them has no
// coordinates.
func distanceKM(a, b *Suggestion) float64 {
	if (a.Lat == 0 && a.Lon == 0) || (b.Lat == 0 && b.Lon == 0) {
		return 0
	}
	const degree = 111.2
	dLon := (a.Lon - b.Lon) * math.Cos((a.Lat+b.Lat)/2*math.Pi/180)
	return degree * math.Hypot(a.Lat-b.Lat, dLon)
}

// keepTypedNumber puts the typed house number on the streets where OSM does not
// know it: OSM has nearly all the streets, but only about half of the numbers in
// France. The suggestion says that the number is unverified. A street is left as
// is when the same street of the same city has the number elsewhere in the list
// (long streets have several postcodes).
func keepTypedNumber(list []Suggestion, query string) {
	street := func(s *Suggestion) string {
		return normLabel(s.Street) + "|" + normLabel(s.City) + "|" + s.CountryCode
	}
	known := make(map[string]bool)
	for i := range list {
		if list[i].typedNumber {
			known[street(&list[i])] = true
		}
	}
	for i := range list {
		s := &list[i]
		if s.unknownNumber == "" || known[street(s)] {
			continue
		}
		s.HouseNumber = textnorm.DisplayHouseNumber(s.unknownNumber)
		// A range is only complete in the raw query ("12-14").
		if lead := textnorm.LeadingHouseNumber(query); strings.HasPrefix(lead, s.HouseNumber+"-") || strings.HasPrefix(lead, s.HouseNumber+"/") {
			s.HouseNumber = lead
		}
		s.HouseNumberUnverified = true
		s.Label = joinSpace(s.HouseNumber, s.Label)
	}
}

// articles are the words that OSM and the BAN do not always write in the same
// street name ("Rue Capitaine Seigle", "Rue du Capitaine Seigle").
var articles = map[string]bool{"de": true, "du": true, "des": true, "d": true, "la": true, "le": true, "les": true, "l": true}

// normLabel normalizes a label or a street for comparison: no case, accents,
// punctuation nor articles, "12 bis" = "12bis".
func normLabel(label string) string {
	words := strings.Fields(textnorm.Normalize(textnorm.JoinNumberSuffix(label)))
	kept := make([]string, 0, len(words))
	for _, w := range words {
		if !articles[w] {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " ")
}

// Limit truncates an already-sorted list to limit elements.
func Limit(sorted []Suggestion, limit int) []Suggestion {
	if limit < 0 {
		limit = 0
	}
	if len(sorted) <= limit {
		return sorted
	}
	return sorted[:limit]
}

// score builds a Suggestion from a Feature and computes its score and full
// breakdown. normQuery is the normalized query; wantCC the expected countrycode
// (lowercase, possibly empty).
func score(f photon.Feature, normQuery, wantCC string) Suggestion {
	// The label is built from the raw properties: "Lyon, France", not "Lyon,
	// Lyon, France".
	label := formatLabel(f.Properties)
	p := fillFromName(f.Properties)
	m := matchQuery(p, normQuery)

	lon, lat, hasCoords := coords(f.Geometry)

	var district *string
	if p.District != "" {
		d := p.District
		district = &d
	}

	s := Suggestion{
		HouseNumber: p.HouseNumber,
		Street:      p.Street,
		Postcode:    p.Postcode,
		City:        p.City,
		District:    district,
		State:       p.State,
		Country:     p.Country,
		CountryCode: p.CountryCode,
		Lat:         lat,
		Lon:         lon,
		Type:        p.Type,
		OSMKey:      p.OSMKey,
		OSMValue:    p.OSMValue,
		Source:      p.Source,
	}
	s.Label = label
	s.county = p.County
	s.typedNumber = m.number == numberExact
	if p.Type == "street" && m.number == numberMissing && m.numberOnStreet {
		s.unknownNumber = m.typedNumber
	}
	if p.Type == "locality" && p.Street == "" {
		s.fillLocality(p, m, normQuery)
	}

	b := make([]RuleHit, 0, 12)
	total := 0
	add := func(rule string, pts int, detail string) {
		if pts == 0 {
			return
		}
		total += pts
		b = append(b, RuleHit{Rule: rule, Points: pts, Detail: detail})
	}

	scoreCompleteness(p, m, hasCoords, add)
	scoreType(p, add)
	scoreCountry(p, wantCC, add)
	scoreText(p, m, add)
	scoreOSM(p, add)
	scoreNoise(p, add)
	scoreBusinessRules(p, add)

	s.Score = total
	s.Breakdown = b
	return s
}

// hamletValues are the localities whose name stands for the street in an address
// ("Le Bourg, 23000 Guéret"), unlike the neighbourhoods of a city.
var hamletValues = map[string]bool{"hamlet": true, "isolated_dwelling": true, "farm": true, "locality": true}

// isHamlet: the BAN does not detail its localities, they are all addresses.
func isHamlet(p photon.Properties) bool {
	return p.Type == "locality" && (hamletValues[p.OSMValue] || p.Source == photon.SourceBAN)
}

// fillLocality fills the street of a locality with its name: always for a hamlet,
// and for any locality when a house number was typed on it ("12 Le Bourg"). The
// name is not a street for the scoring, it would outrank the real ones.
func (s *Suggestion) fillLocality(p photon.Properties, m queryMatch, normQuery string) {
	asStreet := p
	asStreet.Street = p.Name
	if m.number == numberMissing && matchQuery(asStreet, normQuery).numberOnStreet {
		s.unknownNumber = m.typedNumber
	}
	if s.unknownNumber != "" || isHamlet(p) {
		s.Street = p.Name
	}
}

// fillFromName moves the name of streets and cities to the field a checkout
// reads. Photon only sets "street" on houses and "city" on what lies inside a
// city: a street and a city carry their own name in "name". A square ("Place
// Carnot") is a street like any other in an address, but OSM files it with the
// places, and Photon with the localities.
func fillFromName(p photon.Properties) photon.Properties {
	if p.Type == "locality" && p.OSMKey == "place" && p.OSMValue == "square" {
		p.Type = "street"
	}
	switch {
	case p.Type == "street" && p.Street == "":
		p.Street = p.Name
	case p.Type == "city" && p.City == "":
		p.City = p.Name
	}
	return p
}

// coords extracts (lon, lat) from the Geometry.Coordinates array ([lon, lat]).
func coords(g photon.Geometry) (lon, lat float64, ok bool) {
	if len(g.Coordinates) >= 2 {
		return g.Coordinates[0], g.Coordinates[1], true
	}
	return 0, 0, false
}

// scoreCompleteness — block 1. A house number only makes the address more
// complete when it is the typed one: another number is a wrong address, and the
// user still has to choose when none was typed.
func scoreCompleteness(p photon.Properties, m queryMatch, hasCoords bool, add func(string, int, string)) {
	if m.number == numberExact || m.number == numberSameBase {
		add("completeness.housenumber", weights.HouseNumber, p.HouseNumber)
	}
	if p.Street != "" {
		add("completeness.street", weights.Street, p.Street)
	}
	// OSM gives a postcode to the villages, not to the cities that have several:
	// its absence must not rank Saint-Denis (Aude) before Saint-Denis (Paris).
	if p.Postcode != "" || p.Type == "city" {
		add("completeness.postcode", weights.Postcode, p.Postcode)
	}
	if p.City != "" {
		add("completeness.city", weights.City, p.City)
	}
	if p.CountryCode != "" {
		add("completeness.countrycode", weights.CountryCode, p.CountryCode)
	}
	if hasCoords {
		add("completeness.coords", weights.Coords, "")
	}
}

// scoreType — block 2. Any unlisted type counts as "other".
func scoreType(p photon.Properties, add func(string, int, string)) {
	t := p.Type
	pts, ok := weights.TypeScores[t]
	if !ok {
		pts = weights.TypeScores["other"]
		add("type.other", pts, t)
		return
	}
	add("type."+t, pts, t)
}

// scoreCountry — block 3 (asymmetric).
func scoreCountry(p photon.Properties, wantCC string, add func(string, int, string)) {
	resultCC := strings.ToLower(p.CountryCode)
	if wantCC != "" {
		switch {
		case resultCC == "":
			add("country.missing", weights.CountryMissingKnown, "countrycode expected but absent from result")
		case resultCC == wantCC:
			add("country.match", weights.CountryMatch, wantCC)
		default:
			add("country.mismatch", weights.CountryMismatch, resultCC+" != "+wantCC)
		}
		return
	}
	// No country constraint.
	if resultCC == "" {
		add("country.missing", weights.CountryMissingFree, "no countrycode")
	} else {
		add("country.present", weights.CountryPresentFree, resultCC)
	}
}

// scoreText — block 4. Compares what was typed with the fields of the result.
// Stop words (de, du, la, …) are ignored: "rue de pasteur" matches "Rue Pasteur".
func scoreText(p photon.Properties, m queryMatch, add func(string, int, string)) {
	switch m.number {
	case numberExact:
		add("text.housenumber_match", weights.TextHouseNumberMatch, m.typedNumber)
	case numberDifferent:
		add("text.housenumber_mismatch", weights.TextHouseNumberMismatch, m.typedNumber+" != "+p.HouseNumber)
	case numberUntyped:
		if p.HouseNumber != "" && len(m.text) > 0 {
			add("text.housenumber_untyped", weights.TextHouseNumberUntyped, p.HouseNumber)
		}
	}
	if len(m.text) == 0 {
		return
	}
	text := strings.Join(m.text, " ")

	// Street, falling back to the name: either the street starts with what was
	// typed, or the whole street was typed and the user moved on to the city.
	streetField := p.Street
	if streetField == "" {
		streetField = p.Name
	}
	normStreet := textnorm.Normalize(streetField)
	if sigStreet := dropStops(normStreet); sigStreet != "" {
		if strings.HasPrefix(sigStreet, text) || strings.Contains(" "+text+" ", " "+sigStreet+" ") {
			add("text.street_prefix", weights.TextStreetPrefix, streetField)
		} else if !anyWordPresent(normStreet, text) {
			// The typed street shares no significant word with the result.
			add("text.street_different", weights.TextStreetDifferent, streetField)
		}
	}

	// Photon and the BAN also return the streets that only CONTAIN the typed words:
	// for "14 rue saint honore paris", a known n° 14 rue du Faubourg Saint-Honoré
	// must not outrank the Rue Saint-Honoré, whose n° 14 is unknown.
	if m.number != numberUntyped && len(m.unmatched) == 0 && typedStreet(m, textnorm.Normalize(p.Street)) {
		add("text.street_typed", weights.TextStreetTyped, p.Street)
	}

	// Every typed word (house number aside) present in the result. An exact match
	// wins; a prefix match still scores, to reward in-progress typing ("rue de
	// pasteu" → "Rue Pasteur").
	haystack := textnorm.Normalize(strings.Join([]string{
		p.Street, p.Name, p.Postcode, p.City,
		p.District, p.Locality, p.County, p.State, p.Country,
	}, " "))
	if allWordsPresent(haystack, text) {
		add("text.all_words_present", weights.TextAllWords, "")
	} else if allWordsPrefix(haystack, text) {
		add("text.all_words_prefix", weights.TextAllWordsPrefix, "")
	}

	// City and postcode, looked up OUTSIDE the street: "Rue de Lyon" does not
	// designate the city of Lyon.
	if city := dropStops(textnorm.Normalize(p.City)); city != "" && allWordsPresent(strings.Join(m.rest, " "), city) {
		add("text.city_in_query", weights.TextCityInQuery, p.City)
	}
	if m.postcodeExact {
		add("text.postcode_match", weights.TextPostcodeMatch, p.Postcode)
	} else if m.postcodePartial {
		add("text.postcode_prefix", weights.TextPostcodeMatch/2, p.Postcode)
	}
	if n := min(len(m.unmatched), maxUnmatched); n > 0 {
		add("text.unmatched_words", n*weights.TextUnmatchedWord, strings.Join(m.unmatched, " "))
	}

	// "Le Chêne, 61340" is the hamlet, before "Chemin du Chêne": the articles
	// count, "chêne" alone may be either.
	if name := textnorm.Normalize(p.Name); isHamlet(p) && name != "" &&
		strings.HasPrefix(strings.Join(m.typed, " ")+" ", name+" ") {
		add("text.locality_exact", weights.TextLocalityExact, p.Name)
	}

	// The query is a city, on its own or with its postcode.
	if p.Type == "city" && m.number == numberUntyped {
		name := textnorm.Normalize(p.City)
		typed := strings.Join(withoutNumbers(m.typed), " ")
		switch {
		case name == "" || typed == "":
		case typed == name, dropStops(typed) != "" && dropStops(typed) == dropStops(name):
			add("text.place_exact", weights.TextPlaceExact, p.City)
		case strings.HasPrefix(name, typed):
			add("text.place_prefix", weights.TextPlacePrefix, p.City)
		}
	}
}

// scoreOSM — block 5 (secondary signals).
// The BAN has none of them: a flat bonus puts its addresses on a par.
func scoreOSM(p photon.Properties, add func(string, int, string)) {
	if p.Source == photon.SourceBAN {
		add("source.ban", weights.SourceBAN, "")
		return
	}
	switch p.OSMKey {
	case "building":
		add("osm.building", weights.OSMBuilding, "")
	case "highway":
		add("osm.highway", weights.OSMHighway, "")
	case "place", "boundary":
		// A city is described by its point or by its boundary, it says nothing.
		if placeTypes[p.Type] && (p.OSMKey == "place" || p.Type == "city") {
			add("osm.place", weights.OSMPlace, p.Type)
		}
	}
	if residentialValues[p.OSMValue] {
		add("osm.value_residential", weights.OSMValueResidential, p.OSMValue)
	}
}

// scoreNoise — block 6 (noise penalties). Never removes: it penalizes.
func scoreNoise(p photon.Properties, add func(string, int, string)) {
	if pts, ok := weights.NoiseKeys[p.OSMKey]; ok {
		add("noise."+p.OSMKey, pts, p.OSMValue)
	}
}

// scoreBusinessRules — block 7 (checkout business rules).
func scoreBusinessRules(p photon.Properties, add func(string, int, string)) {
	hasStreet := p.Street != ""
	hasHouse := p.HouseNumber != ""

	if localityTypes[p.Type] {
		// City / locality / district: no non-deliverability penalty.
		return
	}
	if !hasStreet && !hasHouse {
		add("business.not_deliverable", weights.NotDeliverable, "neither street nor house number")
	}
	if p.Type == "house" && !hasHouse {
		add("business.house_no_number", weights.HouseNoNumber, "house without a number")
	}
	if p.Type == "street" && p.City == "" {
		add("business.street_no_city", weights.StreetNoCity, "street without city")
	}
}

// formatLabel produces "<housenumber> <street>, <postcode> <city>, <country>".
// The first segment falls back to name when the street is absent. Empty fields
// are skipped (no orphan commas or spaces). A city is "<postcode> <name>".
func formatLabel(p photon.Properties) string {
	if p.Type == "city" && p.City == "" {
		return joinComma(joinSpace(p.Postcode, p.Name), p.Country)
	}

	// Line 1: house number + street, or name as fallback.
	var line1 string
	if p.Street != "" {
		line1 = joinSpace(p.HouseNumber, p.Street)
	} else {
		line1 = joinSpace(p.HouseNumber, p.Name)
	}

	// Line 2: postcode + city.
	line2 := joinSpace(p.Postcode, p.City)

	return joinComma(line1, line2, p.Country)
}

// joinSpace joins non-empty fields with a single space.
func joinSpace(parts ...string) string {
	kept := parts[:0]
	for _, s := range parts {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, " ")
}

// joinComma joins non-empty segments with ", ".
func joinComma(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, s := range parts {
		if s != "" {
			kept = append(kept, s)
		}
	}
	return strings.Join(kept, ", ")
}

// ----------------------------------------------------------------------------
// Text helpers. They operate on ALREADY-normalized
// strings (lowercase, accent-free, words separated by a single space).
// ----------------------------------------------------------------------------

// typedStreet reports whether the street (normalized) is the typed one: its words
// follow one another in the query, or the query is their beginning. The type may be
// shortened ("r saint honore"). A street that merely contains the typed words, "Rue
// du Faubourg Saint-Honoré", is another one.
func typedStreet(m queryMatch, street string) bool {
	typed, name := m.text, strings.Fields(dropStops(street))
	if len(typed) < 2 || len(name) == 0 {
		return false // one word tells nothing yet: "14 rue"
	}
	if len(name) == 1 {
		// Too little to tell without the articles: "butte mor" is not "La Butte".
		return strings.Contains(" "+strings.Join(m.typed, " ")+" ", " "+street+" ")
	}
	for i := range typed {
		n := min(len(name), len(typed)-i)
		if n < len(name) && i > 0 {
			return false // the end of the query is the city, not another street
		}
		same := true
		for j, w := range typed[i : i+n] {
			typing := j == 0 || (i == 0 && j == len(typed)-1)
			same = same && (w == name[j] || typing && strings.HasPrefix(name[j], w))
		}
		if same {
			return true
		}
	}
	return false
}

// withoutNumbers drops the words that start with a digit (postcodes).
func withoutNumbers(words []string) []string {
	out := make([]string, 0, len(words))
	for _, w := range words {
		if !startsWithDigit(w) {
			out = append(out, w)
		}
	}
	return out
}

// allWordsPresent reports whether every word of needle appears in haystack
// (whole-word comparison). An empty needle → false.
func allWordsPresent(haystack, needle string) bool {
	words := strings.Fields(needle)
	if len(words) == 0 {
		return false
	}
	set := fieldSet(haystack)
	for _, w := range words {
		if !set[w] {
			return false
		}
	}
	return true
}

// allWordsPrefix reports whether every word of needle is a PREFIX of some word
// in haystack (whole-word prefix). Unlike allWordsPresent it tolerates an
// incomplete last word (in-progress typing). An empty needle → false.
func allWordsPrefix(haystack, needle string) bool {
	words := strings.Fields(needle)
	if len(words) == 0 {
		return false
	}
	hay := strings.Fields(haystack)
	for _, w := range words {
		matched := false
		for _, hw := range hay {
			if strings.HasPrefix(hw, w) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// anyWordPresent reports whether at least one word of needle appears in
// haystack.
func anyWordPresent(haystack, needle string) bool {
	set := fieldSet(haystack)
	for _, w := range strings.Fields(needle) {
		if set[w] {
			return true
		}
	}
	return false
}

// fieldSet builds the set of words in s.
func fieldSet(s string) map[string]bool {
	fields := strings.Fields(s)
	set := make(map[string]bool, len(fields))
	for _, w := range fields {
		set[w] = true
	}
	return set
}

// defaultStopWords is the default MULTILINGUAL set of connector / function words
// (articles + short prepositions), in NORMALIZED form, ignored in the text
// comparisons (street prefix, all-words presence, city) so that a query like
// "12 rue de pasteur" matches "Rue Pasteur". It unions the connectors that occur
// in street / place names across fr/en/de/es/it/nl/pt. Override the whole list
// with the PLACESONAR_STOP_WORDS environment variable (comma-separated).
const defaultStopWords = "de,du,des,d,la,le,les,l,a,au,aux,et,en,sur,sous," +
	"of,the,and,at,on,in," +
	"der,die,das,den,dem,von,vom,zur,zum,am,im,an,auf,bei,und," +
	"del,el,los,las,y," +
	"di,della,dei,degli,delle,il,lo,e,da," +
	"het,van,op,aan," +
	"do,dos"

// stopWords is the active stop-word set, loaded at package init from
// PLACESONAR_STOP_WORDS (default: defaultStopWords). It is hashed into
// scoring.Version, so any change invalidates the cache.
var stopWords = StopWordsFromEnv()

// StopWordsFromEnv builds the stop-word set from PLACESONAR_STOP_WORDS (a
// comma-separated list); when absent or empty it falls back to defaultStopWords.
// Each entry is normalized (lowercase, accents and punctuation stripped) so the
// .env may use natural forms (e.g. "à", "del", "l'").
func StopWordsFromEnv() map[string]bool {
	csv := os.Getenv("PLACESONAR_STOP_WORDS")
	if strings.TrimSpace(csv) == "" {
		csv = defaultStopWords
	}
	set := make(map[string]bool)
	for _, item := range strings.Split(csv, ",") {
		for _, w := range strings.Fields(textnorm.Normalize(item)) {
			set[w] = true
		}
	}
	return set
}

// dropStops returns the words of s (already normalized) with the stop words
// (stopWords) removed, reassembled with a single space.
func dropStops(s string) string {
	fields := strings.Fields(s)
	kept := fields[:0]
	for _, w := range fields {
		if !stopWords[w] {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " ")
}
